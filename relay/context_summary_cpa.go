package relay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	"github.com/gin-gonic/gin"
)

// ContextSummaryCapability is supplied by the durable server job after source
// and ownership checks. It is never decoded from a client request or header.
type ContextSummaryCapability struct {
	JobID, InvocationID   string
	Scope                 model.ContextSummaryScope
	SourceDigest, Purpose string
	IsFallback            bool
	OriginalModel         string
}

const contextSummaryCPARequestHeader = "X-Aiopentool-Summary-Request"
const contextSummaryCPAReceiptHeader = "X-Aiopentool-Summary-Receipt"
const contextSummaryCPARequestDomain = "aiopentool/context-summary/request/v1\x00"
const contextSummaryCPAReceiptDomain = "aiopentool/context-summary/receipt/v1\x00"

// Field order is a versioned canonical-wire contract shared with CPA's
// internal/summarywire. A common fixture tests both implementations.
type contextSummaryCPAClaims struct {
	Version         int    `json:"version"`
	KeyID           string `json:"key_id"`
	Purpose         string `json:"purpose"`
	Funding         string `json:"funding"`
	JobID           string `json:"job_id"`
	AttemptID       string `json:"attempt_id"`
	SessionKey      string `json:"session_key"`
	OwnerKey        string `json:"owner_key"`
	Kind            string `json:"kind"`
	OriginalModel   string `json:"original_model"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort"`
	Pool            string `json:"pool"`
	ProviderID      string `json:"provider_id"`
	SourceDigest    string `json:"source_digest"`
	RequestDigest   string `json:"request_digest"`
	Method          string `json:"method"`
	Path            string `json:"path"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	Nonce           string `json:"nonce"`
	IssuedAt        int64  `json:"issued_at"`
	ExpiresAt       int64  `json:"expires_at"`
}

type contextSummaryCPAReceipt struct {
	Version            int    `json:"version"`
	KeyID              string `json:"key_id"`
	JobID              string `json:"job_id"`
	AttemptID          string `json:"attempt_id"`
	RequestDigest      string `json:"request_digest"`
	SourceDigest       string `json:"source_digest"`
	Pool               string `json:"pool"`
	ProviderID         string `json:"provider_id"`
	Model              string `json:"model"`
	Funding            string `json:"funding"`
	Outcome            string `json:"outcome"`
	UpstreamDispatched *bool  `json:"upstream_dispatched,omitempty"`
	UsageKnown         bool   `json:"usage_known"`
	InputTokens        int64  `json:"input_tokens"`
	OutputTokens       int64  `json:"output_tokens"`
	CacheReadTokens    int64  `json:"cache_read_tokens"`
	CacheWriteTokens   int64  `json:"cache_write_tokens"`
	IssuedAt           int64  `json:"issued_at"`
}

type contextSummaryCPARoute struct {
	ChannelID  int    `json:"channel_id"`
	Model      string `json:"model"`
	BaseURL    string `json:"base_url"`
	Pool       string `json:"pool"`
	ProviderID string `json:"provider_id"`
}
type contextSummaryCPAPlan struct {
	route    contextSummaryCPARoute
	keyID    string
	key      []byte
	endpoint string
}

func summaryCPADigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func summaryCPAIdentity(key []byte, value string) string {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(value))
	return hex.EncodeToString(h.Sum(nil))
}

func readContextSummaryConfig(path string, limit int64) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("summary configuration path must be absolute")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errors.New("summary configuration size invalid")
	}
	return raw, nil
}

func prepareContextSummaryCPA(parent *gin.Context, channel *model.Channel, request ContextSummaryModelRequest) (contextSummaryCPAPlan, bool, error) {
	var plan contextSummaryCPAPlan
	configPath := os.Getenv("CONTEXT_SUMMARY_CPA_ROUTES_FILE")
	if configPath == "" {
		return plan, false, nil
	}
	raw, err := readContextSummaryConfig(configPath, 1<<20)
	if err != nil {
		return plan, false, err
	}
	var routes []contextSummaryCPARoute
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&routes) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return plan, false, errors.New("summary CPA routes invalid")
	}
	configured := false
	for _, route := range routes {
		if route.ChannelID != channel.Id || route.Model != request.Model {
			continue
		}
		if configured {
			return plan, true, errors.New("duplicate summary CPA exact route")
		}
		configured = true
		plan.route = route
	}
	if !configured {
		return plan, false, nil
	}
	cap := request.InternalCapability
	if cap == nil || cap.Purpose != model.ContextSummaryAdvanced || cap.Scope.OwnerUserID != common.GetContextKeyInt(parent, constant.ContextKeyUserId) || strings.TrimSpace(cap.Scope.SessionID) == "" || len(cap.Scope.SessionID) > 256 || request.BeforeSend == nil {
		return plan, true, errors.New("admitted advanced summary capability required")
	}
	for _, value := range []string{cap.JobID, cap.InvocationID, cap.OriginalModel} {
		if strings.TrimSpace(value) != value || value == "" || len(value) > 256 {
			return plan, true, errors.New("summary job identity invalid")
		}
	}
	source, err := hex.DecodeString(cap.SourceDigest)
	if err != nil || len(source) != 32 || strings.ToLower(cap.SourceDigest) != cap.SourceDigest {
		return plan, true, errors.New("summary source digest invalid")
	}
	if (!cap.IsFallback && (request.Model != model.ContextSummaryAstraModel || request.ReasoningEffort != "high")) || (cap.IsFallback && request.Model != cap.OriginalModel) {
		return plan, true, errors.New("summary target does not match admitted purpose")
	}
	if channel.Type != constant.ChannelTypeOpenAI || strings.TrimRight(channel.GetBaseURL(), "/") != strings.TrimRight(plan.route.BaseURL, "/") || (plan.route.Pool != "owned" && plan.route.Pool != "virtual") || strings.TrimSpace(plan.route.ProviderID) == "" {
		return plan, true, errors.New("summary CPA route differs from enabled channel")
	}
	endpoint, err := url.Parse(plan.route.BaseURL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Path != "" && endpoint.Path != "/" && strings.TrimRight(endpoint.Path, "/") != "/v1") {
		return plan, true, errors.New("summary CPA base URL invalid")
	}
	if endpoint.Scheme != "https" {
		ip := net.ParseIP(endpoint.Hostname())
		internal := endpoint.Hostname() == "localhost" || !strings.Contains(endpoint.Hostname(), ".") || (ip != nil && (ip.IsPrivate() || ip.IsLoopback()))
		if endpoint.Scheme != "http" || !internal {
			return plan, true, errors.New("public summary CPA endpoint requires HTTPS")
		}
	}
	endpoint.Path = "/v1/responses"
	plan.endpoint = endpoint.String()
	plan.keyID = os.Getenv("CONTEXT_SUMMARY_RELAY_KEY_ID")
	plan.key, err = readContextSummaryConfig(os.Getenv("CONTEXT_SUMMARY_RELAY_KEY_FILE"), 4096)
	plan.key = bytes.TrimSpace(plan.key)
	if err != nil || strings.TrimSpace(plan.keyID) == "" || len(plan.key) < 32 {
		return plan, true, errors.New("summary CPA signing key unavailable")
	}
	return plan, true, nil
}

func signContextSummaryCPA(domain string, value any, key []byte) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}
func verifyContextSummaryCPA(token string, key []byte, target any) error {
	parts := strings.Split(token, ".")
	if len(parts) != 2 || len(token) > 16384 {
		return errors.New("summary CPA receipt invalid")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(contextSummaryCPAReceiptDomain + parts[0]))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return errors.New("summary CPA receipt signature invalid")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return errors.New("summary CPA receipt schema invalid")
	}
	canonical, err := json.Marshal(target)
	if err != nil || !bytes.Equal(canonical, raw) {
		return errors.New("summary CPA receipt is not canonical")
	}
	return nil
}

func runContextSummaryCPA(parent *gin.Context, channel *model.Channel, request ContextSummaryModelRequest, plan contextSummaryCPAPlan, deps contextSummaryTransportDependencies) (result ContextSummaryModelResult, failure error) {
	result.ChannelID, result.ActualModel = request.ChannelID, request.Model
	var wrote, received atomic.Bool
	unknown := false
	fail := func(code string, status int, err error) (ContextSummaryModelResult, error) {
		return result, &ContextSummaryModelError{Code: code, StatusCode: status, Sent: wrote.Load() && !result.VerifiedZeroDispatch, OutcomeUnknown: unknown || (wrote.Load() && !received.Load()), Err: err}
	}
	ctx, cancel := context.WithDeadline(context.Background(), request.Deadline)
	defer cancel()
	stop := context.AfterFunc(parent.Request.Context(), cancel)
	defer stop()
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { wrote.Store(true) }, WroteRequest: func(httptrace.WroteRequestInfo) { wrote.Store(true) }, GotFirstResponseByte: func() { received.Store(true) }})
	payload, err := privateContextSummaryPayload(request, contextSummaryTextInput)
	if err != nil {
		return fail("context_summary_request_invalid", 400, err)
	}
	body := payload.wire
	errorregression.Snapshot(parent.Request.Context(), "context_summary_cpa_request", body)
	cap := request.InternalCapability
	nonce := make([]byte, 24)
	if _, err = rand.Read(nonce); err != nil {
		return fail("context_summary_nonce_unavailable", 503, err)
	}
	kind := "astra"
	if cap.IsFallback {
		kind = "original_model_fallback"
	}
	claims := contextSummaryCPAClaims{Version: 1, KeyID: plan.keyID, Purpose: model.ContextSummaryAdvanced, Funding: "platform", JobID: cap.JobID, AttemptID: cap.InvocationID, SessionKey: summaryCPAIdentity(plan.key, "session\x00"+strconv.Itoa(cap.Scope.OwnerUserID)+"\x00"+cap.Scope.SessionID), OwnerKey: summaryCPAIdentity(plan.key, "owner\x00"+strconv.Itoa(cap.Scope.OwnerUserID)), Kind: kind, OriginalModel: cap.OriginalModel, Model: request.Model, ReasoningEffort: request.ReasoningEffort, Pool: plan.route.Pool, ProviderID: plan.route.ProviderID, SourceDigest: cap.SourceDigest, RequestDigest: summaryCPADigest(body), Method: http.MethodPost, Path: "/v1/responses", MaxOutputTokens: int(request.MaxOutputTokens), Nonce: hex.EncodeToString(nonce), IssuedAt: time.Now().Unix(), ExpiresAt: request.Deadline.Unix()}
	proof, err := signContextSummaryCPA(contextSummaryCPARequestDomain, claims, plan.key)
	if err != nil {
		return fail("context_summary_capability_invalid", 500, err)
	}
	key, _, keyErr := channel.GetNextEnabledKey()
	if keyErr != nil {
		return fail("context_summary_channel_unavailable", 503, keyErr)
	}
	outbound, err := http.NewRequestWithContext(ctx, http.MethodPost, plan.endpoint, bytes.NewReader(body))
	if err != nil {
		return fail("context_summary_request_invalid", 400, err)
	}
	outbound.Header.Set("Authorization", "Bearer "+key)
	outbound.Header.Set("Content-Type", "application/json")
	outbound.Header.Set(contextSummaryCPARequestHeader, proof)
	client, err := deps.client(channel.GetSetting().Proxy)
	if err != nil || client == nil {
		return fail("context_summary_transport_unavailable", 503, errors.New("summary CPA HTTP client unavailable"))
	}
	isolated := *client
	isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if ctx.Err() != nil {
		return fail("context_summary_cancelled", 408, ctx.Err())
	}
	if err = request.BeforeSend(); err != nil {
		return fail("context_summary_dispatch_rejected", 409, err)
	}
	response, err := isolated.Do(outbound)
	if err != nil {
		return fail("context_summary_transport_failed", 502, err)
	}
	responseBody := response.Body
	defer responseBody.Close()
	received.Store(true)
	rawResponse, readErr := io.ReadAll(io.LimitReader(responseBody, (1<<20)+1))
	errorregression.Snapshot(parent.Request.Context(), "context_summary_cpa_response", rawResponse)
	if readErr != nil {
		return fail("context_summary_incomplete", 502, readErr)
	}
	response.Body = io.NopCloser(bytes.NewReader(rawResponse))
	var receipt contextSummaryCPAReceipt
	if err = verifyContextSummaryCPA(response.Header.Get(contextSummaryCPAReceiptHeader), plan.key, &receipt); err != nil {
		unknown = true
		status := response.StatusCode
		if status >= 200 && status < 300 {
			status = http.StatusBadGateway
		}
		return fail("context_summary_cpa_receipt_invalid", status, err)
	}
	if receipt.Version != 1 || receipt.KeyID != claims.KeyID || receipt.JobID != claims.JobID || receipt.AttemptID != claims.AttemptID || receipt.RequestDigest != claims.RequestDigest || receipt.SourceDigest != claims.SourceDigest || receipt.Pool != claims.Pool || receipt.ProviderID != claims.ProviderID || receipt.Model != claims.Model || receipt.Funding != "platform" || receipt.IssuedAt < claims.IssuedAt-5 || receipt.IssuedAt > time.Now().Unix()+5 || (receipt.Outcome != "completed" && receipt.Outcome != "failed" && receipt.Outcome != "unknown") {
		unknown = true
		return fail("context_summary_cpa_receipt_mismatch", 502, errors.New("summary CPA receipt binding differs"))
	}
	unknown = receipt.Outcome == "unknown"
	if receipt.UpstreamDispatched != nil && !*receipt.UpstreamDispatched {
		if receipt.Outcome != "failed" || response.StatusCode < 400 || response.StatusCode > 599 || !receipt.UsageKnown || receipt.InputTokens != 0 || receipt.OutputTokens != 0 || receipt.CacheReadTokens != 0 || receipt.CacheWriteTokens != 0 {
			unknown = true
			return fail("context_summary_cpa_receipt_mismatch", 502, errors.New("summary CPA zero-dispatch receipt is inconsistent"))
		}
		result.VerifiedZeroDispatch = true
	}
	if receipt.UsageKnown {
		if receipt.InputTokens < 0 || receipt.OutputTokens < 0 || receipt.CacheReadTokens < 0 || receipt.CacheReadTokens > receipt.InputTokens || receipt.CacheWriteTokens < 0 || receipt.InputTokens > 1e9 || receipt.OutputTokens > 1e9 || receipt.CacheWriteTokens > 1e9 {
			return fail("context_summary_usage_invalid", 502, errors.New("summary CPA usage invalid"))
		}
		result.Usage = &dto.Usage{PromptTokens: int(receipt.InputTokens), CompletionTokens: int(receipt.OutputTokens), TotalTokens: int(receipt.InputTokens + receipt.OutputTokens)}
		result.Usage.PromptTokensDetails.CachedTokens = int(receipt.CacheReadTokens)
		result.Usage.PromptTokensDetails.CachedCreationTokens = int(receipt.CacheWriteTokens)
	}
	if !result.VerifiedZeroDispatch {
		// This dedicated signed receipt has no pool stage/request identity or
		// separate upstream model. Retain only facts actually bound by its proof.
		canonical, err := json.Marshal(receipt)
		if err != nil {
			return fail("context_summary_cpa_receipt_invalid", 502, err)
		}
		result.Producer = model.ContextSummaryProducerIdentity{Kind: "signed_summary_receipt", ProviderID: receipt.ProviderID, ActualModel: receipt.Model, ReceiptDigest: summaryCPADigest(canonical), StageIndex: -1}
	}
	if response.StatusCode != http.StatusOK {
		code, upstream := contextSummaryPrivateHTTPError(response)
		return fail(code, response.StatusCode, upstream)
	}
	if receipt.Outcome != "completed" {
		return fail("context_summary_incomplete", 502, errors.New("summary CPA native completion missing"))
	}
	if len(rawResponse) > 1<<20 {
		unknown = true
		return fail("context_summary_incomplete", 502, errors.New("summary CPA response exceeds 1 MiB"))
	}
	raw := rawResponse
	terminal, err := serverWebRoundResponse(raw)
	if err != nil {
		return fail("context_summary_incomplete", 502, err)
	}
	if returned, _ := terminal["model"].(string); returned != "" && returned != claims.Model {
		return fail("context_summary_model_changed", 502, errors.New("summary CPA returned different model"))
	}
	if result.Usage == nil || result.Usage.TotalTokens <= 0 {
		return fail("context_summary_usage_missing", 502, errors.New("summary CPA measured usage missing"))
	}
	var measured struct {
		Usage struct {
			Output struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"output_tokens_details"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &measured) == nil && measured.Usage.Output.ReasoningTokens >= 0 && measured.Usage.Output.ReasoningTokens <= result.Usage.CompletionTokens {
		result.Usage.CompletionTokenDetails.ReasoningTokens = measured.Usage.Output.ReasoningTokens
	}
	result.Text, err = completedCompactionText(terminal)
	if err != nil {
		return fail("context_summary_incomplete", 502, err)
	}
	return result, nil
}
