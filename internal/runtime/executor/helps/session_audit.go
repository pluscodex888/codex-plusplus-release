package helps

import (
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
)

// ObserveUpstreamSession snapshots the final outbound values for this attempt.
// It never infers either field from the other or from the incoming body.
// The reporter is per attempt, avoiding cross-card/retry context contamination.
func (r *UsageReporter) ObserveUpstreamSession(headers http.Header, body []byte) {
	if r == nil {
		return
	}
	r.sessionAuditObserved = true
	r.sessionID = UpstreamSessionID(headers)
	r.promptCacheKey = ""
	value := gjson.GetBytes(body, "prompt_cache_key")
	if value.Type == gjson.String {
		r.promptCacheKey = value.String()
	}
}

func UpstreamSessionID(headers http.Header) string {
	for key, values := range headers {
		if strings.EqualFold(key, "Session_id") && len(values) > 0 {
			return values[0]
		}
	}
	return ""
}
