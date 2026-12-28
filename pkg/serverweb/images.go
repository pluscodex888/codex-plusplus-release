package serverweb

import (
	"bytes"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/net/html"
)

// Bing exposes image/source metadata on image result anchors. Never fabricate
// URLs from captions or report an HTML challenge page as a successful search.
func parseImageResults(data []byte, q Query) ([]Page, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	limit := 8
	if q.ContextSize == "low" {
		limit = 3
	} else if q.ContextSize == "medium" {
		limit = 5
	}
	pages := []Page{}
	seen := map[string]bool{}
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if len(pages) >= limit {
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			class, metadata := "", ""
			for _, a := range n.Attr {
				if a.Key == "class" {
					class = a.Val
				}
				if a.Key == "m" {
					metadata = a.Val
				}
			}
			if strings.Contains(" "+class+" ", " iusc ") {
				var record struct {
					Image       string `json:"murl"`
					Source      string `json:"purl"`
					Title       string `json:"t"`
					Description string `json:"desc"`
				}
				if common.Unmarshal([]byte(metadata), &record) == nil && !seen[record.Image] {
					_, sourceErr := PublicURL(record.Source, q.Domains)
					_, imageErr := PublicURL(record.Image, nil)
					if sourceErr == nil && imageErr == nil {
						seen[record.Image] = true
						pages = append(pages, Page{URL: record.Source, ImageURL: record.Image, Title: record.Title, Text: record.Description})
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(doc)
	if len(pages) == 0 {
		return nil, errors.New("image search returned no usable results or a challenge page")
	}
	return pages, nil
}
