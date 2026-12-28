package serverweb

import (
	"bytes"
	"errors"
	"net/url"

	"golang.org/x/net/html"
)

// Consume only ordinary result cards, excluding navigation, ads, scripts and
// challenge pages. A 200 response by itself does not prove search succeeded.
func parseDuckDuckGoResults(data []byte, q Query) ([]Page, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("secondary search returned an unreadable page")
	}
	limit := 8
	if q.ContextSize == "low" {
		limit = 3
	} else if q.ContextSize == "medium" {
		limit = 5
	}
	pages := []Page{}
	seen := map[string]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if len(pages) >= limit {
			return
		}
		if n.Type == html.ElementNode && n.Data == "div" && searchClass(n, "result") && searchClass(n, "web-result") && !searchClass(n, "result--ad") {
			var href, title, text string
			var card func(*html.Node)
			card = func(c *html.Node) {
				if c.Type == html.ElementNode {
					if c.Data == "script" || c.Data == "style" {
						return
					}
					if c.Data == "a" && searchClass(c, "result__a") && href == "" {
						href, title = searchAttr(c, "href"), searchText(c)
					}
					if searchClass(c, "result__snippet") && text == "" {
						text = searchText(c)
					}
				}
				for child := c.FirstChild; child != nil; child = child.NextSibling {
					card(child)
				}
			}
			card(n)
			if target, ok := duckDuckGoResultTarget(href); ok {
				if u, e := PublicURL(target, q.Domains); e == nil && title != "" && !seen[u.String()] {
					seen[u.String()] = true
					pages = append(pages, Page{URL: u.String(), Title: clip(title, 500), Text: clip(text, 2000)})
				}
			}
			return
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	if len(pages) == 0 {
		return nil, errors.New("secondary search returned no usable web results; empty, blocked or unsupported page")
	}
	return pages, nil
}

func duckDuckGoResultTarget(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	if u.Hostname() == "duckduckgo.com" || u.Hostname() == "html.duckduckgo.com" || u.Host == "" {
		if u.Path != "/l/" || u.User != nil || u.Port() != "" {
			return "", false
		}
		target := u.Query().Get("uddg")
		return target, target != ""
	}
	return raw, true
}
