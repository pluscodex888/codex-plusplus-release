package nativewss

import (
	"net/http"
	"strconv"
	"strings"
)

// CardNativeWSSAttribute is the historical per-credential native egress key.
// Codex uses it for native WSS/Cronet; Google provider cards reuse the same
// persisted key for their explicit browser-profile HTTP egress. The global
// default is interpreted by the Codex executor only.
const CardNativeWSSAttribute = "native_wss"

// NativeWSSCardEnabled scopes the native route to one card's attributes. The
// global default is applied by NativeWSSRouteEnabled so this helper remains a
// small, backwards-compatible card-only predicate.
func NativeWSSCardEnabled(attributes map[string]string) bool {
	if len(attributes) == 0 {
		return false
	}
	raw := strings.TrimSpace(attributes[CardNativeWSSAttribute])
	enabled, err := strconv.ParseBool(raw)
	return err == nil && enabled
}

// NativeWSSCardEnabledWithMetadata accepts the persisted credential metadata
// used by the file store as well as the runtime Attributes map.  Attributes
// win when the key is present; this keeps an explicit false value fail-closed
// even if an older credential file still carries a stale metadata flag.
func NativeWSSCardEnabledWithMetadata(attributes map[string]string, metadata map[string]any) bool {
	if attributes != nil {
		if raw, ok := attributes[CardNativeWSSAttribute]; ok {
			enabled, err := strconv.ParseBool(strings.TrimSpace(raw))
			return err == nil && enabled
		}
	}
	if metadata == nil {
		return false
	}
	switch raw := metadata[CardNativeWSSAttribute].(type) {
	case bool:
		return raw
	case string:
		enabled, err := strconv.ParseBool(strings.TrimSpace(raw))
		return err == nil && enabled
	default:
		return false
	}
}

// NativeWSSRouteEnabled returns the effective Codex route policy. A true
// global default wins over all Codex card values; Google callers use the
// card-only predicate and never consult this global setting.
func NativeWSSRouteEnabled(globalDefault bool, attributes map[string]string, metadata map[string]any) bool {
	return globalDefault || NativeWSSCardEnabledWithMetadata(attributes, metadata)
}

// HandshakeFromHTTP converts the already-authenticated HTTP header set used by
// the executor into the native transport contract. Chromium owns the opening
// handshake fields and its pinned user-agent; those caller fields are omitted
// rather than duplicated. An absent Origin uses the explicit HTTPS-derived
// policy in Handshake validation.
func HandshakeFromHTTP(wsURL, proxyURL string, headers http.Header) Handshake {
	h := Handshake{
		URL:          strings.TrimSpace(wsURL),
		ProxyURL:     strings.TrimSpace(proxyURL),
		OriginPolicy: OriginPolicyDeriveHTTPSFromURL,
	}
	for name, values := range headers {
		lower := strings.ToLower(strings.TrimSpace(name))
		switch lower {
		case "upgrade", "connection", "host", "user-agent":
			continue
		case "origin":
			if len(values) > 0 && strings.TrimSpace(values[0]) != "" {
				h.Origin = strings.TrimSpace(values[0])
				h.OriginPolicy = OriginPolicyExplicit
			}
			continue
		case "sec-websocket-protocol":
			for _, value := range values {
				for _, protocol := range strings.Split(value, ",") {
					if protocol = strings.TrimSpace(protocol); protocol != "" {
						h.Subprotocols = append(h.Subprotocols, protocol)
					}
				}
			}
			continue
		case "sec-websocket-key", "sec-websocket-version", "sec-websocket-extensions":
			continue
		}
		for _, value := range values {
			h.Headers = append(h.Headers, Header{Name: name, Value: value})
		}
	}
	return h
}
