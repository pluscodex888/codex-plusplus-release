package waitcompat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/clientcompat"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	"github.com/tidwall/gjson"
)

const finalRequestKey = "__aiot_wait_final_request_plan"

type finalRequestPlan struct {
	negotiation *Negotiation
	schema      *clientcompat.WaitRequestPlan
	bodySHA     [32]byte
	converted   *clientcompat.WaitConvertedNames
}

func finalMetadata(metadata map[string]any, plan *finalRequestPlan) map[string]any {
	next := make(map[string]any, len(metadata)+1)
	for key, value := range metadata {
		if key != finalRequestKey {
			next[key] = value
		}
	}
	if plan != nil {
		next[finalRequestKey] = plan
	}
	return next
}

// WithFinalRequestPlan binds a complete canonical declaration plan to this
// attempt's projected input. A partial projection receipt cannot create it.
// It never changes original, projected, or the caller's metadata map.
func WithFinalRequestPlan(metadata map[string]any, original, projected []byte, n *Negotiation) map[string]any {
	if n == nil || n != FromMetadata(metadata) || n.version != 1 || n.rawOnly {
		return finalMetadata(metadata, nil)
	}
	schema, projection := clientcompat.CaptureWaitRequestPlan(original)
	if schema == nil || !bytes.Equal(projection.Body, projected) {
		return finalMetadata(metadata, nil)
	}
	return finalMetadata(metadata, &finalRequestPlan{negotiation: n, schema: schema, bodySHA: sha256.Sum256(projected)})
}

// WithPreparedFinalPlan carries only a converter-checked Chat view. The names
// must be exported by the converter which produced prepared, not split from a
// flattened name. Later PayloadConfig changes are checked again at actual send.
func WithPreparedFinalPlan(metadata map[string]any, original, prepared []byte, names []clientcompat.WaitWireName) map[string]any {
	n := FromMetadata(metadata)
	if n == nil || n.version != 1 || n.rawOnly {
		return finalMetadata(metadata, nil)
	}
	schema, _ := clientcompat.CaptureWaitRequestPlan(original)
	converted, _ := clientcompat.BindWaitConvertedNames(schema, clientcompat.WaitWireChat, prepared, names)
	if converted == nil {
		return finalMetadata(metadata, nil)
	}
	return finalMetadata(metadata, &finalRequestPlan{n, schema, sha256.Sum256(prepared), converted})
}

// FinalAttempt exists only for one executor invocation. The private plan and
// negotiation pointers cannot be reconstructed from caller JSON or headers.
// This is request-schema evidence, not a delivery or model/response ACK.
type FinalAttempt struct {
	plan      *finalRequestPlan
	converted *clientcompat.WaitConvertedNames
	provider  string
	model     string
	authSHA   string
}

func BeginFinalAttempt(metadata map[string]any, payload []byte, provider, model, authID string) *FinalAttempt {
	p, ok := metadata[finalRequestKey].(*finalRequestPlan)
	if !ok || p == nil || p.schema == nil || p.negotiation == nil || p.negotiation != FromMetadata(metadata) ||
		p.negotiation.rawOnly || p.bodySHA != sha256.Sum256(payload) || provider == "" || model == "" || authID == "" {
		return nil
	}
	digest := sha256.Sum256([]byte(authID))
	return &FinalAttempt{plan: p, converted: p.converted, provider: provider, model: model, authSHA: hex.EncodeToString(digest[:])}
}

// DeclaredFinalNames supplies only the source identities required by the plan.
// The converter, rather than this package, resolves their actual wire names.
func DeclaredFinalNames(attempt *FinalAttempt) []clientcompat.WaitWireName {
	if attempt == nil {
		return nil
	}
	return attempt.plan.schema.DeclaredNames()
}

func BindFinalAttemptNames(attempt *FinalAttempt, converted []byte, names []clientcompat.WaitWireName) {
	if attempt == nil {
		return
	}
	attempt.converted, _ = clientcompat.BindWaitConvertedNames(attempt.plan.schema, clientcompat.WaitWireChat, converted, names)
}

