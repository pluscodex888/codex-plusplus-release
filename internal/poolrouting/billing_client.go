package poolrouting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

// BillingClient contacts a fixed service origin. A routing request cannot
// choose an endpoint or alter the key. A timed-out authorization may retrieve
// its grant once with the identical proposal; generation is never replayed.
// A lost receipt acknowledgement permits one identical, idempotent POST.
type BillingClient struct {
	base           string
	keyID          string
	key            []byte
	client         *http.Client
	outbox         *ReceiptOutbox
	recoveryCancel context.CancelFunc
	recoveryDone   chan struct{}
	closeOnce      sync.Once
}

// Two existing five-second RPC bounds; no background loop or model replay.
const BillingReceiptFinishTimeout = 10 * time.Second

// The authority can commit a reservation after the first RPC loses its reply.
// Bound retrieval to two existing five-second calls, using the same identity.
const BillingAuthorizationTimeout = 10 * time.Second

// BillingRPCError contains only fixed service codes, never an account payload.
// Receipt rejection is distinct from authorization before model dispatch.
type BillingRPCError struct {
	Operation  string
	HTTPStatus int
	Code       string
}

// StatusCode exposes the accounting service status without parsing its text or
// treating a billing authorization refusal as an upstream generation result.
func (e *BillingRPCError) StatusCode() int { return e.HTTPStatus }

// RegressionDiagnosticCode exposes only the already-parsed receipt refusal
// category. It does not expose the authority response, assertion or account.
func (e *BillingRPCError) RegressionDiagnosticCode() string {
	if e == nil || e.Operation != "receipt" {
		return ""
	}
	switch e.Code {
	case "pool_stage_request_invalid", "pool_stage_receipt_usage_pending", "pool_stage_rejected", "pool_stage_conflict", "pool_stage_unauthorized", "pool_stage_disabled":
		return e.Code
	}
	return ""
}

func (e *BillingRPCError) Error() string {
	message := fmt.Sprintf("pool billing %s HTTP %d", e.Operation, e.HTTPStatus)
	if e.Code != "" {
		message += ": " + e.Code
	}
	if code := billingAuthorizationFailureCode(e); code != "authorization_failed" {
		body, _ := json.Marshal(map[string]any{"error": map[string]string{
			"code": code, "type": "invalid_request_error", "message": message,
		}})
		return string(body)
	}
	// Settlement can exhaust the user's wallet after generation. Preserve the
	// authority's explicit code for the client's recharge flow, without treating
	// a receipt failure as a pre-dispatch refusal or permitting model replay.
	if e.Operation == "receipt" && e.HTTPStatus == http.StatusForbidden && e.Code == "insufficient_user_quota" {
		body, _ := json.Marshal(map[string]any{"error": map[string]string{
			"code": e.Code, "type": "invalid_request_error", "message": e.Code,
		}})
		return string(body)
	}
	return message
}

func NewBillingClient(base, keyID string, key []byte) (*BillingClient, error) {
	return NewBillingClientWithConnectAddress(base, keyID, key, "")
}

