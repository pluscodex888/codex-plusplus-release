package executor

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
)

var openAICompatRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$`)

func validOpenAICompatRequestID(value string) bool {
	lower := strings.ToLower(value)
	return openAICompatRequestIDPattern.MatchString(value) &&
		!strings.HasPrefix(lower, "sk-") && !strings.HasPrefix(lower, "bearer") && !strings.HasPrefix(lower, "basic:")
}

// applyOpenAICompatRequestID forwards the existing request correlation only.
// The logging context wins over a static custom X-Request-ID when it is safe;
// without one, an explicit safe custom ID is retained. Never mint an ID, copy
// arbitrary inbound headers, or send a credential-shaped/invalid custom ID.
func applyOpenAICompatRequestID(req *http.Request) {
	if req == nil {
		return
	}
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	if id := logging.GetRequestID(req.Context()); validOpenAICompatRequestID(id) {
		req.Header.Set("X-Request-ID", id)
		return
	}
	ids := req.Header.Values("X-Request-ID")
	if len(ids) != 1 || !validOpenAICompatRequestID(ids[0]) {
		req.Header.Del("X-Request-ID")
	}
}
