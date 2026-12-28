package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

const NativeHistoryRejectionHeader = "X-Aiot-Native-History-Rejection"
const NativeHistoryRejectionExpectationKey = "__native_history_rejection_expectation"
const nativeHistoryRejectionDomain = "aiopentool/native-checkpoint/rejection/v1\x00"

// Field order is shared with CPA; the independent domain prevents a request
// authorization token from also being used as a rejection receipt.
type nativeHistoryRejectionClaims struct {
	Version            int    `json:"version"`
	KeyID              string `json:"key_id"`
	RequestTokenDigest string `json:"request_token_digest"`
	Code               string `json:"code"`
	Status             int    `json:"status"`
	IssuedAt           int64  `json:"issued_at"`
	ExpiresAt          int64  `json:"expires_at"`
}

// NativeHistoryRejectionExpectation is only created at the server's signing
// point. It is not reconstructed from client headers or a returned error body.
type NativeHistoryRejectionExpectation struct {
	tokenDigest, keyID string
	key                []byte
	expiresAt          int64
}

func (*NativeHistoryRejectionExpectation) String() string     { return "[private native history proof]" }
func (p *NativeHistoryRejectionExpectation) GoString() string { return p.String() }
func (*NativeHistoryRejectionExpectation) MarshalJSON() ([]byte, error) {
	return []byte(`"[private native history proof]"`), nil
}

func NewNativeHistoryRejectionExpectation(token, keyID string, key []byte, expiresAt int64) *NativeHistoryRejectionExpectation {
	if token == "" || len(token) > 16<<10 || keyID == "" || len(key) < 32 || len(key) > 4096 {
		return nil
	}
	digest := sha256.Sum256([]byte(token))
	return &NativeHistoryRejectionExpectation{tokenDigest: hex.EncodeToString(digest[:]), keyID: keyID, key: bytes.Clone(key), expiresAt: expiresAt}
}

type nativeHistoryExpectationContextKey struct{}
type nativeHistoryRejectionContextKey struct{}
type nativeHistoryExpectations struct {
	proofs []*NativeHistoryRejectionExpectation
}

// HasNativeHistoryRequestProof permits a transport restriction, not a history
// projection. It can only observe the private binding established by the sender.
func HasNativeHistoryRequestProof(req *http.Request) bool {
	if req == nil {
		return false
	}
	bound, _ := req.Context().Value(nativeHistoryExpectationContextKey{}).(*nativeHistoryExpectations)
	return bound != nil && len(bound.proofs) > 0
}

// BindNativeHistoryRejectionExpectation must only be called by the internal
// HTTP sender after its projection callback produced this exact outgoing token.
func BindNativeHistoryRejectionExpectation(req *http.Request, token string, p *NativeHistoryRejectionExpectation) {
	BindNativeHistoryRejectionExpectations(req, []string{token}, []*NativeHistoryRejectionExpectation{p})
}

// BindNativeHistoryRejectionExpectations binds only tokens produced for the
// actual physical HTTP request. A private envelope can carry independently
// signed ordinary and raw views; a receipt may reference either one.
func BindNativeHistoryRejectionExpectations(req *http.Request, tokens []string, proofs []*NativeHistoryRejectionExpectation) {
	if req == nil {
		return
	}
	*req = *req.WithContext(context.WithValue(req.Context(), nativeHistoryExpectationContextKey{}, (*nativeHistoryExpectations)(nil)))
	*req = *req.WithContext(context.WithValue(req.Context(), nativeHistoryRejectionContextKey{}, ""))
	if len(tokens) != len(proofs) || len(tokens) > 4 {
		return
	}
	bound := &nativeHistoryExpectations{}
	for i, token := range tokens {
		p := proofs[i]
		if p == nil || token == "" {
			continue
		}
		digest := sha256.Sum256([]byte(token))
		if hex.EncodeToString(digest[:]) == p.tokenDigest {
			bound.proofs = append(bound.proofs, p)
		}
	}
	if len(bound.proofs) != 0 {
		*req = *req.WithContext(context.WithValue(req.Context(), nativeHistoryExpectationContextKey{}, bound))
	}
}

