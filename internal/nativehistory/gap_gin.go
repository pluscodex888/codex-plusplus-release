package nativehistory

import (
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/tidwall/gjson"
	"time"
)

// VerifyGapBody leaves ownership of the typed result to the actual boundary:
// ordinary input and raw_request must never reuse each other's authorization.
func VerifyGapBody(c *gin.Context, body []byte) ([]byte, *VerifiedGap, error) {
	clean, envelope, err := ExtractGap(body)
	if err != nil {
		return nil, nil, err
	}
	if envelope == nil {
		return clean, nil, nil
	}
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return nil, nil, ErrRejected
	}
	id := Identity{Verified: c.GetBool(levelwire.VerifiedContextKey), OwnerID: c.GetHeader("X-Answer-User-ID"), SessionID: c.GetHeader("Session_id"), Nonce: c.GetHeader(levelwire.NonceHeader), Method: c.Request.Method, Path: c.Request.URL.EscapedPath()}
	keyID, key, err := LoadKey()
	if err != nil {
		return nil, nil, ErrRejected
	}
	verified, err := VerifyGap(envelope, []byte(gjson.GetBytes(clean, "input").Raw), id, keyID, key, time.Now())
	if err != nil {
		return nil, nil, err
	}
	return clean, verified, nil
}

func HasPrivateField(body []byte) bool {
	return HasField(body) || HasGapField(body) || HasClientDualField(body)
}
