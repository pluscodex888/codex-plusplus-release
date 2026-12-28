package common

import (
	"net/url"
	"os"
	"strings"
)

const agentCenterReturnPath = "/"

// AgentCenterURL returns the complete public SSO entry exposed to the web
// console. An invalid or missing origin keeps the optional entry disabled.
func AgentCenterURL() string {
	return buildAgentCenterURL(os.Getenv("AGENT_SITE_URL"))
}

func buildAgentCenterURL(rawSiteURL string) string {
	siteURL, err := url.Parse(strings.TrimSpace(rawSiteURL))
	if err != nil || siteURL == nil {
		return ""
	}
	if strings.ToLower(siteURL.Scheme) != "https" ||
		siteURL.Host == "" ||
		siteURL.Hostname() == "" ||
		siteURL.User != nil ||
		siteURL.RawQuery != "" ||
		siteURL.Fragment != "" ||
		(siteURL.Path != "" && siteURL.Path != "/") {
		return ""
	}

	siteURL.Path = "/sso/start"
	siteURL.RawPath = ""
	query := url.Values{}
	query.Set("return_path", agentCenterReturnPath)
	siteURL.RawQuery = query.Encode()
	return siteURL.String()
}
