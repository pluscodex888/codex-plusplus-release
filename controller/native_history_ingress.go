package controller

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Private projections are created after admission for a specific physical CPA
// hop. A public caller must not inject one, even on a passthrough channel or
// when the receiver has not yet been upgraded. Do not interpret text in user
// messages as a protocol field, or rewrite the original cached body.
func rejectClientNativeHistoryProof(c *gin.Context) error {
	// Match UnmarshalBodyReusable's JSON discriminator exactly, including its
	// accepted application/json suffixes. A narrower MIME test can be bypassed.
	if c == nil || c.Request == nil || !strings.HasPrefix(c.GetHeader("Content-Type"), gin.MIMEJSON) {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return err
	}
	body, err := storage.Bytes()
	if err != nil {
		return err
	}
	reserved := false
	gjson.ParseBytes(body).ForEach(func(key, _ gjson.Result) bool {
		switch key.String() {
		case "_codexpp_native_gap", "_codexpp_native_history":
			reserved = true
			return false
		}
		return true
	})
	if reserved {
		return errors.New("native history projection fields are reserved for server delivery")
	}
	return nil
}