// AuthenticateNativeHistoryRejection consumes an internal-only header. The
// channel layer must first verify the actual request and response destination.
// A receipt alone is insufficient: the parsed HTTP error must agree below.
func AuthenticateNativeHistoryRejection(req *http.Request, resp *http.Response) {
	if resp == nil {
		return
	}
	values := resp.Header.Values(NativeHistoryRejectionHeader)
	resp.Header.Del(NativeHistoryRejectionHeader)
	if resp.Request != nil {
		resp.Request = resp.Request.WithContext(context.WithValue(resp.Request.Context(), nativeHistoryRejectionContextKey{}, ""))
	}
	if req == nil || resp.Request == nil || len(values) != 1 || strings.Contains(values[0], ",") || resp.StatusCode != http.StatusBadRequest {
		return
	}
	bound, _ := req.Context().Value(nativeHistoryExpectationContextKey{}).(*nativeHistoryExpectations)
	if bound == nil || resp.Request.Context().Value(nativeHistoryExpectationContextKey{}) != bound {
		return
	}
	for _, p := range bound.proofs {
		code, ok := p.verify(values[0], resp.StatusCode, time.Now())
		if ok {
			resp.Request = resp.Request.WithContext(context.WithValue(resp.Request.Context(), nativeHistoryRejectionContextKey{}, code))
			return
		}
	}
}

func (p *NativeHistoryRejectionExpectation) verify(token string, status int, now time.Time) (string, bool) {
	if len(token) > 4096 || token == "" || strings.TrimSpace(token) != token {
		return "", false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, p.key)
	_, _ = mac.Write([]byte(nativeHistoryRejectionDomain + parts[0]))
	if !hmac.Equal(mac.Sum(nil), sig) {
		return "", false
	}
	var claims nativeHistoryRejectionClaims
	if common.Unmarshal(raw, &claims) != nil {
		return "", false
	}
	canonical, err := common.Marshal(claims)
	if err != nil || !bytes.Equal(raw, canonical) {
		return "", false // Also rejects duplicate, unknown, or noncanonical fields.
	}
	if claims.Version != 1 || claims.KeyID != p.keyID || claims.RequestTokenDigest != p.tokenDigest || status != http.StatusBadRequest || claims.Status != status || claims.ExpiresAt > p.expiresAt || claims.ExpiresAt <= now.Unix() || claims.IssuedAt > now.Unix()+5 || claims.ExpiresAt <= claims.IssuedAt || claims.ExpiresAt-claims.IssuedAt > 60 {
		return "", false
	}
	switch claims.Code {
	case "native_history_contract_mismatch", "context_compaction_history_unavailable":
		return claims.Code, true
	default:
		return "", false
	}
}

type authenticatedNativeHistoryRejection struct{ cause error }

func (e *authenticatedNativeHistoryRejection) Error() string { return e.cause.Error() }
func (e *authenticatedNativeHistoryRejection) Unwrap() error { return e.cause }

func IsAuthenticatedNativeHistoryRejection(err error) bool {
	var proof *authenticatedNativeHistoryRejection
	return errors.As(err, &proof)
}

func attachAuthenticatedNativeHistoryRejection(resp *http.Response, apiErr *types.NewAPIError) *types.NewAPIError {
	if resp == nil || resp.Request == nil || apiErr == nil || resp.StatusCode != http.StatusBadRequest || apiErr.StatusCode != resp.StatusCode {
		return apiErr
	}
	code, _ := resp.Request.Context().Value(nativeHistoryRejectionContextKey{}).(string)
	if code == "" || fmt.Sprint(apiErr.ToOpenAIError().Code) != code {
		return apiErr
	}
	copy := *apiErr
	cause := copy.Err
	if cause == nil {
		cause = errors.New(code)
	}
	copy.Err = &authenticatedNativeHistoryRejection{cause: cause}
	types.ErrOptionWithSkipRetry()(&copy)
	return &copy
}
