package management

import (
	"encoding/json"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
)

// Older editors omit the new field in PUT. Preserve only an unambiguous exact
// existing identity; an explicit empty value still clears the declaration.
func preserveClaudeProviderTypes(previous, next []config.ClaudeKey, raw []byte) {
	var fields []map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		var wrapper struct {
			Items []map[string]json.RawMessage `json:"items"`
		}
		if json.Unmarshal(raw, &wrapper) != nil {
			return
		}
		fields = wrapper.Items
	}
	if len(fields) != len(next) {
		return
	}
	for i := range next {
		if _, present := fields[i]["provider-type"]; present {
			continue
		}
		found, value := 0, ""
		for _, old := range previous {
			match := next[i].ProviderID != "" && next[i].ProviderID == old.ProviderID
			if next[i].ProviderID == "" {
				match = strings.TrimSpace(next[i].APIKey) == strings.TrimSpace(old.APIKey) &&
					strings.TrimSpace(next[i].BaseURL) == strings.TrimSpace(old.BaseURL)
			}
			if match {
				found++
				value = old.ProviderType
			}
		}
		if found == 1 {
			next[i].ProviderType = value
		}
	}
}
