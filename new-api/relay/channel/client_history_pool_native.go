package channel

import (
	"bytes"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/pkg/clientdualwire"
	"github.com/QuantumNous/new-api/pkg/requestbody"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// This is an explicit rollout capability, never a model-availability probe.
// Old receivers retain their common input.
func clientHistoryPoolNativeTarget(req *http.Request) bool {
	if req == nil || req.URL == nil || req.URL.User != nil || req.URL.RawQuery != "" || req.URL.Fragment != "" || req.URL.RawPath != "" ||
		!isInternalCLIProxyTarget(req.URL.String()) || (req.URL.Path != "/v1/responses" && req.URL.Path != "/v1/responses/compact") ||
		req.Header.Get("Content-Encoding") != "" {
		return false
	}
	contentType, _, parseErr := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if parseErr != nil || contentType != "application/json" {
		return false
	}
	return clientHistoryPoolNativeOrigin(req, "CONTEXT_SUMMARY_CLIENT_DUAL_CPA_ORIGINS")
}

func clientHistoryPoolNativeOrigin(req *http.Request, key string) bool {
	target := strings.ToLower(req.URL.Scheme + "://" + req.URL.Host)
	for _, entry := range strings.Split(os.Getenv(key), ",") {
		u, err := url.Parse(strings.TrimSpace(entry))
		if err == nil && u.User == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" && u.Opaque == "" && strings.ToLower(u.Scheme+"://"+u.Host) == target {
			return true
		}
	}
	return false
}

// This extra capability is deliberately off for receivers that only implement
// the old JSON offer. It signs only the raw assistant source; normal provider
// JSON is never replaced by, or assumed equal to, that independent history.
func applyClientHistoryPoolNativeEnvelope(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, envelope *serverAssistantRawEnvelope) bool {
	if req == nil || req.URL == nil || envelope == nil || req.Method != http.MethodPost || req.URL.Path != "/v1/server-assistant/responses" ||
		req.URL.User != nil || req.URL.RawQuery != "" || req.URL.Fragment != "" || req.URL.RawPath != "" || req.Header.Get("Content-Encoding") != "" ||
		!isInternalCLIProxyTarget(req.URL.String()) || !isServerAssistantRawEnvelopeRequest(req) ||
		!clientHistoryPoolNativeOrigin(req, "CONTEXT_SUMMARY_CLIENT_DUAL_CPA_ORIGINS") ||
		!clientHistoryPoolNativeOrigin(req, "CONTEXT_SUMMARY_CLIENT_DUAL_ASSISTANT_CPA_ORIGINS") ||
		envelope.rawSize <= 0 || envelope.rawSize > clientdualwire.MaxBodyBytes {
		return false
	}
	// All reads use independent cursors. A capability/parse/signature miss must
	// preserve the exact original request, including its reader positions.
	openRaw, err := requestbody.Factory(envelope.rawBody)
	if err != nil {
		return false
	}
	reader, err := openRaw()
	if err != nil {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(reader, clientdualwire.MaxBodyBytes+1))
	_ = reader.Close()
	if err != nil || int64(len(raw)) != envelope.rawSize {
		return false
	}
	return service.ApplyClientHistoryPoolNativeEnvelope(c, info, req, raw, func(out []byte) (requestbody.Open, int64, error) {
		candidate := *envelope
		candidate.rawBody, candidate.rawSize = bytes.NewReader(out), int64(len(out))
		length, err := serverAssistantEnvelopeLength(candidate.prefix, candidate.middle, candidate.suffix, candidate.normalSize, candidate.rawSize)
		if err != nil {
			return nil, 0, err
		}
		open, err := candidate.bodyFactory()
		return open, length, err
	})
}
