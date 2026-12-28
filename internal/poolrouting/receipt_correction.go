package poolrouting

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/errorregression"
	"time"
)

// NewReceiptCorrectionClient opens the configured outbox for a single operator
// action. Unlike EnableReceiptRecovery it starts no background delivery loop.
// Config paths and service origin must come from the server configuration.
func NewReceiptCorrectionClient(base, keyID string, key []byte, outboxPath string) (*BillingClient, error) {
	b, err := NewBillingClient(base, keyID, key)
	if err != nil {
		return nil, err
	}
	b.outbox, err = OpenReceiptOutbox(outboxPath, base, keyID, key)
	if err != nil {
		b.Close()
		return nil, err
	}
	return b, nil
}

func (b *BillingClient) ValidateClaimedReceiptCorrection(ctx context.Context, store *errorregression.Store, caseID, owner, outboxID string) (ReceiptArchiveInspection, error) {
	source, err := b.LoadClaimedReceiptArchive(ctx, store, caseID, owner, outboxID)
	if err != nil {
		return ReceiptArchiveInspection{}, err
	}
	stream, err := source.upstreamCorrectionSSE()
	if err != nil {
		return source.Inspection(), err
	}
	if _, err = validateUncommittedOverloadEvidence(stream); err != nil {
		return source.Inspection(), err
	}
	return source.Inspection(), validateCorrectionDownstream(source.downstreamChunks)
}

// CorrectClaimedUncommittedReceipt is the sole correction producer. It accepts
// selectors, binds the original signed receipt to the owned closed capture,
// and checks both stream directions before signing. It never executes a model
// or a tool and cannot accept caller-supplied claims, usage, or capture bytes.
func (b *BillingClient) CorrectClaimedUncommittedReceipt(ctx context.Context, store *errorregression.Store, caseID, owner, outboxID string) (ReceiptArchiveInspection, error) {
	ctx, cancel := context.WithTimeout(ctx, BillingReceiptFinishTimeout)
	defer cancel()
	source, err := b.LoadClaimedReceiptArchive(ctx, store, caseID, owner, outboxID)
	if err != nil {
		return ReceiptArchiveInspection{}, err
	}
	inspection := source.Inspection()
	stream, err := source.upstreamCorrectionSSE()
	if err != nil {
		return inspection, err
	}
	responseID, err := validateUncommittedOverloadEvidence(stream)
	if err != nil {
		return inspection, err
	}
	if err = validateCorrectionDownstream(source.downstreamChunks); err != nil {
		return inspection, err
	}
	correction := source.receipt
	correction.Kind, correction.KeyID = "receipt_correction", b.keyID
	correction.IssuedAt = time.Now().Unix()
	correction.ExpiresAt = correction.IssuedAt + 60
	correction.Outcome, correction.OutputCommitted, correction.Usage, correction.UsageDigest = "failure", false, nil, ""
	// New API stores the canonical payload digest, not the signed envelope ID.
	correction.CorrectionOf = source.receiptDigest
	correction.EvidenceDigest = poolCorrectionEvidenceDigest(source.receipt, responseID, source.caseID, source.archiveDigest, stream)
	assertion, err := b.correctionAssertion(ctx, correction)
	if err != nil {
		return inspection, err
	}
	savedID, err := b.outbox.put(ctx, correction, assertion)
	if err != nil {
		return inspection, err
	}
	var response struct {
		Accepted bool   `json:"accepted"`
		State    string `json:"state"`
	}
	err = b.post(ctx, "/api/internal/pool-routing/stages/receipt-correction", assertion, &response)
	if err != nil && ctx.Err() == nil && receiptAcknowledgementLost(err) {
		err = b.post(ctx, "/api/internal/pool-routing/stages/receipt-correction", assertion, &response)
	}
	if err != nil {
		if !receiptAcknowledgementLost(err) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			_ = b.outbox.deferReceipt(context.WithoutCancel(ctx), pendingReceipt{id: savedID, kind: "receipt_correction"}, time.Now(), true)
		}
		return inspection, err
	}
	if !response.Accepted || response.State != "refunded" {
		_ = b.outbox.deferReceipt(context.WithoutCancel(ctx), pendingReceipt{id: savedID, kind: "receipt_correction"}, time.Now(), true)
		return inspection, errors.New("pool billing receipt correction not confirmed")
	}
	return inspection, b.outbox.acknowledge(ctx, savedID)
}

