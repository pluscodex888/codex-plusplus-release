package nativehistory

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/translator/clienttools"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const ClientDualMetadataKey = "__verified_client_native_dual"
const AssistantClientDualMetadataKey = "__verified_assistant_client_native_dual"
const ClientDualAttestationHeader = "X-AiOpenTool-Client-Native-Attestation"
const ClientDualAttestationField = "_codexpp_client_native_attestation"

type clientDualIngressKey struct{}
type clientDualIngress struct{ requestID, digest string }

// WithClientDualIngress is called only after the pool authority verified the
// complete actual wire. It is not a caller-header or capability admission gate.
func WithClientDualIngress(ctx context.Context, requestID, digest string) context.Context {
	if ctx == nil || !clientDualText(requestID, 128) || !clientDualDigest(digest) {
		return ctx
	}
	return context.WithValue(ctx, clientDualIngressKey{}, clientDualIngress{requestID, digest})
}

func HasClientDualField(body []byte) bool {
	found := !gjson.ValidBytes(body) && bytes.Contains(body, []byte(ClientDualField))
	gjson.ParseBytes(body).ForEach(func(k, v gjson.Result) bool {
		if k.String() == ClientDualField {
			found = true
		}
		return true
	})
	return found
}

func consumeClientDualGin(c *gin.Context, body []byte) ([]byte, error) {
	return consumeClientDualGinAs(c, body, ClientDualMetadataKey)
}

// ConsumeAssistantClientDual runs only after whole-multipart pool admission.
// Its private authority belongs to the independently authenticated raw part.
func ConsumeAssistantClientDual(c *gin.Context, body []byte) ([]byte, error) {
	if !HasClientDualField(body) {
		return body, nil
	}
	if c == nil || c.Request == nil || c.Request.URL == nil || c.Request.URL.Path != "/v1/server-assistant/responses" {
		return nil, ErrClientDual
	}
	return consumeClientDualGinAs(c, body, AssistantClientDualMetadataKey)
}

func consumeClientDualGinAs(c *gin.Context, body []byte, metadataKey string) ([]byte, error) {
	if c == nil || c.Request == nil || c.Request.URL == nil || HasField(body) || HasGapField(body) {
		return nil, ErrClientDual
	}
	ingress, ok := c.Request.Context().Value(clientDualIngressKey{}).(clientDualIngress)
	if !ok || ingress.requestID != c.GetHeader("X-Client-Request-Id") {
		return nil, ErrClientDual
	}
	id := ClientDualIdentity{Verified: c.GetBool(levelwire.VerifiedContextKey), OwnerID: c.GetHeader("X-Answer-User-ID"), SessionSHA256: Digest([]byte(c.GetHeader("Session_id"))), RequestID: ingress.requestID, Nonce: c.GetHeader(levelwire.NonceHeader), Method: c.Request.Method, Path: c.Request.URL.EscapedPath()}
	if c.GetHeader("Session_id") == "" {
		return nil, ErrClientDual
	}
	keyID, key, err := LoadKey()
	if err != nil {
		return nil, ErrClientDual
	}
	clean, v, err := ConsumeClientDual(body, id, keyID, key, time.Now())
	if err != nil || v == nil {
		return nil, ErrClientDual
	}
	// For a verified multipart request, body is its authenticated JSON part;
	// the billing digest must still describe the full original multipart wire.
	v.ingressSHA = ingress.digest
	c.Set(metadataKey, v)
	return clean, nil
}

// An attempt is created separately for every selected physical credential. It
// cannot transfer prepared evidence to a fallback leaf or a later request.
type ClientDualAttempt struct {
	mu                      sync.Mutex
	verified                *VerifiedClientDual
	final                   *ClientDualFinal
	claude                  *clientDualClaudeInput
	assistantPool           *ClientDualPoolBinding
	assistantOnly           bool
	assistantProjectionKind string
}
type clientDualAttemptKey struct{}

func WithClientDualAttempt(ctx context.Context, metadata map[string]any) (context.Context, *ClientDualAttempt) {
	v, _ := metadata[ClientDualMetadataKey].(*VerifiedClientDual)
	raw, _ := metadata[AssistantClientDualMetadataKey].(*VerifiedClientDual)
	if raw != nil {
		if v != nil {
			return ctx, nil
		}
		v = raw
	}
	if ctx == nil || v == nil {
		return ctx, nil
	}
	a := &ClientDualAttempt{verified: v, assistantOnly: raw != nil}
	return context.WithValue(ctx, clientDualAttemptKey{}, a), a
}

func HasClientDualAttempt(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	return a != nil && !a.assistantOnly
}

