package controller

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const smartStreamProtocol = "codexpp.smart_stream.v1"
const smartStreamProtocolV2 = "codexpp.smart_stream.v2"
const smartStreamMetadataKey = "codexpp_smart_stream"

// Only an explicitly capable client receives transactional frames. Remove the
// private negotiation metadata before it reaches any provider or history store.
func consumeSmartStreamCapability(c *gin.Context, request dto.Request) error {
	r, ok := request.(*dto.OpenAIResponsesRequest)
	if !ok || len(r.Metadata) == 0 {
		return nil
	}
	var metadata map[string]json.RawMessage
	if json.Unmarshal(r.Metadata, &metadata) != nil || metadata == nil {
		return nil
	}
	value, exists := metadata[smartStreamMetadataKey]
	if !exists {
		return nil
	}
	var protocol string
	_ = json.Unmarshal(value, &protocol)
	delete(metadata, smartStreamMetadataKey)
	// A negotiation-only metadata object is not provider metadata. Leaving {}
	// behind breaks strict Responses-to-Chat adapters on ordinary client turns.
	// Preserve actual caller metadata, but remove the empty transport envelope
	// consistently from both the parsed request and its replayable body.
	if len(metadata) == 0 {
		r.Metadata = nil
	} else {
		r.Metadata, _ = json.Marshal(metadata)
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return err
	}
	body, err := storage.Bytes()
	if err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err = json.Unmarshal(body, &raw); err != nil {
		return err
	}
	if len(r.Metadata) == 0 {
		delete(raw, "metadata")
	} else {
		raw["metadata"] = r.Metadata
	}
	clean, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	if err = replaceSmartSessionBody(c, clean); err != nil {
		return err
	}
	c.Set(smartStreamMetadataKey, protocol == smartStreamProtocol || protocol == smartStreamProtocolV2)
	c.Set("smart_stream_protocol", protocol)
	if protocol == "disabled" {
		c.Request.Header.Set("X-CodexPP-Smart-Scheduling", "disabled")
	}
	return nil
}

// Pool-stage relays have their own admission boundary. Do not forward the
// desktop transaction protocol into that inner hop, where a downstream
// terminal event could otherwise be appended outside the outer v2 framing.
func disableSmartStreamForPool(c *gin.Context) {
	if c == nil || !c.GetBool(smartStreamMetadataKey) {
		return
	}
	c.Set(smartStreamMetadataKey, false)
	c.Set("smart_stream_protocol", "disabled")
	c.Request.Header.Set("X-CodexPP-Smart-Scheduling", "disabled")
}

// Payload bytes are provisional until commit. Sending them to a negotiated
// client does not authorize tool execution or commit them to its conversation.
// A reset discards exactly one attempt; the replacement reuses the same HTTP
// request and the controller's existing billing/canonical-history boundary.
type smartStreamTransaction struct {
	gin.ResponseWriter
	protocol    string
	maxAttempts int
	id          string
	attempt     int
	sequence    int
	status      int
	size        int
	finished    bool
	writeErr    error
}

func newSmartStreamTransaction(w gin.ResponseWriter, id string) *smartStreamTransaction {
	return newSmartStreamTransactionProtocol(w, id, smartStreamProtocol)
}

func newSmartStreamTransactionProtocol(w gin.ResponseWriter, id, protocol string) *smartStreamTransaction {
	limit := 2
	if protocol == smartStreamProtocolV2 {
		limit = 32
	} else {
		protocol = smartStreamProtocol
	}
	t := &smartStreamTransaction{ResponseWriter: w, protocol: protocol, maxAttempts: limit, id: id, attempt: 1, status: http.StatusOK, size: -1}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	t.frame("start", map[string]any{"max_attempts": limit})
	return t
}

func (t *smartStreamTransaction) frame(phase string, extra map[string]any) {
	if t.finished || t.writeErr != nil {
		return
	}
	t.sequence++
	v := map[string]any{"type": t.protocol, "phase": phase, "id": t.id, "attempt": t.attempt, "sequence": t.sequence}
	for k, value := range extra {
		v[k] = value
	}
	b, err := json.Marshal(v)
	if err == nil {
		_, err = fmt.Fprintf(t.ResponseWriter, "event: %s\ndata: %s\n\n", t.protocol, b)
	}
	t.writeErr = err
	if err == nil {
		t.ResponseWriter.Flush()
	}
}

func (t *smartStreamTransaction) WriteHeader(code int) { t.status = code }
func (t *smartStreamTransaction) WriteHeaderNow() {
	if t.size < 0 {
		t.size = 0
	}
}
func (t *smartStreamTransaction) Status() int   { return t.status }
func (t *smartStreamTransaction) Size() int     { return t.size }
func (t *smartStreamTransaction) Written() bool { return t.size >= 0 }
func (t *smartStreamTransaction) Flush() {
	if t.writeErr == nil {
		t.ResponseWriter.Flush()
	}
}
func (t *smartStreamTransaction) WriteString(s string) (int, error) { return t.Write([]byte(s)) }
func (t *smartStreamTransaction) Write(p []byte) (int, error) {
	if t.finished {
		return 0, fmt.Errorf("smart stream already finalized")
	}
	t.WriteHeaderNow()
	count := 0
	for len(p) > 0 && t.writeErr == nil {
		n := min(len(p), 64<<10)
		t.frame("chunk", map[string]any{"data": base64.StdEncoding.EncodeToString(p[:n])})
		if t.writeErr != nil {
			break
		}
		count += n
		t.size += n
		p = p[n:]
	}
	return count, t.writeErr
}

// UncommittedModelRound attests that tools cannot reach an executable consumer.
func (t *smartStreamTransaction) UncommittedModelRound() bool {
	return !t.finished && t.writeErr == nil
}

func (t *smartStreamTransaction) canReplace() bool {
	return !t.finished && t.writeErr == nil && t.attempt < t.maxAttempts
}
func (t *smartStreamTransaction) reset() {
	if !t.canReplace() {
		return
	}
	t.frame("reset", nil)
	t.attempt++
	t.size, t.status = -1, http.StatusOK
}
func (t *smartStreamTransaction) commit() { t.frame("commit", nil); t.finished = true }
func (t *smartStreamTransaction) fail(err *types.NewAPIError) {
	t.frame("failed", map[string]any{"status": err.StatusCode, "error": err.ToOpenAIError()})
	t.finished = true
}

// Technical upstream failures may fall back once. User cancellation and
// authorization, safety, account/billing denials must retain their semantics.
func smartStreamCanFallback(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if service.IsServerAssistantHistoryConflict(err) {
		return false
	}
	e := err.ToOpenAIError()
	code := strings.ToLower(fmt.Sprint(e.Code))
	text := strings.ToLower(code + " " + e.Type + " " + e.Message)
	if types.IsNonRetryablePolicyCode(code) {
		return false
	}
	switch code {
	case "private_round_tool_execution_committed", "model_price_not_configured", "invalid_request", "invalid_request_error", "invalid_parameter", "invalid_tool_call", "convert_request_failed", "content_filter":
		return false
	}
	for _, denied := range []string{"policy", "safety", "risk_", "cybersecurity", "quota", "billing", "auth", "permission", "access denied", "account suspended", "account banned", "余额", "冻结"} {
		if strings.Contains(text, denied) {
			return false
		}
	}
	return service.IsServerAssistantTechnicalFailure(err) || err.StatusCode == 429 || err.StatusCode == 408 || err.StatusCode >= 500 ||
		code == "model_at_capacity" || code == "server_is_overloaded"
}

var _ gin.ResponseWriter = (*smartStreamTransaction)(nil)
