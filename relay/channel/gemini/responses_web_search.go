package gemini

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/serverweb"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"strings"
	"unicode/utf8"
)

// Extract before the generic Chat conversion, which only accepts client tools.
func extractResponsesWebSearch(req dto.OpenAIResponsesRequest) (dto.OpenAIResponsesRequest, bool, error) {
	if len(req.Tools) == 0 {
		return req, false, nil
	}
	var tools []map[string]any
	if err := common.Unmarshal(req.Tools, &tools); err != nil {
		return req, false, err
	}
	remaining := []map[string]any{}
	search := false
	for _, tool := range tools {
		kind, _ := tool["type"].(string)
		if !serverweb.Native(kind) {
			remaining = append(remaining, tool)
			continue
		}
		search = true
		for key, value := range tool {
			switch key {
			case "type":
			case "external_web_access":
				if value != true {
					return req, false, fmt.Errorf("Gemini native search requires online access")
				}
			default:
				return req, false, fmt.Errorf("Gemini search option %s requires the server web executor", key)
			}
		}
	}
	if !search {
		return req, false, nil
	}
	var choice any
	_ = common.Unmarshal(req.ToolChoice, &choice)
	if choice == "none" {
		search = false
	}
	if named, ok := choice.(map[string]any); ok {
		if named["type"] == "function" {
			search = false
		} else {
			return req, false, fmt.Errorf("forced Gemini search requires the server web executor")
		}
	}
	if choice == "required" {
		return req, false, fmt.Errorf("required mixed Gemini tools require the server web executor")
	}
	var err error
	req.Tools, err = common.Marshal(remaining)
	return req, search, err
}

type groundingMetadata struct {
	Queries []string `json:"webSearchQueries"`
	Chunks  []struct {
		Web *struct {
			URI   string `json:"uri"`
			Title string `json:"title"`
		} `json:"web"`
	} `json:"groundingChunks"`
	Supports []struct {
		Segment struct {
			Start int    `json:"startIndex"`
			End   int    `json:"endIndex"`
			Text  string `json:"text"`
		} `json:"segment"`
		Indices []int `json:"groundingChunkIndices"`
	} `json:"groundingSupports"`
	Entry map[string]any `json:"searchEntryPoint"`
}

// Keep the last complete metadata snapshot per candidate, not every repeated
// SSE snapshot. Queries are deduplicated for Gemini 3's per-query pricing.
type groundingState map[int64]groundingMetadata

func (g groundingState) observe(raw []byte) {
	var data struct {
		Candidates []struct {
			Index     int64              `json:"index"`
			Grounding *groundingMetadata `json:"groundingMetadata"`
		} `json:"candidates"`
	}
	if common.Unmarshal(raw, &data) != nil {
		return
	}
	for _, c := range data.Candidates {
		if c.Grounding != nil {
			old := g[c.Index]
			n := *c.Grounding
			if len(n.Queries) == 0 {
				n.Queries = old.Queries
			}
			if len(n.Chunks) == 0 {
				n.Chunks = old.Chunks
			}
			if len(n.Supports) == 0 {
				n.Supports = old.Supports
			}
			if n.Entry == nil {
				n.Entry = old.Entry
			}
			g[c.Index] = n
		}
	}
}

func (g groundingState) apply(resp *dto.OpenAIResponsesResponse, info *relaycommon.RelayInfo) []dto.ResponsesOutput {
	if resp == nil {
		return nil
	}
	allQueries := []string{}
	querySeen := map[string]bool{}
	sources := []any{}
	annotations := []any{}
	entry := map[string]any{}
	// Responses conversion currently exposes candidate 0 only. Do not attach
	// another candidate's grounding to its text.
	m, ok := g[0]
	if !ok {
		return nil
	}
	for _, q := range m.Queries {
		q = strings.TrimSpace(q)
		if q != "" && !querySeen[q] {
			querySeen[q] = true
			allQueries = append(allQueries, q)
		}
	}
	if len(allQueries) == 0 {
		return nil
	} // a declaration is not an execution
	for _, c := range m.Chunks {
		if c.Web != nil {
			sources = append(sources, map[string]any{"type": "url", "url": c.Web.URI, "title": c.Web.Title})
		}
	}
	for _, support := range m.Supports {
		for _, index := range support.Indices {
			if index < 0 || index >= len(m.Chunks) || m.Chunks[index].Web == nil {
				continue
			}
			w := m.Chunks[index].Web
			annotations = append(annotations, map[string]any{"type": "url_citation", "url": w.URI, "title": w.Title, "start_index": support.Segment.Start, "end_index": support.Segment.End})
		}
	}
	for k, v := range m.Entry {
		entry[k] = v
	}
	action, _ := common.Marshal(map[string]any{"type": "search", "queries": allQueries, "sources": sources})
	rendered, _ := common.Marshal(entry)
	item := dto.ResponsesOutput{Type: "web_search_call", ID: "ws_" + resp.ID, Status: "completed", Action: action, SearchEntryPoint: rendered}
	for oi := range resp.Output {
		for ci := range resp.Output[oi].Content {
			part := &resp.Output[oi].Content[ci]
			if part.Type == "output_text" {
				for _, raw := range annotations {
					a := raw.(map[string]any)
					start, end := a["start_index"].(int), a["end_index"].(int)
					if start < 0 || end < start || end > len(part.Text) || !utf8.ValidString(part.Text[:start]) || !utf8.ValidString(part.Text[:end]) {
						continue
					}
					citation := map[string]any{}
					for k, v := range a {
						citation[k] = v
					}
					citation["start_index"] = utf8.RuneCountInString(part.Text[:start])
					citation["end_index"] = utf8.RuneCountInString(part.Text[:end])
					part.Annotations = append(part.Annotations, citation)
				}
			}
		}
	}
	resp.Output = append(resp.Output, item)
	count := 1
	if info != nil && strings.HasPrefix(strings.ToLower(info.UpstreamModelName), "gemini-3") {
		count = len(allQueries)
	}
	relaycommon.RecordNativeWebSearch(info, count)
	return []dto.ResponsesOutput{item}
}
