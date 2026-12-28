package auth

import (
	"errors"
	"net/http"

	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
)

// A definite Google resource refusal may advance the configured stage before
// output is committed. This is not permission to retry the same credential,
// arbitrary 404s, client file errors, or an accepted assistant operation.
func poolGoogleEntityUnavailable(err error) bool {
	var status ce.StatusError
	if !errors.As(err, &status) || status.StatusCode() != http.StatusNotFound {
		return false
	}
	raw := status.Error()
	if len(raw) > 4096 || !gjson.Valid(raw) {
		return false
	}
	return gjson.Get(raw, "error.code").Type == gjson.Number &&
		gjson.Get(raw, "error.code").Int() == 404 &&
		gjson.Get(raw, "error.status").String() == "NOT_FOUND" &&
		gjson.Get(raw, "error.message").String() == "Requested entity was not found."
}
