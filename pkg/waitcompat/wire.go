// Package waitcompat authenticates request-only wait-schema opt-in. It does not
// advertise capability, normalize responses or grant routing/tool authority.
package waitcompat

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/pkg/levelwire"
)

const (
	VersionHeader = "X-AiOpenTool-Wait-Integer-Request-Version"
	ProofHeader   = "X-AiOpenTool-Wait-Integer-Request-Proof"
)

type contextKey struct{}
type negotiation struct{ owner, token int }

func values(headers http.Header, name string) []string {
	var result []string
	for key, entries := range headers {
		if strings.EqualFold(key, name) {
			result = append(result, entries...)
		}
	}
	return result
}

// Clear also applies to public provider egress and excluded internal summaries.
func Clear(headers http.Header) {
	for name := range headers {
		if strings.EqualFold(name, VersionHeader) || strings.EqualFold(name, ProofHeader) {
			delete(headers, name)
		}
	}
}

// BindAuthenticated must follow ordinary TokenAuth, using its real owner/token.
// Public callers may request only version 1, never supply internal proof. A
// request-only opt-in cannot disable PC response repair or grant tool execution.
func BindAuthenticated(request *http.Request, owner, token int) (*http.Request, error) {
	if request == nil {
		return nil, errors.New("wait_integer_request_negotiation_invalid")
	}
	version, proof := values(request.Header, VersionHeader), values(request.Header, ProofHeader)
	Clear(request.Header)
	ctx := context.WithValue(request.Context(), contextKey{}, (*negotiation)(nil))
	request = request.WithContext(ctx)
	if len(version) == 0 && len(proof) == 0 {
		return request, nil
	}
	if len(version) != 1 || version[0] != "1" || len(proof) != 0 || owner <= 0 || token <= 0 ||
		request.Method != http.MethodPost || request.URL == nil || request.URL.EscapedPath() != "/v1/responses" {
		return request, errors.New("wait_integer_request_negotiation_invalid")
	}
	return request.WithContext(context.WithValue(ctx, contextKey{}, &negotiation{owner: owner, token: token})), nil
}

func Requested(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	n, _ := ctx.Value(contextKey{}).(*negotiation)
	return n != nil
}

func Matches(ctx context.Context, owner int) bool {
	if ctx == nil {
		return false
	}
	n, _ := ctx.Value(contextKey{}).(*negotiation)
	return n != nil && owner > 0 && owner == n.owner && n.token > 0
}

// Sign follows applyAnswerIdentityHeaders on an eligible internal CPA request.
// Its caller must first check Matches and exclude private summary/compact work.
// Only the new feature MAC is added; the ordinary signature, nonce, permissions,
// owner/session and request identity remain unchanged. This is not a body proof.
func Sign(headers http.Header, key []byte, owner int, now time.Time) error {
	Clear(headers)
	signatures, users := values(headers, levelwire.SignatureHeader), values(headers, "X-Answer-User-ID")
	methods, paths := values(headers, "X-Answer-Level-Method"), values(headers, "X-Answer-Level-Path")
	validPath := false
	if len(paths) == 1 {
		switch paths[0] {
		case "/v1/responses", "/v1/server-assistant/responses", "/v1/chat/completions", "/v1/server-assistant/chat/completions":
			validPath = true
		}
	}
	if owner <= 0 || len(signatures) != 1 || len(users) != 1 || users[0] != strconv.Itoa(owner) ||
		len(methods) != 1 || methods[0] != http.MethodPost || !validPath {
		return errors.New("wait_integer_request_identity_missing")
	}
	if err := levelwire.Verify(headers, key, now); err != nil {
		return errors.New("wait_integer_request_identity_invalid")
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("aiot-wait-integer-request-v1\n1\n" + signatures[0]))
	headers.Set(VersionHeader, "1")
	headers.Set(ProofHeader, hex.EncodeToString(mac.Sum(nil)))
	return nil
}