// NewBillingClientWithConnectAddress avoids a public CDN round trip when the
// accounting authority is on this deployment's private network. Only the TCP
// destination changes; HTTPS SNI, certificate checks, Host and signed assertions
// still belong to the configured authority. Model transports never consume it.
func NewBillingClientWithConnectAddress(base, keyID string, key []byte, connectAddress string) (*BillingClient, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || keyID == "" || len(key) < 32 {
		return nil, errors.New("pool routing: invalid billing configuration")
	}
	loopback := u.Hostname() == "localhost"
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		loopback = ip.IsLoopback()
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, errors.New("pool routing: billing requires HTTPS or loopback")
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	dialContext := dialer.DialContext
	if connectAddress != "" {
		host, port, splitErr := net.SplitHostPort(connectAddress)
		ip := net.ParseIP(host)
		originPort := u.Port()
		if originPort == "" {
			originPort = "443"
		}
		if splitErr != nil || u.Scheme != "https" || ip == nil || (!ip.IsPrivate() && !ip.IsLoopback()) || port != originPort {
			return nil, errors.New("pool routing: invalid private billing connect address")
		}
		originAddress := net.JoinHostPort(u.Hostname(), originPort)
		dialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			if address != originAddress {
				return nil, errors.New("pool routing: billing authority mismatch")
			}
			return dialer.DialContext(ctx, network, connectAddress)
		}
	}
	return &BillingClient{base: strings.TrimRight(base, "/"), keyID: keyID, key: bytes.Clone(key), client: &http.Client{
		// Service-to-service accounting must not inherit the model egress proxy
		// or a mutable global transport. The endpoint/key are fixed by the server.
		Transport: &http.Transport{
			DialContext:       dialContext,
			ForceAttemptHTTP2: true, MaxIdleConns: 32, MaxIdleConnsPerHost: 16,
			IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 5 * time.Second,
		},
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (b *BillingClient) post(ctx context.Context, suffix, assertion string, response any) error {
	data, _ := json.Marshal(struct {
		Assertion string `json:"assertion"`
	}{assertion})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+suffix, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("pool billing transport: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10+1))
	if err != nil {
		return fmt.Errorf("pool billing response read: %w", err)
	}
	if len(body) > 64<<10 {
		return errors.New("pool billing response invalid")
	}
	if resp.StatusCode != http.StatusOK {
		// Response bodies may contain wallet/account data, never attach them to
		// an upstream error or a public client response.
		operation := "authorization"
		if suffix == "/api/internal/pool-routing/stages/receipt" || suffix == "/api/internal/pool-routing/stages/receipt-recovery" || suffix == "/api/internal/pool-routing/stages/receipt-correction" {
			operation = "receipt"
		}
		var rejection struct {
			Error string `json:"error"`
		}
		code := ""
		if json.Unmarshal(body, &rejection) == nil {
			switch rejection.Error {
			case "pool_stage_request_invalid", "pool_stage_receipt_usage_pending", "pool_stage_rejected", "pool_stage_conflict", "pool_stage_unauthorized", "pool_stage_disabled":
				code = rejection.Error
			}
			if operation == "authorization" && knownBillingAuthorizationCode(rejection.Error) {
				code = rejection.Error
			}
			if operation == "receipt" && resp.StatusCode == http.StatusForbidden && rejection.Error == "insufficient_user_quota" {
				code = rejection.Error
			}
		}
		return &BillingRPCError{Operation: operation, HTTPStatus: resp.StatusCode, Code: code}
	}
	if err := json.Unmarshal(body, response); err != nil {
		return errors.New("pool billing response invalid")
	}
	return nil
}

func (b *BillingClient) Authorize(ctx context.Context, proposal Claims) (Claims, error) {
	ctx, cancel := context.WithTimeout(ctx, BillingAuthorizationTimeout)
	defer cancel()
	if b.outbox != nil {
		if err := b.outbox.CheckCapacity(ctx); err != nil {
			return Claims{}, err
		}
	}
	proposal.Kind, proposal.KeyID = "proposal", b.keyID
	assertion, err := SignClaims(proposal, b.key)
	if err != nil {
		return Claims{}, err
	}
	var response struct {
		Grant string `json:"grant"`
	}
	err = b.post(ctx, "/api/internal/pool-routing/stages/propose", assertion, &response)
	var timeout net.Error
	if err != nil && ctx.Err() == nil && errors.As(err, &timeout) && timeout.Timeout() {
		// No model has been dispatched before Authorize returns a verified grant.
		// The authority rechecks current permissions and matches the persisted
		// proposal digest, nonce and stage before returning its frozen grant.
		// Never mint a new proposal or retry a definitive HTTP/policy rejection.
		err = b.post(ctx, "/api/internal/pool-routing/stages/propose", assertion, &response)
	}
	if err != nil {
		return Claims{}, err
	}
	grant, err := VerifyClaims(response.Grant, map[string][]byte{b.keyID: b.key}, time.Now())
	if err != nil {
		return Claims{}, err
	}
	if err = MatchGrant(proposal, grant); err != nil {
		return Claims{}, err
	}
	return grant, nil
}

func (b *BillingClient) Finish(ctx context.Context, receipt Claims) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, BillingReceiptFinishTimeout)
	defer cancel()
	receipt.Kind, receipt.KeyID = "receipt", b.keyID
	assertion, err := SignClaims(receipt, b.key)
	if err != nil {
		return "", err
	}
	var savedID string
	if b.outbox != nil {
		savedID, err = b.outbox.put(ctx, receipt, assertion)
		if err != nil {
			return "", err
		}
	}
	var response struct {
		Accepted bool   `json:"accepted"`
		State    string `json:"state"`
	}
	err = b.post(ctx, "/api/internal/pool-routing/stages/receipt", assertion, &response)
	if err != nil && ctx.Err() == nil && receiptAcknowledgementLost(err) {
		// The authority may already have committed. Reuse the exact signed
		// bytes (including nonce, times, usage and outcome) so its existing
		// receipt/settlement identity checks prevent duplicate charges.
		// A definitive HTTP rejection or invalid acknowledgement is not retried.
		err = b.post(ctx, "/api/internal/pool-routing/stages/receipt", assertion, &response)
	}
	if err != nil {
		if b.outbox != nil && !receiptAcknowledgementLost(err) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			_ = b.outbox.deferReceipt(context.WithoutCancel(ctx), pendingReceipt{id: savedID}, time.Now(), true)
		}
		return "", err
	}
	if !response.Accepted {
		if b.outbox != nil {
			_ = b.outbox.deferReceipt(context.WithoutCancel(ctx), pendingReceipt{id: savedID}, time.Now(), true)
		}
		return "", errors.New("pool billing receipt not accepted")
	}
	if b.outbox != nil {
		// A locally lost delete is recoverable: the authority already accepted
		// the same identity and subsequent recovery cannot charge it twice.
		if err = b.outbox.acknowledge(ctx, savedID); err != nil {
			log.WithField("receipt_digest", savedID).Warn("pool_billing_receipt_outbox_ack_pending")
		}
	}
	return assertion, nil
}

