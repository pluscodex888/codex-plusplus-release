package management

import (
	"bytes"
	"fmt"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"gopkg.in/yaml.v3"
)

// preservePoolConfigYAML restores fields omitted by legacy YAML editors without
// replacing unrelated fields or comments. The candidate is decoded from these
// exact bytes, so its sequence positions are never matched against old config.
// The caller holds the management write mutex until the candidate is committed.
func preservePoolConfigYAML(previous, candidate *config.Config, raw []byte) ([]byte, error) {
	if candidate == nil {
		return nil, fmt.Errorf("pool configuration unavailable")
	}
	if (previous == nil || previous.PoolRouting == nil) && candidate.PoolRouting == nil {
		return raw, nil
	}
	if previous == nil {
		return nil, fmt.Errorf("initialize pool-routing through its revision-checked endpoint")
	}
	var document yaml.Node
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("invalid pool configuration YAML")
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("pool configuration requires a YAML mapping")
	}
	root := document.Content[0]
	poolNode := poolYAMLValue(root, "pool-routing")
	if poolNode != nil && candidate.PoolRouting == nil && previous.PoolRouting != nil {
		return nil, fmt.Errorf("edit pool-routing through its revision-checked endpoint")
	}
	if err := preserveLegacyPoolConfiguration(previous, candidate); err != nil {
		return nil, err
	}
	changed := false
	if poolNode == nil {
		var restored yaml.Node
		if err := restored.Encode(candidate.PoolRouting); err != nil {
			return nil, fmt.Errorf("cannot preserve pool-routing YAML")
		}
		root.Content = append(root.Content, poolYAMLKey("pool-routing"), &restored)
		changed = true
	}
	type section struct {
		key string
		ids []string
	}
	sections := []section{{key: "gemini-api-key"}, {key: "codex-api-key"}, {key: "claude-api-key"}, {key: "vertex-api-key"}, {key: "openai-compatibility"}}
	for _, provider := range candidate.GeminiKey {
		sections[0].ids = append(sections[0].ids, provider.ProviderID)
	}
	for _, provider := range candidate.CodexKey {
		sections[1].ids = append(sections[1].ids, provider.ProviderID)
	}
	for _, provider := range candidate.ClaudeKey {
		sections[2].ids = append(sections[2].ids, provider.ProviderID)
	}
	for _, provider := range candidate.VertexCompatAPIKey {
		sections[3].ids = append(sections[3].ids, provider.ProviderID)
	}
	for _, provider := range candidate.OpenAICompatibility {
		sections[4].ids = append(sections[4].ids, provider.ProviderID)
	}
	for _, section := range sections {
		if len(section.ids) == 0 {
			continue
		}
		node := poolYAMLValue(root, section.key)
		if node == nil || node.Kind != yaml.SequenceNode || len(node.Content) != len(section.ids) {
			return nil, fmt.Errorf("pool channel YAML requires an explicit sequence for %s", section.key)
		}
		for i, provider := range node.Content {
			if provider.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("pool channel YAML requires explicit mappings for %s", section.key)
			}
			id := poolYAMLValue(provider, "provider-id")
			if id == nil {
				provider.Content = append(provider.Content, poolYAMLKey("provider-id"), poolYAMLKey(section.ids[i]))
				changed = true
			} else if id.Kind != yaml.ScalarNode || id.Tag != "!!str" || id.Value != section.ids[i] {
				id.Kind, id.Tag, id.Value = yaml.ScalarNode, "!!str", section.ids[i]
				id.Content, id.Alias = nil, nil
				changed = true
			}
			if section.key == "openai-compatibility" {
				fallback := candidate.OpenAICompatibility[i].GatewayFallbackProvider
				if fallback != "" {
					field := poolYAMLValue(provider, "gateway-fallback-provider")
					if field == nil {
						provider.Content = append(provider.Content, poolYAMLKey("gateway-fallback-provider"), poolYAMLKey(fallback))
						changed = true
					} else if field.Kind != yaml.ScalarNode || field.Tag != "!!str" || field.Value != fallback {
						field.Kind, field.Tag, field.Value = yaml.ScalarNode, "!!str", fallback
						field.Content, field.Alias = nil, nil
						changed = true
					}
				}
			}
		}
	}
	if !changed {
		return raw, nil
	}
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(&document); err != nil {
		return nil, fmt.Errorf("cannot preserve pool configuration YAML")
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("cannot preserve pool configuration YAML")
	}
	return output.Bytes(), nil
}

func poolYAMLValue(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func poolYAMLKey(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}
