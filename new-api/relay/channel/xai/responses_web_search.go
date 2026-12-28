package xai

import (
	"encoding/json"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/serverweb"
)

// xAI owns search execution on its Responses endpoint. Keep native function
// tools, history, citations and usage intact; never route through the GLM codec.
func adaptResponsesWebSearch(req dto.OpenAIResponsesRequest) (dto.OpenAIResponsesRequest, error) {
	if len(req.Tools) == 0 {
		return req, nil
	}
	var tools []json.RawMessage
	if err := common.Unmarshal(req.Tools, &tools); err != nil {
		return req, err
	}
	changed := false
	for index, rawTool := range tools {
		var tool map[string]any
		if err := common.Unmarshal(rawTool, &tool); err != nil {
			return req, err
		}
		kind, _ := tool["type"].(string)
		if !serverweb.Native(kind) {
			continue
		}
		changed = true
		tool["type"] = "web_search"
		if filter, ok := tool["filters"].(map[string]any); ok {
			if filter["allowed_domains"] != nil && filter["excluded_domains"] != nil {
				return req, fmt.Errorf("xAI search allowed_domains and excluded_domains are mutually exclusive")
			}
			for _, key := range []string{"allowed_domains", "excluded_domains"} {
				if value, exists := filter[key]; exists {
					domains, ok := value.([]any)
					if !ok || len(domains) > 5 {
						return req, fmt.Errorf("xAI %s requires at most five domains", key)
					}
					for _, value := range domains {
						domain, ok := value.(string)
						if !ok || !serverweb.ValidDomain(domain) {
							return req, fmt.Errorf("invalid xAI search domain")
						}
					}
				}
			}
		}
		encoded, err := common.Marshal(tool)
		if err != nil {
			return req, err
		}
		tools[index] = encoded
	}
	if !changed {
		return req, nil
	}
	var err error
	req.Tools, err = common.Marshal(tools)
	if err != nil {
		return req, err
	}
	var choice map[string]any
	if common.Unmarshal(req.ToolChoice, &choice) == nil {
		kind, _ := choice["type"].(string)
		if serverweb.Native(kind) {
			choice["type"] = "web_search"
			req.ToolChoice, err = common.Marshal(choice)
		}
	}
	return req, err
}

// NormalizeResponsesWebSearchJSON also covers OpenAI-compatible CPA channels.
// Only search declarations/choice change; provider extensions remain byte values.
func NormalizeResponsesWebSearchJSON(raw []byte) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	req, err := adaptResponsesWebSearch(dto.OpenAIResponsesRequest{Tools: fields["tools"], ToolChoice: fields["tool_choice"]})
	if err != nil {
		return nil, err
	}
	if req.Tools != nil {
		fields["tools"] = req.Tools
	}
	if req.ToolChoice != nil {
		fields["tool_choice"] = req.ToolChoice
	}
	return common.Marshal(fields)
}
