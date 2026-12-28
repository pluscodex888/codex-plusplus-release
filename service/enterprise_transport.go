package service

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// A reviewed private ingress can bypass the public site's browser firewall.
// The URL, Host, TLS certificate verification and signed path stay unchanged.
func enterprisePinnedTransport(baseURL, connectAddress string) (*http.Transport, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if connectAddress == "" {
		return t, nil
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, fmt.Errorf("enterprise pinned ingress requires HTTPS")
	}
	host, port, err := net.SplitHostPort(connectAddress)
	ip := net.ParseIP(host)
	if err != nil || ip == nil || (!ip.IsPrivate() && !ip.IsLoopback()) || port == "" {
		return nil, fmt.Errorf("enterprise ingress must be a private IP and port")
	}
	t.Proxy = nil
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		requested, _, err := net.SplitHostPort(address)
		if err != nil || !strings.EqualFold(requested, u.Hostname()) {
			return nil, fmt.Errorf("enterprise ingress origin mismatch")
		}
		return dialer.DialContext(ctx, network, connectAddress)
	}
	return t, nil
}

func enterpriseOutboundClient(credential *enterpriseInternalCredential, timeout time.Duration) (*http.Client, func(), error) {
	transport, err := enterprisePinnedTransport(credential.BaseURL, credential.ConnectAddress)
	if err != nil {
		return nil, nil, err
	}
	return &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}, transport.CloseIdleConnections, nil
}
