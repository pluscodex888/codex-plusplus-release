// Package waitcompat carries only authenticated wait request-schema opt-in.
// It does not grant tool execution or transfer response normalization ownership.
package waitcompat

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/clientcompat"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/summarywire"
)

const (
	VersionHeader = "X-AiOpenTool-Wait-Integer-Request-Version"
	ProofHeader   = "X-AiOpenTool-Wait-Integer-Request-Proof"
	MetadataKey   = "__aiot_wait_integer_request_negotiation"
	proofDomain   = "aiot-wait-integer-request-v1\n1\n"
)

type contextKey struct{}

// Negotiation is constructed only after ordinary caller and levelwire
// authentication. It carries no response direction, model or body authority.
type Negotiation struct {
	version int
	rawOnly bool
}

func FromContext(ctx context.Context) *Negotiation {
	if ctx == nil {
		return nil
	}
	n, _ := ctx.Value(contextKey{}).(*Negotiation)
	return n
}

func FromMetadata(metadata map[string]any) *Negotiation {
	if source, present := metadata["source"]; present {
		if text, ok := source.(string); !ok || text != "" {
			return nil
		}
	}
	n, _ := metadata[MetadataKey].(*Negotiation)
	return n
}

func values(headers http.Header, name string) []string {
	var result []string
	for key, entries := range headers {
		if strings.EqualFold(key, name) {
			result = append(result, entries...)
		}
	}
	return result
}

func Clear(headers http.Header) {
	for name := range headers {
		if strings.EqualFold(name, VersionHeader) || strings.EqualFold(name, ProofHeader) {
			delete(headers, name)
		}
	}
}

func validPath(path string) bool {
	switch path {
	case "/v1/responses", "/v1/server-assistant/responses", "/v1/chat/completions", "/v1/server-assistant/chat/completions":
		return true
	}
	return false
}

func validProof(headers http.Header, key []byte) bool {
	version, proof, signature := values(headers, VersionHeader), values(headers, ProofHeader), values(headers, levelwire.SignatureHeader)
	if len(key) < 32 || len(version) != 1 || version[0] != "1" || len(proof) != 1 || len(signature) != 1 {
		return false
	}
	sig, err := hex.DecodeString(signature[0])
	if err != nil || len(sig) != sha256.Size {
		return false
	}
	got, err := hex.DecodeString(proof[0])
	if err != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(proofDomain + signature[0]))
	return hmac.Equal(got, mac.Sum(nil))
}

// Authenticate follows normal caller and levelwire authentication, including
// the existing nonce replay fence. Do not repeat levelwire.Verify here: its
// middleware can normalize an expired user level after verifying the signature.
// The MAC adds only this optional feature to that exact verified assertion.
func Authenticate(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), contextKey{}, (*Negotiation)(nil)))
	headers := c.Request.Header
	present := len(values(headers, VersionHeader)) != 0 || len(values(headers, ProofHeader)) != 0
	defer Clear(headers)
	if !present {
		return true
	}
	if len(values(headers, summarywire.RequestHeader)) != 0 {
		// The existing summary middleware retains its own admission authority.
		return true
	}
	path := ""
	if c.Request.URL != nil {
		path = c.Request.URL.EscapedPath()
	}
	method, signedPath := values(headers, "X-Answer-Level-Method"), values(headers, "X-Answer-Level-Path")
	valid := c.GetBool(levelwire.VerifiedContextKey) && c.Request.Method == http.MethodPost && validPath(path) &&
		len(method) == 1 && method[0] == http.MethodPost && len(signedPath) == 1 && signedPath[0] == path
	key, err := levelwire.LoadKey()
	if !valid || err != nil || !validProof(headers, key) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{
			"code": "wait_integer_request_negotiation_invalid", "type": "invalid_request_error",
			"message": "Wait request-schema opt-in requires an authenticated internal model request.",
		}})
		return false
	}
	// The signed assistant endpoint carries an independently preserved raw
	// view. Its ordinary multipart view is already owned by New API; only the
	// selected raw handoff may consume this negotiation. No unsigned body or
	// caller header can change this scope.
	rawOnly := path == "/v1/server-assistant/responses" || path == "/v1/server-assistant/chat/completions"
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), contextKey{}, &Negotiation{version: 1, rawOnly: rawOnly}))
	return true
}

