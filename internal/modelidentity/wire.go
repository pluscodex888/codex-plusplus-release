// Package modelidentity implements only the negotiated model identity hint.
// It cannot grant routing, account, history, tool execution or billing authority.
package modelidentity

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/summarywire"
)

const VersionHeader = "X-AiOpenTool-Model-Identity-Prompt-Version"
const ProofHeader = "X-AiOpenTool-Model-Identity-Proof"
const MetadataKey = "__aiot_model_identity_negotiation"

type contextKey struct{}

// Negotiation can only be constructed by this package after verification.
type Negotiation struct{ version int }

func FromContext(ctx context.Context) *Negotiation {
	if ctx == nil {
		return nil
	}
	value, _ := ctx.Value(contextKey{}).(*Negotiation)
	return value
}

func FromMetadata(metadata map[string]any) *Negotiation {
	if source, _ := metadata["source"].(string); source != "" {
		// Plugin-host internal generations reuse context but are not this
		// user-facing physical turn, even when their Alt happens to be empty.
		return nil
	}
	value, _ := metadata[MetadataKey].(*Negotiation)
	return value
}

func Clear(headers http.Header) {
	for name := range headers {
		if strings.EqualFold(name, VersionHeader) || strings.EqualFold(name, ProofHeader) {
			delete(headers, name)
		}
	}
}

func verify(headers http.Header, key []byte) error {
	if len(key) < 32 || len(headers.Values(VersionHeader)) != 1 || headers.Get(VersionHeader) != "1" ||
		len(headers.Values(ProofHeader)) != 1 || len(headers.Values(levelwire.SignatureHeader)) != 1 {
		return errors.New("model_identity_negotiation_invalid")
	}
	signature := headers.Get(levelwire.SignatureHeader)
	sig, err := hex.DecodeString(signature)
	if err != nil || len(sig) != sha256.Size {
		return errors.New("model_identity_negotiation_invalid")
	}
	proof, err := hex.DecodeString(headers.Get(ProofHeader))
	if err != nil || len(proof) != sha256.Size {
		return errors.New("model_identity_negotiation_invalid")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("aiot-model-identity-prompt-v1\n1\n" + signature))
	if !hmac.Equal(proof, mac.Sum(nil)) {
		return errors.New("model_identity_negotiation_invalid")
	}
	return nil
}

// Authenticate is called after normal caller and routing authentication.
// The independent MAC binds the opt-in to this already nonce-protected routing
// assertion without changing legacy levelwire v1/v2 signatures.
func Authenticate(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	headers := c.Request.Header
	present := len(headers.Values(VersionHeader)) != 0 || len(headers.Values(ProofHeader)) != 0
	if !present {
		return true
	}
	defer Clear(headers)
	if headers.Get(summarywire.RequestHeader) != "" {
		// Its separate middleware owns authentication and admission. An
		// inherited optional presentation flag must not affect a summary.
		return true
	}
	// New API may convert the authenticated Responses ingress to Chat on this
	// private hop. The same independent proof is mandatory; a public raw header
	// alone never creates negotiation authority.
	validPath := false
	if c.Request.URL != nil {
		switch c.Request.URL.Path {
		case "/v1/responses", "/v1/server-assistant/responses", "/v1/chat/completions", "/v1/server-assistant/chat/completions":
			validPath = true
		}
	}
	if !c.GetBool(levelwire.VerifiedContextKey) || c.Request.Method != http.MethodPost || !validPath {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "model_identity_negotiation_invalid", "type": "invalid_request_error", "message": "Model identity opt-in requires an authenticated internal model request."}})
		return false
	}
	key, err := levelwire.LoadKey()
	if err == nil {
		err = verify(headers, key)
	}
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "model_identity_negotiation_invalid", "type": "invalid_request_error", "message": "Model identity opt-in could not be verified."}})
		return false
	}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), contextKey{}, &Negotiation{version: 1}))
	return true
}