// RestoreClientDualContextManagement restores only the already authenticated
// common request's inline trigger, after the legacy Codex translator. The host
// calls it before administrator payload overrides. It never invents a trigger
// for standalone compact or ordinary requests without a verified offer.
func RestoreClientDualContextManagement(ctx context.Context, body []byte) []byte {
	if ctx == nil {
		return body
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	if a == nil || a.assistantOnly {
		return body
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.verified == nil || len(a.verified.commonManagement) == 0 {
		return body
	}
	out, err := sjson.SetRawBytes(body, "context_management", a.verified.commonManagement)
	if err != nil || len(out) > MaxBodyBytes {
		return body
	}
	return out
}

func clientDualInlineManagement(raw []byte) bool {
	var entries []map[string]json.RawMessage
	if len(raw) == 0 || len(raw) > 64<<10 || decodeGapJSON(raw, &entries) != nil || entries == nil {
		return false
	}
	compaction := false
	for _, entry := range entries {
		var kind string
		if json.Unmarshal(entry["type"], &kind) != nil || kind == "" {
			return false
		}
		if kind != "compaction" {
			continue
		}
		if compaction {
			return false
		}
		compaction = true
		if threshold, exists := entry["compact_threshold"]; exists {
			value, err := strconv.ParseInt(string(threshold), 10, 64)
			if err != nil || value <= 0 {
				return false
			}
		}
	}
	return compaction
}

// DeriveClientDualAttemptInput is an internal executor boundary, not a caller
// override. Both alternatives pass through the same configured deterministic
// translator. Only input is retained; provider options and tools cannot be
// imported from the alternative. The signed client scope and digests stay intact.
func DeriveClientDualAttemptInput(ctx context.Context, commonBody []byte, translate func([]byte) []byte) bool {
	return deriveClientDualAttemptInput(ctx, commonBody, translate, "")
}

// Assistant raw authority stays isolated from direct executors. Register both
// alternatives only at the assistant's deterministic projection boundary.
func DeriveAssistantNativeInput(ctx context.Context, commonBody []byte, kind string, translate func([]byte) []byte) bool {
	if kind != "reply" && kind != "compact" {
		return false
	}
	return deriveClientDualAttemptInput(ctx, commonBody, translate, kind)
}

func deriveClientDualAttemptInput(ctx context.Context, commonBody []byte, translate func([]byte) []byte, assistantKind string) bool {
	if ctx == nil || translate == nil {
		return false
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	if a == nil || a.assistantOnly && assistantKind == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.verified
	before, _, ok := clientDualResponseJSON(commonBody)
	if v == nil || !ok || Digest(before["input"]) != v.claims.CommonInputSHA256 || !clientDualReadable(before["input"]) {
		return false
	}
	// Verify the original signed input first, then carry current tool controls
	// outside the history alternative. Both alternatives must use the same tools.
	commonBody = clienttools.ProjectAdditionalTools(commonBody)
	commonWire := translate(bytes.Clone(commonBody))
	common, _, ok := clientDualResponseJSON(commonWire)
	if !ok || !clientDualReadable(common["input"]) {
		return false
	}
	var native []byte
	if len(v.nativeInput) > 0 {
		candidate, err := sjson.SetRawBytes(commonBody, "input", v.nativeInput)
		if err != nil {
			return false
		}
		fields, _, valid := clientDualResponseJSON(translate(candidate))
		if !valid || !clientDualInput(fields["input"]) || !clientDualOnlyInputChanged(common, fields) {
			return false
		}
		native = bytes.Clone(fields["input"])
	}
	derived := *v
	derived.deliveryCommonSHA = Digest(common["input"])
	derived.deliveryNative = native
	if v.claimsV2 != nil {
		candidates := make([]ClientDualCandidateInput, 0, len(v.candidates))
		total := len(commonWire) + v.candidateOverhead
		if total > MaxBodyBytes {
			return false
		}
		for _, input := range v.candidates {
			candidate, err := sjson.SetRawBytes(commonBody, "input", input.Input)
			if err != nil {
				return false
			}
			fields, _, valid := clientDualResponseJSON(translate(candidate))
			if !valid || !clientDualInput(fields["input"]) || !clientDualOnlyInputChanged(common, fields) || len(fields["input"]) > MaxBodyBytes-total {
				return false
			}
			total += len(fields["input"])
			candidates = append(candidates, ClientDualCandidateInput{ID: input.ID, Input: bytes.Clone(fields["input"])})
		}
		derived.deliveryCandidates = candidates
	}
	a.verified, a.final = &derived, nil
	a.assistantProjectionKind = assistantKind
	return true
}

// ApplyClientDualAttempt is called after final headers, immediately before the
// physical HTTP client is used. Its returned body is for the existing audit,
// never a second upstream call. The host disables redirects and GetBody replay.
func ApplyClientDualAttempt(ctx context.Context, req *http.Request, directOfficial bool) ([]byte, bool) {
	if ctx == nil {
		return nil, false
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	if a == nil || a.assistantOnly {
		return nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.final = nil
	final, _ := ApplyClientDualFinal(a.verified, req, a.verified.claims.RequestID, directOfficial)
	if final == nil {
		return nil, false
	}
	// Successful preparation always installed GetBody for these exact bytes.
	copyBody, err := req.GetBody()
	if err != nil {
		return nil, false
	}
	defer copyBody.Close()
	wire, err := io.ReadAll(io.LimitReader(copyBody, MaxBodyBytes+1))
	if err != nil || len(wire) > MaxBodyBytes || Digest(wire) != final.meta.PhysicalDeliverySHA256 {
		return nil, false
	}
	req.GetBody = nil
	a.final = final
	return wire, true
}

func (a *ClientDualAttempt) AttestCompleted(pool ClientDualPoolBinding, output []byte, now time.Time) (string, error) {
	if a == nil {
		return "", ErrClientDual
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.assistantPool != nil && *a.assistantPool != pool {
		return "", ErrClientDual
	}
	token, err := AttestClientDualCompleted(a.verified, a.final, pool, output, now)
	if err == nil {
		observeClientDualClaudeTerminal(a.final, output)
	}
	return token, err
}
