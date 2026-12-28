package auth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/serverassistant"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

var codexAccountModelRejection = regexp.MustCompile(`^The '[A-Za-z0-9][A-Za-z0-9._:-]{0,127}' model is not supported when using Codex with a ChatGPT account\.$`)

// A definite account-capability refusal can advance the configured cross-pool
// chain. It does not authorize credential rotation or invent a replacement model.
// Generic invalid models, nested/quoted text and conflicting fields remain
// terminal. Run still enforces signed permission, billing and output commitment.
func accountModelAdmissionRejected(err error) bool {
	if serverassistant.IsNoReplay(err) {
		return false
	}
	var status ce.StatusError
	if !errors.As(err, &status) || status.StatusCode() != http.StatusBadRequest {
		return false
	}
	raw := status.Error()
	if len(raw) > 512 {
		return false
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	token, e := decoder.Token()
	if e != nil || token != json.Delim('{') {
		return false
	}
	token, e = decoder.Token()
	if e != nil || token != "detail" {
		return false
	}
	var detail string
	if decoder.Decode(&detail) != nil || decoder.More() {
		return false
	}
	token, e = decoder.Token()
	if e != nil || token != json.Delim('}') {
		return false
	}
	if _, e = decoder.Token(); e != io.EOF {
		return false
	}
	return codexAccountModelRejection.MatchString(detail)
}
