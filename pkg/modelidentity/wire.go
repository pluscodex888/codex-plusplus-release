// Package modelidentity carries an authenticated opt-in for one generated
// identity hint. It does not grant model, account, history or billing authority.
package modelidentity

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

const VersionHeader = "X-AiOpenTool-Model-Identity-Prompt-Version"
const ProofHeader = "X-AiOpenTool-Model-Identity-Proof"

type contextKey struct{}
type negotiation struct {
	owner int
	token int
}

// AdvertiseReady describes this release's implemented request capability.
// Deployment must activate the CPA receiver before exposing this sender;
// rollback withdraws this advertisement before removing receiver support.
func AdvertiseReady() bool { return true }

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

// BindAuthenticated must be called only after the ordinary TokenAuth checks.
// The caller supplies the validated token's owner, never a request identity
// header. Incoming transport proofs are forbidden at this public boundary.
func BindAuthenticated(request *http.Request, owner, token int) (*http.Request, error) {
	version, proof := values(request.Header, VersionHeader), values(request.Header, ProofHeader)
	Clear(request.Header)
	// A reused context cannot carry an earlier request's opt-in.
	ctx := context.WithValue(request.Context(), contextKey{}, (*negotiation)(nil))
	request = request.WithContext(ctx)
	if len(version) == 0 && len(proof) == 0 {
		return request, nil
	}
	if len(version) != 1 || version[0] != "1" || len(proof) != 0 ||
		owner <= 0 || token <= 0 || request.Method != http.MethodPost ||
		request.URL == nil || request.URL.Path != "/v1/responses" {
		return request, errors.New("model_identity_negotiation_invalid")
	}
	return request.WithContext(context.WithValue(ctx, contextKey{}, &negotiation{owner: owner, token: token})), nil
}

func Requested(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	value, _ := ctx.Value(contextKey{}).(*negotiation)
	return value != nil
}

func Matches(ctx context.Context, owner int) bool {
	if ctx == nil {
		return false
	}
	value, _ := ctx.Value(contextKey{}).(*negotiation)
	return value != nil && owner > 0 && value.owner == owner && value.token > 0
}

// Sign binds the feature opt-in to the exact, freshly signed levelwire
// assertion. The existing MAC authenticates owner/session/method/path/nonce;
// this independent MAC adds only the feature version. It is not a body proof.
func Sign(headers http.Header, key []byte, owner int, now time.Time) error {
	Clear(headers)
	signatures := values(headers, levelwire.SignatureHeader)
	if len(signatures) != 1 || headers.Get("X-Answer-User-ID") != strconv.Itoa(owner) {
		return errors.New("model_identity_identity_missing")
	}
	if err := levelwire.Verify(headers, key, now); err != nil {
		return errors.New("model_identity_identity_invalid")
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("aiot-model-identity-prompt-v1\n1\n" + signatures[0]))
	headers.Set(VersionHeader, "1")
	headers.Set(ProofHeader, hex.EncodeToString(mac.Sum(nil)))
	return nil
}
