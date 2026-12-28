package nativehistory

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/tidwall/gjson"
	"time"
)

// ProtectedLogging identifies authenticated portable source on this request.
// A caller-supplied header or untyped context hint cannot enable this policy.
func ProtectedLogging(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	c, ok := ctx.Value("gin").(*gin.Context)
	if !ok || c == nil {
		return false
	}
	value, exists := c.Get(MetadataKey)
	verified, ok := value.(*Verified)
	if exists && ok && verified != nil {
		return true
	}
	dual, _ := c.Get(ClientDualMetadataKey)
	if verifiedDual, ok := dual.(*VerifiedClientDual); ok && verifiedDual != nil {
		return true
	}
	assistantDual, _ := c.Get(AssistantClientDualMetadataKey)
	if verifiedDual, ok := assistantDual.(*VerifiedClientDual); ok && verifiedDual != nil {
		return true
	}
	gap, _ := c.Get(GapMetadataKey)
	verifiedGap, ok := gap.(*VerifiedGap)
	return ok && verifiedGap != nil
}

// Consume runs after ordinary identity and full-wire pool proof verification.
// Unsupported HTTP routes reject the contract; they never forward its body.
func Consume(c *gin.Context, body []byte) ([]byte, error) {
	if HasClientDualField(body) {
		return consumeClientDualGin(c, body)
	}
	if HasGapField(body) {
		clean, verified, err := VerifyGapBody(c, body)
		if err != nil {
			return nil, err
		}
		if verified != nil {
			c.Set(GapMetadataKey, verified)
		}
		return clean, nil
	}
	clean, e, err := Extract(body)
	if err != nil {
		return nil, ErrRejected
	}
	if e == nil {
		return clean, nil
	}
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return nil, ErrRejected
	}
	id := Identity{Verified: c.GetBool(levelwire.VerifiedContextKey), OwnerID: c.GetHeader("X-Answer-User-ID"), SessionID: c.GetHeader("Session_id"), Nonce: c.GetHeader(levelwire.NonceHeader), Method: c.Request.Method, Path: c.Request.URL.EscapedPath()}
	keyID, key, err := LoadKey()
	if err != nil {
		return nil, ErrRejected
	}
	verified, err := Verify(e, []byte(gjson.GetBytes(clean, "input").Raw), id, keyID, key, time.Now())
	if err != nil {
		return nil, ErrRejected
	}
	c.Set(MetadataKey, verified)
	return clean, nil
}

// PublicMetadata is a shallow copy for external plugins. It never hands the
// private typed authorization (including its projection methods) to a plugin.
func PublicMetadata(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	out := make(map[string]any, len(source))
	for k, v := range source {
		if k != MetadataKey && k != GapMetadataKey && k != ClientDualMetadataKey && k != AssistantClientDualMetadataKey {
			out[k] = v
		}
	}
	return out
}