// RequestReceipt is a local projection observation, NOT an HTTP/stream ACK.
// It proves neither upstream acceptance nor tool/response normalization. The
// caller must add existing request/attempt identity if it persists this record.
type RequestReceipt struct {
	Feature         string `json:"feature"`
	Version         int    `json:"version"`
	Direction       string `json:"direction"`
	SchemaAccepted  bool   `json:"schema_accepted"`
	Changed         bool   `json:"changed"`
	Reason          string `json:"reason"`
	SourceSHA256    string `json:"source_sha256"`
	ProjectedSHA256 string `json:"projected_sha256"`
	Declarations    int    `json:"declarations"`
	Fields          int    `json:"fields"`
}

// ProjectRequest derives one physical delivery view. Converted Chat cannot
// recover the original namespace declarations, so it remains unchanged. This
// function has no dispatch, retry, execution, response or advertisement effects.
func ProjectRequest(original []byte, negotiation *Negotiation, sourceFormat string) ([]byte, RequestReceipt) {
	return projectRequest(original, negotiation, sourceFormat, false)
}

func ProjectAssistantRequest(original []byte, negotiation *Negotiation) ([]byte, RequestReceipt) {
	return projectRequest(original, negotiation, "openai-response", true)
}

func projectRequest(original []byte, negotiation *Negotiation, sourceFormat string, raw bool) ([]byte, RequestReceipt) {
	receipt := RequestReceipt{Feature: clientcompat.WaitAdapter, Version: 1, Direction: "request", Reason: "not_negotiated"}
	sourceSHA := sha256.Sum256(original)
	receipt.SourceSHA256 = hex.EncodeToString(sourceSHA[:])
	receipt.ProjectedSHA256 = receipt.SourceSHA256
	if negotiation == nil || negotiation.version != 1 {
		return original, receipt
	}
	if negotiation.rawOnly && !raw {
		receipt.Reason = "normal_projection_owned_by_sender"
		return original, receipt
	}
	if sourceFormat != "openai-response" {
		receipt.Reason = "unsupported_source_format"
		return original, receipt
	}
	view := clientcompat.ProjectWaitRequest(original)
	receipt.SchemaAccepted, receipt.Changed, receipt.Reason = view.Accepted, view.Changed, view.Reason
	receipt.Declarations, receipt.Fields = view.Declarations, view.Fields
	if view.Changed {
		projectedSHA := sha256.Sum256(view.Body)
		receipt.ProjectedSHA256 = hex.EncodeToString(projectedSHA[:])
	}
	return view.Body, receipt
}

// Observe records bounded local schema evidence, never request contents or a
// claim of upstream delivery/response normalization. The trace owns request ID.
func Observe(ctx context.Context, receipt RequestReceipt, owner string) {
	requesttrace.Get(ctx).Event("wait_integer_request_projection", map[string]any{
		"owner": owner, "direction": "request", "schema_accepted": receipt.SchemaAccepted,
		"changed": receipt.Changed, "reason": receipt.Reason, "source_sha256": receipt.SourceSHA256,
		"projected_sha256": receipt.ProjectedSHA256, "declarations": receipt.Declarations, "fields": receipt.Fields,
	})
}

const preparedKey = "__aiot_wait_integer_prepared_chat"

// preparedChat is in-process only. It associates the pre-flattening schema
// observation with that exact derived Chat body and authenticated negotiation.
// Neither arbitrary metadata nor a later changed body can claim this receipt.
type preparedChat struct {
	negotiation *Negotiation
	bodySHA     [32]byte
	receipt     RequestReceipt
}

func WithPreparedChat(metadata map[string]any, body []byte, receipt RequestReceipt) map[string]any {
	n := FromMetadata(metadata)
	if n == nil || n.rawOnly || !receipt.SchemaAccepted {
		return metadata
	}
	next := make(map[string]any, len(metadata)+1)
	for key, value := range metadata {
		next[key] = value
	}
	next[preparedKey] = preparedChat{n, sha256.Sum256(body), receipt}
	return next
}

func PreparedChatReceipt(metadata map[string]any, body []byte) (RequestReceipt, bool) {
	p, ok := metadata[preparedKey].(preparedChat)
	return p.receipt, ok && p.negotiation != nil && p.negotiation == FromMetadata(metadata) &&
		!p.negotiation.rawOnly && p.bodySHA == sha256.Sum256(body)
}