// Reuse the exact durable correction after a lost reply or a repeated manual
// invocation. Never re-sign an unknown operation with a fresh timestamp.
func (b *BillingClient) correctionAssertion(ctx context.Context, expected Claims) (string, error) {
	stage := sha256.Sum256([]byte(expected.BillingReference + "\x00" + expected.Nonce + "\x00receipt_correction"))
	var id string
	var encrypted []byte
	err := b.outbox.db.QueryRowContext(ctx, "SELECT id,ciphertext FROM receipt_outbox_v1 WHERE scope=? AND stage_key=? AND kind='receipt_correction'", b.outbox.scope, hex.EncodeToString(stage[:])).Scan(&id, &encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return SignClaims(expected, b.key)
	}
	if err != nil || len(encrypted) <= b.outbox.aead.NonceSize() {
		return "", errReceiptOutbox
	}
	n := b.outbox.aead.NonceSize()
	raw, err := b.outbox.aead.Open(nil, encrypted[:n], encrypted[n:], []byte(b.outbox.scope+"\x00"+id))
	hash := sha256.Sum256(raw)
	if err != nil || hex.EncodeToString(hash[:]) != id {
		return "", errReceiptOutbox
	}
	claims, err := verifyHistoricalStageAssertion(string(raw), b.keyID, b.key)
	if err != nil || time.Now().Unix()-claims.IssuedAt >= int64(receiptRecoveryAge/time.Second) || claims.IssuedAt > time.Now().Unix()+5 {
		return "", errReceiptOutbox
	}
	expected.IssuedAt, expected.ExpiresAt = claims.IssuedAt, claims.ExpiresAt
	left, _ := json.Marshal(expected)
	right, _ := json.Marshal(claims)
	if !bytes.Equal(left, right) {
		return "", errReceiptOutbox
	}
	return string(raw), nil
}

// The captured downstream is an error followed by the gateway's failure
// envelope. Its generated response ID need not equal the upstream response ID.
func validateCorrectionDownstream(chunks [][]byte) error {
	stream, err := correctionArchiveSSE(chunks)
	if err != nil {
		return err
	}
	packets := leafJSONPackets(stream)
	if len(packets) != 2 {
		return errReceiptArchiveSource
	}
	for i, raw := range packets {
		var value map[string]json.RawMessage
		if json.Unmarshal(raw, &value) != nil || containsNonNullUsage(value) {
			return errReceiptArchiveSource
		}
		var kind string
		var sequence int
		if json.Unmarshal(value["type"], &kind) != nil || json.Unmarshal(value["sequence_number"], &sequence) != nil || sequence != i+3 {
			return errReceiptArchiveSource
		}
		failure := value["error"]
		if i == 0 {
			if kind != "error" || !onlyJSONKeys(value, "type", "sequence_number", "error") {
				return errReceiptArchiveSource
			}
		} else {
			if kind != "response.failed" || !onlyJSONKeys(value, "type", "sequence_number", "response") {
				return errReceiptArchiveSource
			}
			var response map[string]json.RawMessage
			if json.Unmarshal(value["response"], &response) != nil || !onlyJSONKeys(response, "id", "object", "created_at", "error", "output", "status") {
				return errReceiptArchiveSource
			}
			var output []json.RawMessage
			var id, status string
			if json.Unmarshal(response["output"], &output) != nil || string(response["output"]) == "null" || len(output) != 0 || json.Unmarshal(response["id"], &id) != nil || id == "" || json.Unmarshal(response["status"], &status) != nil || status != "failed" {
				return errReceiptArchiveSource
			}
			failure = response["error"]
		}
		var object map[string]json.RawMessage
		var code string
		if json.Unmarshal(failure, &object) != nil || !onlyJSONKeys(object, "code", "type", "message", "param", "status", "headers") || json.Unmarshal(object["code"], &code) != nil || code != "server_is_overloaded" {
			return errReceiptArchiveSource
		}
	}
	return nil
}