// ObserveFinalRequest runs immediately before the existing single Do call.
// It reads GetBody, never the live request Body, and does not rewrite or retry.
// Failed checks are observations; configured business execution remains intact.
func ObserveFinalRequest(ctx context.Context, metadata map[string]any, attempt *FinalAttempt, req *http.Request, body []byte, format clientcompat.WaitWireFormat) clientcompat.WaitFinalSchemaCheck {
	return observeFinalRequest(ctx, metadata, attempt, req, body, format, sendBoundary{})
}

type sendBoundary struct{ attemptID, expectedTarget string }

func requestTarget(req *http.Request) string {
	if req == nil || req.URL == nil {
		return ""
	}
	digest := sha256.Sum256([]byte(req.Method + "\n" + req.URL.String()))
	return hex.EncodeToString(digest[:])
}

// WithFinalRequestObserver binds the check to the existing transport's attempt
// ID. Redirects get fresh IDs and cannot inherit the original target's proof.
func WithFinalRequestObserver(metadata map[string]any, attempt *FinalAttempt, req *http.Request, body []byte, format clientcompat.WaitWireFormat) *http.Request {
	if req == nil || FromMetadata(metadata) == nil {
		return req
	}
	expected, captured := requestTarget(req), bytes.Clone(body)
	return req.WithContext(requesttrace.WithBeforeAttempt(req.Context(), func(actual *http.Request, id string) {
		observeFinalRequest(actual.Context(), metadata, attempt, actual, captured, format, sendBoundary{id, expected})
	}))
}

func observeFinalRequest(ctx context.Context, metadata map[string]any, attempt *FinalAttempt, req *http.Request, body []byte, format clientcompat.WaitWireFormat, boundary sendBoundary) clientcompat.WaitFinalSchemaCheck {
	var schema *clientcompat.WaitRequestPlan
	var mapping *clientcompat.WaitConvertedNames
	if attempt != nil && attempt.plan.negotiation == FromMetadata(metadata) && metadata[finalRequestKey] == attempt.plan {
		schema, mapping = attempt.plan.schema, attempt.converted
	}
	check := clientcompat.CheckWaitFinalSchema(schema, body, format, mapping)
	if check.Checked {
		switch {
		case ctx != nil && ctx.Err() != nil:
			check.Checked, check.Reason = false, "request_canceled_before_send"
		case boundary.attemptID != "" && requestTarget(req) != boundary.expectedTarget:
			check.Checked, check.Reason = false, "redirect_target_binding_mismatch"
		case req == nil || req.Method != http.MethodPost || !exactRequestBody(req, body):
			check.Checked, check.Reason = false, "http_request_body_binding_mismatch"
		case gjson.GetBytes(body, "model").String() != attempt.model:
			check.Checked, check.Reason = false, "final_model_binding_mismatch"
		}
	}
	if FromMetadata(metadata) != nil {
		event := map[string]any{"scope": "ordinary_provider_request", "direction": "request", "schema_checked": check.Checked,
			"reason": check.Reason, "source_sha256": check.SourceSHA256, "wire_sha256": check.WireSHA256,
			"declarations": check.Declarations, "fields": check.Fields, "delivery_ack": false,
			"observation_boundary": "pre_dispatch_schema_only", "physical_attempt_proven": false}
		if attempt != nil {
			event["provider"], event["model"], event["auth_sha256"] = attempt.provider, attempt.model, attempt.authSHA
		}
		addSendBoundary(event, boundary, req, check.Checked)
		requesttrace.Get(ctx).Event("wait_integer_final_request", event)
	}
	return check
}

// AssistantFinalAttempt is separate from ordinary provider ownership. Checking
// this envelope can prove only its local handoff schema, never the PC supplier.
type AssistantFinalAttempt struct {
	negotiation *Negotiation
	schema      *clientcompat.WaitRequestPlan
	model       string
}

