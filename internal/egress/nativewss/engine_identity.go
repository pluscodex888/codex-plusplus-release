package nativewss

import (
	"fmt"
	"strings"
)

// This exact shipped Linux ABI validates a legacy product string at engine
// creation. It is an internal constructor argument, never a wire identity.
// Every Dial supplies the declared application identity explicitly below.
const legacyLinuxEngineSHA = "33652340109d342fc20787c6d9f4f07568b5f0eff69bcfddf81086915d192fbd"

func engineConstructorUserAgent(hash, platform, wireUserAgent string) string {
	if platform == "linux" && strings.EqualFold(hash, legacyLinuxEngineSHA) && wireUserAgent == NativeUserAgent() {
		return "AnswerClient/0.1 (Linux; x86_64) Chromium/143.0.7499.109"
	}
	return wireUserAgent
}

// Bind the application header on a private handshake before any native call.
// Reject contradictory caller values instead of silently replacing them. A
// missing header must not expose the helper's constructor default on the wire.
func bindWireUserAgent(h Handshake, userAgent string) (Handshake, error) {
	if userAgent == "" || hasHeaderControl(userAgent) || (h.UserAgent != "" && h.UserAgent != userAgent) {
		return Handshake{}, fmt.Errorf("%w: user agent does not match declared identity", ErrInvalidHandshake)
	}
	owned := h.Owned()
	headers := make([]Header, 0, len(owned.Headers)+1)
	for _, header := range owned.Headers {
		if strings.EqualFold(header.Name, "User-Agent") {
			if header.Value != userAgent {
				return Handshake{}, fmt.Errorf("%w: conflicting user agent header", ErrInvalidHandshake)
			}
			continue
		}
		headers = append(headers, header)
	}
	owned.UserAgent = userAgent
	owned.Headers = append(headers, Header{Name: "User-Agent", Value: userAgent})
	return owned, nil
}
