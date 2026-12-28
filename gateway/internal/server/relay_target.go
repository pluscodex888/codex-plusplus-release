package server

import (
	"fmt"
	"net/url"
	"strings"
)

func (s *Server) relayBaseURL(answerValue string) (string, error) {
	value := strings.TrimSpace(answerValue)
	if s.cfg.RelayInternalBaseURL != "" {
		value = s.cfg.RelayInternalBaseURL
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("invalid relay base URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("relay base URL contains forbidden components")
	}
	path := strings.TrimRight(parsed.EscapedPath(), "/")
	if path != "" && !strings.EqualFold(path, "/v1") {
		return "", fmt.Errorf("relay base URL path is not allowed")
	}
	if s.cfg.RelayInternalBaseURL == "" && !hostAllowed(parsed.Host, s.cfg.RelayAllowedHosts) {
		return "", fmt.Errorf("relay host is not allowed")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed.String(), nil
}

func hostAllowed(host string, allowed []string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	for _, item := range allowed {
		if host == item {
			return true
		}
	}
	return false
}