// EnableReceiptRecovery must run before publishing this immutable client.
func (b *BillingClient) EnableReceiptRecovery(path string) error {
	if b.outbox != nil {
		return errors.New("pool billing recovery already configured")
	}
	box, err := OpenReceiptOutbox(path, b.base, b.keyID, b.key)
	if err != nil {
		return err
	}
	b.outbox = box
	ctx, cancel := context.WithCancel(context.Background())
	b.recoveryCancel = cancel
	b.recoveryDone = make(chan struct{})
	go func() {
		defer close(b.recoveryDone)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			callCtx, done := context.WithTimeout(ctx, BillingReceiptFinishTimeout)
			count, err := b.RecoverReceipts(callCtx, time.Now())
			done()
			if err != nil && ctx.Err() == nil {
				log.Warn("pool_billing_receipt_recovery_pending")
			}
			if count > 0 {
				log.WithField("receipts", count).Info("pool_billing_receipt_recovered")
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}

// StopReceiptRecovery stops delivery on configuration replacement. The old
// store remains available to already-admitted requests until Manager.Close.
func (b *BillingClient) StopReceiptRecovery() {
	if b != nil && b.recoveryCancel != nil {
		b.recoveryCancel()
		<-b.recoveryDone
	}
}

func (b *BillingClient) Close() {
	if b == nil {
		return
	}
	b.closeOnce.Do(func() {
		b.StopReceiptRecovery()
		if b.outbox != nil {
			_ = b.outbox.Close()
		}
		b.client.CloseIdleConnections()
	})
}

func (b *BillingClient) RecoverReceipts(ctx context.Context, now time.Time) (int, error) {
	if b.outbox == nil {
		return 0, nil
	}
	rows, err := b.outbox.pending(ctx, now)
	if err != nil {
		return 0, err
	}
	accepted := 0
	for _, row := range rows {
		if ctx.Err() != nil {
			return accepted, ctx.Err()
		}
		if now.Sub(time.Unix(row.issuedAt, 0)) >= receiptRecoveryAge || now.Unix() < row.issuedAt-5 {
			if err = b.outbox.deferReceipt(ctx, row, now, true); err != nil {
				return accepted, err
			}
			log.WithField("receipt_digest", row.id).Warn("pool_billing_receipt_recovery_expired")
			continue
		}
		var response struct {
			Accepted bool   `json:"accepted"`
			State    string `json:"state"`
		}
		recoveryPath := "/api/internal/pool-routing/stages/receipt-recovery"
		if row.kind == "receipt_correction" {
			recoveryPath = "/api/internal/pool-routing/stages/receipt-correction"
		}
		err = b.post(ctx, recoveryPath, row.assertion, &response)
		if err == nil && response.Accepted && (row.kind != "receipt_correction" || response.State == "refunded") {
			if err = b.outbox.acknowledge(ctx, row.id); err != nil {
				return accepted, err
			}
			accepted++
			continue
		}
		// Old authorities return 404 until the New API-first rollout completes.
		// A definite business/auth rejection never becomes an infinite retry.
		var rpc *BillingRPCError
		terminal := err == nil || (errors.As(err, &rpc) && rpc.HTTPStatus != 404 && !receiptAcknowledgementLost(err))
		if e := b.outbox.deferReceipt(ctx, row, now, terminal); e != nil {
			return accepted, e
		}
		fields := log.Fields{"receipt_digest": row.id, "blocked": terminal, "attempt": row.attempts + 1}
		if rpc != nil {
			fields["http_status"] = rpc.HTTPStatus
			fields["code"] = rpc.Code
		}
		log.WithFields(fields).Warn("pool_billing_receipt_recovery_unconfirmed")
	}
	return accepted, nil
}

func receiptAcknowledgementLost(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	// The billing endpoint is reached through the public reverse proxy in
	// production.  A restart or an upstream connection reset can therefore be
	// surfaced as a bare 502/503/504 before the receipt handler sends headers.
	// These statuses do not prove that the authority rejected the receipt, so
	// the exact signed assertion may be confirmed once more.  A structured
	// pool-stage rejection is definitive and must never be retried.
	var rpc *BillingRPCError
	if errors.As(err, &rpc) {
		return rpc.Operation == "receipt" && rpc.Code == "" &&
			rpc.HTTPStatus >= http.StatusBadGateway && rpc.HTTPStatus <= http.StatusGatewayTimeout
	}
	var network net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &network)
}
