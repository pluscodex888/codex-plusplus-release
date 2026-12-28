package serverweb

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/net/html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/pkg/requesttrace"
)

var domainPattern = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$`)

func ValidDomain(s string) bool {
	return len(s) <= 253 && strings.Contains(s, ".") && domainPattern.MatchString(s) && !strings.Contains(s, "..")
}
func PublicURL(raw string, domains []string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil {
		return nil, e
	}
	host := strings.ToLower(u.Hostname())
	if (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || !ValidDomain(host) || u.Port() != "" && u.Port() != "80" && u.Port() != "443" {
		return nil, errors.New("web search accepts only public HTTP(S) URLs")
	}
	if strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, errors.New("private web address is not allowed")
	}
	if addr, e := netip.ParseAddr(host); e == nil && !PublicIP(addr) {
		return nil, errors.New("private web address is not allowed")
	}
	if len(domains) > 0 {
		ok := false
		for _, d := range domains {
			if host == d || strings.HasSuffix(host, "."+d) {
				ok = true
			}
		}
		if !ok {
			return nil, errors.New("URL is outside allowed search domains")
		}
	}
	return u, nil
}
func PublicIP(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32"} {
		if netip.MustParsePrefix(p).Contains(a) {
			return false
		}
	}
	return true
}
func searchHTTPClient() *http.Client {
	tr := &http.Transport{TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 12 * time.Second, DisableKeepAlives: true}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, e := net.SplitHostPort(address)
		if e != nil {
			return nil, e
		}
		ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if e != nil {
			return nil, e
		}
		if len(ips) == 0 {
			return nil, errors.New("empty search DNS result")
		}
		// Validate all DNS answers and dial the validated literal, preventing DNS
		// rebinding between validation and connection. Redirects use the same gate.
		for _, ip := range ips {
			if !PublicIP(ip) {
				return nil, errors.New("search DNS resolved to a private address")
			}
		}
		var last error
		for _, ip := range ips {
			conn, e := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if e == nil {
				return conn, nil
			}
			last = e
		}
		return nil, last
	}
	return &http.Client{Transport: tr, Timeout: 20 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 4 {
			return errors.New("search redirect limit")
		}
		_, e := PublicURL(r.URL.String(), nil)
		return e
	}}
}

// Execute uses public search results; it does not need an OpenAI search account,
// invoke another model, or open the gateway's private network to model URLs.
func Execute(ctx context.Context, q Query) ([]Page, error) {
	return execute(ctx, q, searchHTTPClient())
}
func execute(ctx context.Context, q Query, client *http.Client) ([]Page, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	pages, primary := executeSource(ctx, q, client, false)
	var status *webHTTPStatusError
	if primary == nil || q.Action != "search" || q.CacheOnly || ctx.Err() != nil ||
		!errors.As(primary, &status) || (status.status != 429 && (status.status < 500 || status.status > 599)) {
		return pages, primary
	}
	// One read-only alternative within the same deadline. Do not retry the
	// blocked engine, another model round, client tools, or cache-only access.
	requesttrace.Get(ctx).Event("server_web_source_fallback", map[string]any{"primary_status": status.status, "from": "brave", "to": "duckduckgo"})
	pages, secondary := executeSource(ctx, q, client, true)
	if secondary != nil {
		return nil, fmt.Errorf("search sources unavailable (primary: %v; secondary: %w)", primary, secondary)
	}
	return pages, nil
}

type webHTTPStatusError struct{ status int }

func (e *webHTTPStatusError) Error() string { return fmt.Sprintf("web request HTTP %d", e.status) }

func executeSource(ctx context.Context, q Query, client *http.Client, secondary bool) ([]Page, error) {
	if q.CacheOnly {
		return nil, errors.New("server web cache-only miss; live access is disabled")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var target string
	switch q.Action {
	case "search", "image_search":
		query := strings.TrimSpace(q.Query)
		if query == "" || len(query) > 8000 {
			return nil, errors.New("invalid search query")
		}
		if len(q.Domains) > 0 {
			scopes := []string{}
			for _, d := range q.Domains {
				if !ValidDomain(d) {
					return nil, errors.New("invalid search domain")
				}
				scopes = append(scopes, "site:"+d)
			}
			query += " (" + strings.Join(scopes, " OR ") + ")"
		}
		// The RSS endpoint previously returned unrelated results with HTTP 200.
		// Read concrete web-result cards from the public search page instead.
		target = "https://search.brave.com/search?source=web&q=" + url.QueryEscape(query)
		if secondary {
			target = "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(query)
		}
		if q.Action == "image_search" {
			target = "https://www.bing.com/images/search?q=" + url.QueryEscape(query)
		}
	case "open", "find":
		if q.Action == "find" {
			if err := validateFindPattern(q.Pattern); err != nil {
				return nil, err
			}
		}
		u, e := PublicURL(q.URL, q.Domains)
		if e != nil {
			return nil, e
		}
		target = u.String()
	default:
		return nil, errors.New("unsupported web action")
	}
	// Enforce the requested domain scope before following an open-page redirect.
	originalRedirect := client.CheckRedirect
	bounded := *client
	bounded.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 4 {
			return errors.New("search redirect limit")
		}
		var scope []string
		if q.Action == "open" || q.Action == "find" {
			scope = q.Domains
		}
		if _, err := PublicURL(r.URL.String(), scope); err != nil {
			return err
		}
		if originalRedirect != nil {
			return originalRedirect(r, via)
		}
		return nil
	}
	client = &bounded
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; NewAPIWebReader/1.0)")
	if secondary {
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36")
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, fmt.Errorf("web request failed: %w", e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &webHTTPStatusError{status: resp.StatusCode}
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024+1))
	if e != nil {
		return nil, e
	}
	if len(data) > 2*1024*1024 {
		return nil, errors.New("web page exceeds 2 MiB")
	}
	if q.Action == "image_search" {
		return parseImageResults(data, q)
	}
	if q.Action == "search" {
		if secondary {
			return parseDuckDuckGoResults(data, q)
		}
		return parseWebResults(data, q)
	}
	if _, e = PublicURL(resp.Request.URL.String(), q.Domains); e != nil {
		return nil, e
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") && !strings.Contains(ct, "text/plain") {
		return nil, errors.New("unsupported web page content type")
	}
	document, e := html.Parse(strings.NewReader(string(data)))
	if e != nil {
		return nil, e
	}
	title := ""
	var find func(*html.Node)
	find = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "title" && n.FirstChild != nil {
			title = n.FirstChild.Data
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c)
		}
	}
	find(document)
	text := string(data)
	if strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		text = plainText(text)
	}
	if text == "" {
		return nil, errors.New("web page has no readable text")
	}
	page := Page{URL: resp.Request.URL.String(), Title: clip(title, 500)}
	if q.Action == "find" {
		// Find against the entire bounded page, including text beyond open's excerpt.
		page.Find = findInPage(text, q.Pattern)
	} else {
		page.Text = clip(text, 24000)
		if strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
			page.Links = pageLinks(document, resp.Request.URL)
		}
	}
	return []Page{page}, nil
}

// Links are evidence from the fetched page, not additional requests. Resolve
// relative references against its final URL; following a link remains subject
// to the normal URL, domain and DNS checks on the next explicit open call.
func pageLinks(document *html.Node, pageURL *url.URL) []PageLink {
	links := []PageLink{}
	seen := map[PageLink]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if len(links) >= 100 {
			return
		}
		if n.Type == html.ElementNode {
			if n.Data == "script" || n.Data == "style" || n.Data == "noscript" {
				return
			}
			if n.Data == "a" {
				href := strings.TrimSpace(searchAttr(n, "href"))
				if href != "" && len(href) <= 4096 {
					if ref, err := url.Parse(href); err == nil {
						resolved := pageURL.ResolveReference(ref).String()
						if _, err = PublicURL(resolved, nil); err == nil && len(resolved) <= 4096 {
							link := PageLink{Href: resolved, Text: clip(searchText(n), 300)}
							if !seen[link] {
								seen[link] = true
								links = append(links, link)
							}
						}
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(document)
	return links
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
func plainText(s string) string {
	doc, e := html.Parse(strings.NewReader(s))
	if e != nil {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style" || n.Data == "noscript") {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return strings.Join(strings.Fields(b.String()), " ")
}