// validateUncommittedOverloadEvidence intentionally accepts only the provider
// event shapes covered by the regression fixture. Any unknown field/event,
// usage, output, missing terminal error, or sequence ambiguity rejects repair.
func validateUncommittedOverloadEvidence(raw []byte) (string, error) {
	packets := [][]byte{}
	var event []byte
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 {
			if len(event) > 0 {
				packets = append(packets, bytes.TrimSuffix(event, []byte{'\n'}))
				event = nil
			}
			continue
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			event = append(event, bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))...)
			event = append(event, '\n')
		}
	}
	if len(event) > 0 {
		packets = append(packets, bytes.TrimSuffix(event, []byte{'\n'}))
	}
	if len(packets) != 4 {
		return "", errors.New("pool routing: correction evidence event count mismatch")
	}
	var responseID string
	terminal := false
	expectedKinds := [...]string{"response.created", "response.in_progress", "response.metadata", "error"}
	for i, packet := range packets {
		var value map[string]json.RawMessage
		if json.Unmarshal(packet, &value) != nil {
			return "", errors.New("pool routing: invalid correction evidence")
		}
		packetTerminal, business, eventErr := ClassifyLeafPacket(packet)
		if business {
			return "", errors.New("pool routing: correction evidence contains output")
		}
		terminal = terminal || packetTerminal
		if containsNonNullUsage(value) {
			return "", errors.New("pool routing: correction evidence contains usage")
		}
		var kind, id string
		if json.Unmarshal(value["type"], &kind) != nil {
			return "", errors.New("pool routing: invalid correction evidence identity")
		}
		if kind != expectedKinds[i] {
			return "", errors.New("pool routing: correction evidence event sequence mismatch")
		}
		if rawID, present := value["response_id"]; present {
			if json.Unmarshal(rawID, &id) != nil || id == "" {
				return "", errors.New("pool routing: correction evidence response identity invalid")
			}
			if responseID == "" {
				responseID = id
			} else if responseID != id {
				return "", errors.New("pool routing: correction evidence response changed")
			}
		}
		var seq int64
		if json.Unmarshal(value["sequence_number"], &seq) != nil || seq != int64(i) {
			return "", errors.New("pool routing: correction evidence sequence invalid")
		}
		switch kind {
		case "response.created", "response.in_progress":
			if packetTerminal || eventErr != nil {
				return "", errors.New("pool routing: correction evidence contains output")
			}
			if !onlyJSONKeys(value, "type", "sequence_number", "response", "response_id") {
				return "", errors.New("pool routing: correction evidence start event shape invalid")
			}
			var obj map[string]json.RawMessage
			if len(value["response"]) == 0 || json.Unmarshal(value["response"], &obj) != nil || obj == nil {
				return "", errors.New("pool routing: correction evidence response invalid")
			}
			var nestedID string
			if json.Unmarshal(obj["id"], &nestedID) != nil || nestedID == "" || (id != "" && nestedID != id) {
				return "", errors.New("pool routing: correction evidence response changed")
			}
			if responseID == "" {
				responseID = nestedID
			} else if responseID != nestedID {
				return "", errors.New("pool routing: correction evidence response changed")
			}
			if !onlyJSONKeys(obj, "id", "object", "created_at", "status", "background", "error", "incomplete_details", "instructions", "max_output_tokens", "model", "output", "parallel_tool_calls", "previous_response_id", "reasoning", "store", "temperature", "text", "tool_choice", "tools", "top_p", "truncation", "usage", "user", "metadata", "prompt", "service_tier", "access_programs", "completed_at", "frequency_penalty", "max_tool_calls", "moderation", "presence_penalty", "prompt_cache_key", "prompt_cache_retention", "safety_identifier", "tool_usage", "top_logprobs") {
				return "", errors.New("pool routing: correction evidence response shape invalid")
			}
			if !zeroCorrectionToolUsage(obj["tool_usage"]) {
				return "", errors.New("pool routing: correction evidence contains tool usage")
			}
			for _, field := range []string{"completed_at", "error", "incomplete_details", "moderation"} {
				if raw := obj[field]; len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
					return "", errors.New("pool routing: correction evidence start is not pending")
				}
			}
			if raw := obj["status"]; len(raw) > 0 && string(raw) != `"in_progress"` {
				return "", errors.New("pool routing: correction evidence start status invalid")
			}
			if output := obj["output"]; len(output) > 0 && !bytes.Equal(bytes.TrimSpace(output), []byte("null")) {
				var items []json.RawMessage
				if json.Unmarshal(output, &items) != nil || len(items) != 0 {
					return "", errors.New("pool routing: correction evidence contains output")
				}
			} else {
				return "", errors.New("pool routing: correction evidence output missing")
			}
		case "response.metadata":
			var metadata map[string]json.RawMessage
			if packetTerminal || eventErr != nil || !onlyJSONKeys(value, "type", "response_id", "sequence_number", "metadata") || json.Unmarshal(value["metadata"], &metadata) != nil || metadata == nil {
				return "", errors.New("pool routing: correction evidence metadata invalid")
			}
			if responseID == "" || id != responseID {
				return "", errors.New("pool routing: correction evidence metadata response changed")
			}
		case "error":
			var failure struct {
				Code string `json:"code"`
			}
			if i != len(packets)-1 || !packetTerminal || eventErr == nil || !onlyJSONKeys(value, "type", "sequence_number", "response_id", "error") || json.Unmarshal(value["error"], &failure) != nil || failure.Code != "server_is_overloaded" {
				return "", errors.New("pool routing: correction evidence terminal invalid")
			}
			// response_id is optional on this provider error envelope. When absent,
			// it remains bound as the last event in the same captured stream after
			// the matching created/in_progress/metadata sequence.
			if id != "" && id != responseID {
				return "", errors.New("pool routing: correction evidence terminal response changed")
			}
			var errorObject map[string]json.RawMessage
			if json.Unmarshal(value["error"], &errorObject) != nil || !onlyJSONKeys(errorObject, "code", "type", "message", "param", "status", "headers") {
				return "", errors.New("pool routing: correction evidence terminal shape invalid")
			}
			terminal = true
		default:
			return "", errors.New("pool routing: correction evidence event unsupported")
		}
	}
	if !terminal || responseID == "" {
		return "", errors.New("pool routing: correction evidence terminal or response identity missing")
	}
	return responseID, nil
}

