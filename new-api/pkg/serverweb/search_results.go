package serverweb

import (
	"bytes"
	"errors"
	"strings"

	"golang.org/x/net/html"
)

// Search cards are the evidence boundary: navigation, ads and links embedded in
// scripts are not results. Unknown/challenge layouts fail rather than inventing
// URLs from the query or returning arbitrary links from the page.
func parseWebResults(data []byte, q Query) ([]Page, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("search engine returned an unreadable page")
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
		if n.Type == html.ElementNode && searchAttr(n, "data-type") == "web" && searchClass(n, "snippet") {
			var link, title, description string
			var card func(*html.Node)
			card = func(c *html.Node) {
				if c.Type == html.ElementNode && searchClass(c, "search-snippet-title") && title == "" {
					for a := c.Parent; a != nil && a != n; a = a.Parent {
						if a.Type == html.ElementNode && a.Data == "a" {
							link, title = searchAttr(a, "href"), searchText(c)
							break
						}
					}
				}
				if c.Type == html.ElementNode && searchClass(c, "generic-snippet") && description == "" {
					description = searchText(c)
				}
				for child := c.FirstChild; child != nil; child = child.NextSibling {
					card(child)
				}
			}
			card(n)
			u, e := PublicURL(link, q.Domains)
			if e == nil && title != "" && !seen[u.String()] {
				seen[u.String()] = true
				pages = append(pages, Page{URL: u.String(), Title: clip(title, 500), Text: clip(description, 2000)})
			}
			return
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	if len(pages) == 0 {
		return nil, errors.New("search engine returned no usable web results; empty, blocked or unsupported page")
	}
	return pages, nil
}

func searchAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func searchClass(n *html.Node, name string) bool {
	for _, token := range strings.Fields(searchAttr(n, "class")) {
		if token == name {
			return true
		}
	}
	return false
}

func searchText(n *html.Node) string {
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(c *html.Node) {
		if c.Type == html.ElementNode && (c.Data == "script" || c.Data == "style" || c.Data == "noscript") {
			return
		}
		if c.Type == html.TextNode {
			out.WriteString(c.Data)
			out.WriteByte(' ')
		}
		for child := c.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(out.String()), " ")
}
