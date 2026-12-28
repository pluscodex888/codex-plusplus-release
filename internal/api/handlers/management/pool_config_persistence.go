package management

import (
	"bytes"
	"fmt"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"gopkg.in/yaml.v3"
)

// renderPoolConfigUpdate changes only pool-routing and provider-id nodes in the
// latest disk document. Unknown fields, provider settings, scalar styles, anchors,
// and comments outside the replaced routing section stay in the original tree.
func renderPoolConfigUpdate(before []byte, candidate *config.Config) ([]byte, error) {
	if candidate == nil || candidate.PoolRouting == nil {
		return nil, fmt.Errorf("pool configuration unavailable")
	}
	if err := config.ValidatePoolRouting(candidate.PoolRouting); err != nil {
		return nil, err
	}
	var document yaml.Node
	if err := yaml.Unmarshal(before, &document); err != nil || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("cannot parse pool configuration document")
	}
	var disk config.Config
	if err := document.Decode(&disk); err != nil {
		return nil, fmt.Errorf("cannot decode pool configuration document")
	}
	// Match IDs using channel identity, not normalized/runtime array indices.
	// The subsequent node indices are those of this exact parsed disk document.
	disk.PoolRouting = candidate.PoolRouting
	if err := config.PreservePoolProviderIDs(candidate, &disk); err != nil {
		return nil, err
	}
	if !poolProviderIDsEqual(&disk, candidate) || !poolProviderConfigsEqual(&disk, candidate) {
		return nil, errPoolDiskConflict
	}
	root := document.Content[0]
	groups := []struct {
		key string
		ids []string
	}{
		{key: "openai-compatibility"}, {key: "codex-api-key"}, {key: "gemini-api-key"},
		{key: "claude-api-key"}, {key: "vertex-api-key"},
	}
	for _, p := range disk.OpenAICompatibility {
		groups[0].ids = append(groups[0].ids, p.ProviderID)
	}
	for _, p := range disk.CodexKey {
		groups[1].ids = append(groups[1].ids, p.ProviderID)
	}
	for _, p := range disk.GeminiKey {
		groups[2].ids = append(groups[2].ids, p.ProviderID)
	}
	for _, p := range disk.ClaudeKey {
		groups[3].ids = append(groups[3].ids, p.ProviderID)
	}
	for _, p := range disk.VertexCompatAPIKey {
		groups[4].ids = append(groups[4].ids, p.ProviderID)
	}
	for _, group := range groups {
		if len(group.ids) == 0 {
			continue
		}
		sequence := poolYAMLValue(root, group.key)
		if sequence == nil || sequence.Kind != yaml.SequenceNode || len(sequence.Content) != len(group.ids) {
			return nil, fmt.Errorf("provider YAML shape changed; reload before saving")
		}
		for i, id := range group.ids {
			if sequence.Content[i].Kind != yaml.MappingNode {
				return nil, fmt.Errorf("aliased provider entries require explicit configuration before pool initialization")
			}
			if id == "" {
				return nil, fmt.Errorf("provider identity was not initialized")
			}
			poolSetYAMLValue(sequence.Content[i], "provider-id", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: id})
		}
	}
	var routing yaml.Node
	if err := routing.Encode(candidate.PoolRouting); err != nil {
		return nil, fmt.Errorf("cannot encode pool configuration")
	}
	poolSetYAMLValue(root, "pool-routing", &routing)
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(&document); err != nil {
		_ = encoder.Close()
		return nil, fmt.Errorf("cannot render pool configuration")
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("cannot finish pool configuration")
	}
	return out.Bytes(), nil
}

func poolSetYAMLValue(mapping *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value != key {
			continue
		}
		old := mapping.Content[i+1]
		value.HeadComment, value.LineComment, value.FootComment = old.HeadComment, old.LineComment, old.FootComment
		if old.Kind == yaml.ScalarNode && value.Kind == yaml.ScalarNode {
			value.Style = old.Style
		}
		mapping.Content[i+1] = value
		return
	}
	mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}

func publishPoolFields(dst, src *config.Config) {
	dst.PoolRouting = src.PoolRouting
	for i := range dst.OpenAICompatibility {
		dst.OpenAICompatibility[i].ProviderID = src.OpenAICompatibility[i].ProviderID
	}
	for i := range dst.CodexKey {
		dst.CodexKey[i].ProviderID = src.CodexKey[i].ProviderID
	}
	for i := range dst.GeminiKey {
		dst.GeminiKey[i].ProviderID = src.GeminiKey[i].ProviderID
	}
	for i := range dst.ClaudeKey {
		dst.ClaudeKey[i].ProviderID = src.ClaudeKey[i].ProviderID
	}
	for i := range dst.VertexCompatAPIKey {
		dst.VertexCompatAPIKey[i].ProviderID = src.VertexCompatAPIKey[i].ProviderID
	}
}
