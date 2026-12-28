package egress

import "strings"

// The native profile is recognized for configuration compatibility only.
// newCronetTransport rejects it. No native asset is linked into this build.
const (
	CronetChromiumVersion     = "150"
	CronetProfileID           = "unavailable"
	CronetSourceCommit        = ""
	CronetWindowsSHA256       = ""
	CronetLinuxSHA256         = ""
	CronetLinuxSize           = 0
	Chrome133BrowserUserAgent = "CLIProxyAPI/7"
	GoogleBrowserUserAgent    = Chrome133BrowserUserAgent
	CodexRelayUserAgent       = "CLIProxyAPI/7"
)

func NormalizeCronetUserAgent(raw string) string {
	if raw = strings.TrimSpace(raw); raw != "" {
		return raw
	}
	return defaultCronetUserAgent()
}
func defaultCronetUserAgent() string { return CodexRelayUserAgent }