func BeginAssistantFinalAttempt(original []byte, n *Negotiation, model string) *AssistantFinalAttempt {
	if n == nil || n.version != 1 || model == "" {
		return nil
	}
	schema, _ := clientcompat.CaptureWaitRequestPlan(original)
	if schema == nil {
		return nil
	}
	return &AssistantFinalAttempt{n, schema, model}
}

func ObserveAssistantFinalRequest(ctx context.Context, attempt *AssistantFinalAttempt, n *Negotiation, req *http.Request, body []byte) clientcompat.WaitFinalSchemaCheck {
	return observeAssistantFinalRequest(ctx, attempt, n, req, body, sendBoundary{})
}

func WithAssistantFinalObserver(attempt *AssistantFinalAttempt, n *Negotiation, req *http.Request, body []byte) *http.Request {
	if req == nil || n == nil {
		return req
	}
	expected, captured := requestTarget(req), bytes.Clone(body)
	return req.WithContext(requesttrace.WithBeforeAttempt(req.Context(), func(actual *http.Request, id string) {
		observeAssistantFinalRequest(actual.Context(), attempt, n, actual, captured, sendBoundary{id, expected})
	}))
}

func observeAssistantFinalRequest(ctx context.Context, attempt *AssistantFinalAttempt, n *Negotiation, req *http.Request, body []byte, boundary sendBoundary) clientcompat.WaitFinalSchemaCheck {
	var envelope struct {
		Mode    string          `json:"executionMode"`
		Model   string          `json:"targetModel"`
		Context json.RawMessage `json:"context"`
	}
	decodeErr := json.Unmarshal(body, &envelope)
	var schema *clientcompat.WaitRequestPlan
	if attempt != nil && attempt.negotiation == n {
		schema = attempt.schema
	}
	check := clientcompat.CheckWaitFinalSchema(schema, envelope.Context, clientcompat.WaitWireResponses, nil)
	if check.Checked {
		switch {
		case ctx != nil && ctx.Err() != nil:
			check.Checked, check.Reason = false, "request_canceled_before_send"
		case boundary.attemptID != "" && requestTarget(req) != boundary.expectedTarget:
			check.Checked, check.Reason = false, "redirect_target_binding_mismatch"
		case decodeErr != nil || envelope.Mode != "raw" || envelope.Model != attempt.model:
			check.Checked, check.Reason = false, "handoff_target_binding_mismatch"
		case req == nil || req.Method != http.MethodPost || !exactRequestBody(req, body):
			check.Checked, check.Reason = false, "http_request_body_binding_mismatch"
		}
	}
	if n != nil {
		wireSHA := sha256.Sum256(body)
		event := map[string]any{
			"scope": "assistant_raw_handoff", "direction": "request", "schema_checked": check.Checked,
			"reason": check.Reason, "source_sha256": check.SourceSHA256, "context_sha256": check.WireSHA256,
			"wire_sha256": hex.EncodeToString(wireSHA[:]), "declarations": check.Declarations, "fields": check.Fields,
			"delivery_ack": false, "supplier_request_proven": false,
			"observation_boundary": "pre_dispatch_schema_only", "physical_attempt_proven": false,
		}
		addSendBoundary(event, boundary, req, check.Checked)
		requesttrace.Get(ctx).Event("wait_integer_final_request", event)
	}
	return check
}

func addSendBoundary(event map[string]any, boundary sendBoundary, req *http.Request, checked bool) {
	if boundary.attemptID == "" {
		return
	}
	event["attempt_id"] = boundary.attemptID
	event["target_sha256"] = requestTarget(req)
	event["observation_boundary"] = "existing_round_trip_before_send"
	event["physical_attempt_proven"] = checked
	// Reaching RoundTrip proves the local attempt only, never remote receipt.
	event["delivery_ack"] = false
}

func exactRequestBody(req *http.Request, body []byte) bool {
	if req.GetBody == nil || req.ContentLength != int64(len(body)) {
		return false
	}
	reader, err := req.GetBody()
	if err != nil || reader == nil {
		return false
	}
	defer reader.Close()
	actual, err := io.ReadAll(io.LimitReader(reader, int64(len(body))+1))
	return err == nil && bytes.Equal(actual, body)
}
