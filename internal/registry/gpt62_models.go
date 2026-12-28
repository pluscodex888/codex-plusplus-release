package registry

// Exact IDs verified against the official GPT-6.2 launch and account catalog.
// Registry entries do not override per-card exclusions or routing admission.
func codexBuiltinGPT62ModelInfos() []*ModelInfo {
	models := make([]*ModelInfo, 0, 2)
	for _, spec := range []struct{ id, label string }{
		{"gpt-6.2-astra", "GPT-6.2 Astra"},
		{"gpt-6.2-sol", "GPT-6.2 Sol"},
	} {
		models = append(models, &ModelInfo{
			ID: spec.id, Object: "model", Created: 1794873600,
			OwnedBy: "openai", Type: "openai", DisplayName: spec.label,
			Version: spec.id, Description: spec.label + " for coding and professional work.",
			ContextLength: 1050000, MaxCompletionTokens: 128000,
			SupportedParameters: []string{"tools"}, SupportedOutputModalities: []string{"TEXT"},
			Thinking: &ThinkingSupport{Levels: []string{"low", "medium", "high", "xhigh", "max"}},
		})
	}
	return models
}