func onlyJSONKeys(value map[string]json.RawMessage, allowed ...string) bool {
	for key := range value {
		found := false
		for _, candidate := range allowed {
			if key == candidate {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Newer start envelopes carry explicit zero counters. Accept only the exact
// observed counter schema; a positive, negative, unknown or malformed value
// is not proof of an uncommitted round.
func zeroCorrectionToolUsage(raw json.RawMessage) bool {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return true
	}
	var tools map[string]json.RawMessage
	if json.Unmarshal(raw, &tools) != nil || tools == nil || !onlyJSONKeys(tools, "image_gen", "web_search") {
		return false
	}
	for tool, value := range tools {
		var counters map[string]json.RawMessage
		if json.Unmarshal(value, &counters) != nil || counters == nil {
			return false
		}
		if tool == "web_search" {
			if !onlyJSONKeys(counters, "num_requests") {
				return false
			}
		} else if !onlyJSONKeys(counters, "input_tokens", "input_tokens_details", "output_tokens", "output_tokens_details", "total_tokens") {
			return false
		}
		for name, counter := range counters {
			if name == "input_tokens_details" || name == "output_tokens_details" {
				var details map[string]json.RawMessage
				if json.Unmarshal(counter, &details) != nil || details == nil || !onlyJSONKeys(details, "image_tokens", "text_tokens") {
					return false
				}
				for _, amount := range details {
					var n int64
					if string(amount) == "null" || json.Unmarshal(amount, &n) != nil || n != 0 {
						return false
					}
				}
			} else {
				var n int64
				if string(counter) == "null" || json.Unmarshal(counter, &n) != nil || n != 0 {
					return false
				}
			}
		}
	}
	return true
}

func poolCorrectionEvidenceDigest(claims Claims, responseID, captureID, archiveSHA string, raw []byte) string {
	identity, _ := json.Marshal(struct {
		Domain, RequestID, RequestDigest, PlanRevision, BillingReference, Nonce, ProviderID, UpstreamModel, ResponseID, CaptureID, ArchiveSHA string
		StageIndex                                                                                                                            int
	}{"aiopentool/pool-correction-evidence/v1", claims.RequestID, claims.RequestDigest, claims.PlanRevision, claims.BillingReference, claims.Nonce, claims.ProviderID, claims.UpstreamModel, responseID, captureID, archiveSHA, claims.StageIndex})
	h := sha256.New()
	_, _ = h.Write(identity)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}

func containsNonNullUsage(value any) bool {
	switch node := value.(type) {
	case map[string]json.RawMessage:
		for key, raw := range node {
			if key == "usage" && string(bytes.TrimSpace(raw)) != "null" {
				return true
			}
			var nested any
			if json.Unmarshal(raw, &nested) == nil && containsNonNullUsage(nested) {
				return true
			}
		}
	case map[string]any:
		for key, nested := range node {
			if key == "usage" && nested != nil {
				return true
			}
			if containsNonNullUsage(nested) {
				return true
			}
		}
	case []any:
		for _, nested := range node {
			if containsNonNullUsage(nested) {
				return true
			}
		}
	}
	return false
}
