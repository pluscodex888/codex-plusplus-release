package dohresolver

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const Provider = "alidns-doh"

var aliDNSAddresses = []string{"223.5.5.5", "223.6.6.6"}

type cacheEntry struct {
	addresses []string
	expiresAt time.Time
	next      int
}

type resolver struct {
	dialer *net.Dialer
	client *http.Client
	mu     sync.Mutex
	cache  map[string]*cacheEntry
}

type aliDNSResponse struct {
	Status int            `json:"Status"`
	Answer []aliDNSAnswer `json:"Answer"`
}

type aliDNSAnswer struct {
	TTL  int    `json:"TTL"`
	Type int    `json:"type"`
	Data string `json:"data"`
}

func NewHTTPTransport(base *http.Transport) *http.Transport {
	transport := base
	if transport == nil {
		transport = http.DefaultTransport.(*http.Transport)
	}
	transport = transport.Clone()
	transport.DialContext = newResolver().dialContext
	return transport
}

func newResolver() *resolver {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	dohTransport := http.DefaultTransport.(*http.Transport).Clone()
	dohTransport.Proxy = nil
	dohTransport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if !isAliDNSAddress(host) {
			return nil, fmt.Errorf("refusing non-AliDNS DoH endpoint %q", host)
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(host, port))
	}
	dohTransport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: "dns.alidns.com"}
	return &resolver{
		dialer: dialer,
		client: &http.Client{
			Transport: dohTransport,
			Timeout:   8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		cache: make(map[string]*cacheEntry),
	}
}

func (r *resolver) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if useSystemResolver(host) {
		return r.dialer.DialContext(ctx, network, address)
	}
	addresses, err := r.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, resolved := range addresses {
		connection, dialErr := r.dialer.DialContext(ctx, network, net.JoinHostPort(resolved, port))
		if dialErr == nil {
			return connection, nil
		}
		lastErr = dialErr
	}
	return nil, fmt.Errorf("AliDNS DoH addresses for %s were unreachable: %w", host, lastErr)
}

func (r *resolver) resolve(ctx context.Context, host string) ([]string, error) {
	normalized := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	r.mu.Lock()
	if cached := r.cache[normalized]; cached != nil && time.Now().Before(cached.expiresAt) && len(cached.addresses) > 0 {
		start := cached.next % len(cached.addresses)
		cached.next = (cached.next + 1) % len(cached.addresses)
		addresses := append([]string(nil), cached.addresses[start:]...)
		addresses = append(addresses, cached.addresses[:start]...)
		r.mu.Unlock()
		return addresses, nil
	}
	r.mu.Unlock()

	var lastErr error
	for _, dohAddress := range aliDNSAddresses {
		addresses, ttl, err := r.query(ctx, dohAddress, normalized)
		if err != nil {
			lastErr = err
			continue
		}
		r.mu.Lock()
		r.cache[normalized] = &cacheEntry{addresses: append([]string(nil), addresses...), expiresAt: time.Now().Add(ttl), next: 1}
		r.mu.Unlock()
		return addresses, nil
	}
	return nil, fmt.Errorf("AliDNS DoH could not resolve %s: %w", normalized, lastErr)
}

func (r *resolver) query(ctx context.Context, dohAddress, host string) ([]string, time.Duration, error) {
	endpoint := url.URL{Scheme: "https", Host: dohAddress, Path: "/resolve"}
	query := endpoint.Query()
	query.Set("name", host)
	query.Set("type", "A")
	endpoint.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, 0, err
	}
	request.Host = "dns.alidns.com"
	request.Header.Set("Accept", "application/dns-json")
	response, err := r.client.Do(request)
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("AliDNS DoH returned HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return nil, 0, err
	}
	return parseResponse(raw)
}

func parseResponse(raw []byte) ([]string, time.Duration, error) {
	var decoded aliDNSResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, 0, fmt.Errorf("decode AliDNS DoH response: %w", err)
	}
	if decoded.Status != 0 {
		return nil, 0, fmt.Errorf("AliDNS DoH returned DNS status %d", decoded.Status)
	}
	seen := make(map[string]struct{})
	addresses := make([]string, 0, len(decoded.Answer))
	ttl := 10 * time.Minute
	for _, answer := range decoded.Answer {
		ip := net.ParseIP(strings.TrimSpace(answer.Data))
		if answer.Type != 1 || ip == nil || ip.To4() == nil {
			continue
		}
		address := ip.String()
		if _, exists := seen[address]; exists {
			continue
		}
		seen[address] = struct{}{}
		addresses = append(addresses, address)
		answerTTL := time.Duration(max(answer.TTL, 1)) * time.Second
		if answerTTL < ttl {
			ttl = answerTTL
		}
	}
	if len(addresses) == 0 {
		return nil, 0, fmt.Errorf("AliDNS DoH returned no IPv4 address")
	}
	if ttl < 30*time.Second {
		ttl = 30 * time.Second
	}
	if ttl > 10*time.Minute {
		ttl = 10 * time.Minute
	}
	return addresses, ttl, nil
}

func useSystemResolver(host string) bool {
	normalized := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if normalized == "localhost" || net.ParseIP(normalized) != nil {
		return true
	}
	return !strings.Contains(normalized, ".") || strings.HasSuffix(normalized, ".local") || strings.HasSuffix(normalized, ".internal")
}

func isAliDNSAddress(host string) bool {
	normalized := net.ParseIP(strings.TrimSpace(host))
	if normalized == nil {
		return false
	}
	for _, allowed := range aliDNSAddresses {
		if normalized.Equal(net.ParseIP(allowed)) {
			return true
		}
	}
	return false
}
