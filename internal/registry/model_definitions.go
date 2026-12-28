// Package registry provides model definitions and lookup helpers for various AI providers.
// Static model metadata is loaded from the embedded models.json file and can be refreshed from network.
package registry

import (
	"strings"
)

const (
	codexBuiltinImage15ModelID      = "gpt-image-1.5"
	codexBuiltinImageModelID        = "gpt-image-2"
	codexBuiltinGPT56SolModelID     = "gpt-5.6-sol"
	codexBuiltinGPT56TerraModelID   = "gpt-5.6-terra"
	codexBuiltinGPT56LunaModelID    = "gpt-5.6-luna"
	codexBuiltinGPT6SolModelID      = "gpt-6-sol"
	codexBuiltinGPT6LunaModelID     = "gpt-6-luna"
	codexBuiltinGPT61SolModelID     = "gpt-6.1-sol"
	codexBuiltinGPT6AstraModelID    = "gpt-6-astra"
	xaiBuiltinGrok46ModelID         = "grok-4.6"
	xaiBuiltinImageModelID          = "grok-imagine-image"
	xaiBuiltinImageQualityModelID   = "grok-imagine-image-quality"
	xaiBuiltinVideoModelID          = "grok-imagine-video"
	xaiBuiltinVideo15PreviewModelID = "grok-imagine-video-1.5-preview"
)

// staticModelsJSON mirrors the top-level structure of models.json.
type staticModelsJSON struct {
	Claude      []*ModelInfo `json:"claude"`
	Gemini      []*ModelInfo `json:"gemini"`
	Vertex      []*ModelInfo `json:"vertex"`
	AIStudio    []*ModelInfo `json:"aistudio"`
	CodexFree   []*ModelInfo `json:"codex-free"`
	CodexTeam   []*ModelInfo `json:"codex-team"`
	CodexPlus   []*ModelInfo `json:"codex-plus"`
	CodexPro    []*ModelInfo `json:"codex-pro"`
	Kimi        []*ModelInfo `json:"kimi"`
	Antigravity []*ModelInfo `json:"antigravity"`
	XAI         []*ModelInfo `json:"xai"`
}

// GetClaudeModels returns the standard Claude model definitions.
func GetClaudeModels() []*ModelInfo {
	return cloneModelInfos(getModels().Claude)
}

// GetGeminiModels returns the standard Gemini model definitions.
func GetGeminiModels() []*ModelInfo {
	return cloneModelInfos(getModels().Gemini)
}

// GetGeminiVertexModels returns Gemini model definitions for Vertex AI.
func GetGeminiVertexModels() []*ModelInfo {
	return cloneModelInfos(getModels().Vertex)
}

// GetAIStudioModels returns model definitions for AI Studio.
func GetAIStudioModels() []*ModelInfo {
	return cloneModelInfos(getModels().AIStudio)
}

// GetCodexFreeModels returns model definitions for the Codex free plan tier.
func GetCodexFreeModels() []*ModelInfo {
	return WithCodexBuiltins(cloneModelInfos(getModels().CodexFree))
}

// GetCodexTeamModels returns model definitions for the Codex team plan tier.
func GetCodexTeamModels() []*ModelInfo {
	return WithCodexBuiltins(cloneModelInfos(getModels().CodexTeam))
}

// GetCodexPlusModels returns model definitions for the Codex plus plan tier.
func GetCodexPlusModels() []*ModelInfo {
	return WithCodexBuiltins(cloneModelInfos(getModels().CodexPlus))
}

// GetCodexProModels returns model definitions for the Codex pro plan tier.
func GetCodexProModels() []*ModelInfo {
	return WithCodexBuiltins(cloneModelInfos(getModels().CodexPro))
}

// GetKimiModels returns the standard Kimi (Moonshot AI) model definitions.
func GetKimiModels() []*ModelInfo {
	return cloneModelInfos(getModels().Kimi)
}

// GetAntigravityModels returns the standard Antigravity model definitions.
func GetAntigravityModels() []*ModelInfo {
	return WithAntigravityBuiltins(cloneModelInfos(getModels().Antigravity))
}

// WithAntigravityBuiltins retains explicitly supported models when the shared
// remote catalog lags behind the provider. Registration is still subject to the
// configured per-provider/per-card exclusions; this is not a capability probe.
func WithAntigravityBuiltins(models []*ModelInfo) []*ModelInfo {
	models = upsertModelInfos(models, &ModelInfo{
		ID: "gemini-3.8-flash-tiered", Object: "model", OwnedBy: "antigravity",
		Type: "antigravity", Name: "gemini-3.8-flash-tiered",
		DisplayName: "Gemini 3.8 Flash", Description: "Gemini 3.8 Flash",
		Thinking: &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
	})
	return withCatalogOutputModalities(models, antigravityOutputModalities)
}

// AntigravityWebSearchModelFor returns the Antigravity model that should run a
// native web search request for modelID.
func AntigravityWebSearchModelFor(modelID string) string {
	modelID = normalizeAntigravityCapabilityModelID(modelID)
	if modelID == "" {
		return ""
	}
	for _, model := range GetGlobalRegistry().GetAvailableModelsByProvider("antigravity") {
		if model == nil {
			continue
		}
		currentModelID := normalizeAntigravityCapabilityModelID(model.ID)
		if currentModelID == "" {
			continue
		}
		if currentModelID == modelID {
			if model.SupportsWebSearch {
				return currentModelID
			}
			return ""
		}
	}
	return ""
}

// GetXAIModels returns the standard xAI Grok model definitions.
func GetXAIModels() []*ModelInfo {
	return WithXAIBuiltins(cloneModelInfos(getModels().XAI))
}

// WithCodexBuiltins injects hard-coded Codex-only model definitions that should
// not depend on remote models.json updates. Built-ins replace any matching IDs
// already present in the provided slice.
func WithCodexBuiltins(models []*ModelInfo) []*ModelInfo {
	extras := []*ModelInfo{
		codexBuiltinImage15ModelInfo(),
		codexBuiltinImageModelInfo(),
	}
	extras = append(extras, codexBuiltinGPT56ModelInfos()...)
	extras = append(extras, codexBuiltinGPT6SolModelInfo())
	extras = append(extras, codexBuiltinGPT6LunaModelInfo())
	extras = append(extras, codexBuiltinGPT61SolModelInfo())
	extras = append(extras, codexBuiltinGPT6AstraModelInfo())
	extras = append(extras, codexBuiltinGPT62ModelInfos()...)
	models = upsertModelInfos(models, extras...)
	// Older Codex catalogs expose tools but omit output modalities. These exact
	// conversation model definitions already belong to the local catalog; fill
	// their missing task metadata before registering real credentials. This does
	// not grant availability or infer capabilities for arbitrary model aliases.
	for i, model := range models {
		if model == nil || model.UserDefined || len(model.SupportedOutputModalities) != 0 {
			continue
		}
		switch model.ID {
		case "codex-auto-review", "gpt-5.3-codex-spark", "gpt-5.4", "gpt-5.4-mini", "gpt-5.5",
			codexBuiltinGPT56SolModelID, codexBuiltinGPT56TerraModelID, codexBuiltinGPT56LunaModelID,
			codexBuiltinGPT6SolModelID, codexBuiltinGPT6LunaModelID, codexBuiltinGPT61SolModelID, codexBuiltinGPT6AstraModelID:
			models[i] = cloneModelInfo(model)
			models[i].SupportedOutputModalities = []string{"TEXT"}
		case codexBuiltinImage15ModelID, codexBuiltinImageModelID:
			models[i] = cloneModelInfo(model)
			models[i].SupportedOutputModalities = []string{"IMAGE"}
		}
	}
	return models
}

// WithXAIBuiltins injects hard-coded xAI model definitions that should
// not depend on remote models.json updates.
func WithXAIBuiltins(models []*ModelInfo) []*ModelInfo {
	return withCatalogOutputModalities(upsertModelInfos(models, xaiBuiltinGrok46ModelInfo(), xaiBuiltinImageModelInfo(), xaiBuiltinImageQualityModelInfo(), xaiBuiltinVideoModelInfo(), xaiBuiltinVideo15PreviewModelInfo()), xaiOutputModalities)
}

func normalizeAntigravityCapabilityModelID(modelID string) string {
	modelID = strings.ToLower(strings.TrimSpace(modelID))
	if open := strings.LastIndex(modelID, "("); open >= 0 && strings.HasSuffix(modelID, ")") {
		modelID = strings.TrimSpace(modelID[:open])
	}
	return modelID
}

func codexBuiltinImage15ModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          codexBuiltinImage15ModelID,
		Object:      "model",
		Created:     1704067200, // 2024-01-01
		OwnedBy:     "openai",
		Type:        "openai",
		DisplayName: "GPT Image 1.5",
		Version:     codexBuiltinImage15ModelID,
	}
}

func codexBuiltinImageModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          codexBuiltinImageModelID,
		Object:      "model",
		Created:     1704067200, // 2024-01-01
		OwnedBy:     "openai",
		Type:        "openai",
		DisplayName: "GPT Image 2",
		Version:     codexBuiltinImageModelID,
	}
}

func codexBuiltinGPT56ModelInfos() []*ModelInfo {
	specs := []struct {
		id          string
		displayName string
		description string
	}{
		{
			id:          codexBuiltinGPT56SolModelID,
			displayName: "GPT 5.6 Sol",
			description: "Highest-capability GPT-5.6 Codex model for the hardest coding tasks.",
		},
		{
			id:          codexBuiltinGPT56TerraModelID,
			displayName: "GPT 5.6 Terra",
			description: "Balanced GPT-5.6 Codex model for everyday agentic coding.",
		},
		{
			id:          codexBuiltinGPT56LunaModelID,
			displayName: "GPT 5.6 Luna",
			description: "Fast GPT-5.6 Codex model for low-latency coding assistance.",
		},
	}

	models := make([]*ModelInfo, 0, len(specs))
	for _, spec := range specs {
		models = append(models, &ModelInfo{
			ID:                  spec.id,
			Object:              "model",
			Created:             1783641600, // 2026-07-10
			OwnedBy:             "openai",
			Type:                "openai",
			DisplayName:         spec.displayName,
			Version:             spec.id,
			Description:         spec.description,
			ContextLength:       272000,
			MaxCompletionTokens: 128000,
			SupportedParameters: []string{"tools"},
			Thinking: &ThinkingSupport{
				Levels: []string{"low", "medium", "high", "xhigh"},
			},
		})
	}
	return models
}

func codexBuiltinGPT6AstraModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:                  codexBuiltinGPT6AstraModelID,
		Object:              "model",
		Created:             1788393600, // 2026-09-03
		OwnedBy:             "openai",
		Type:                "openai",
		DisplayName:         "GPT-6 Astra",
		Version:             codexBuiltinGPT6AstraModelID,
		Description:         "Most capable GPT-6 model for complex reasoning, coding, and computer-use tasks.",
		ContextLength:       1050000,
		MaxCompletionTokens: 128000,
		SupportedParameters: []string{"tools"},
		Thinking: &ThinkingSupport{
			Levels: []string{"low", "medium", "high", "xhigh", "max"},
		},
	}
}

func codexBuiltinGPT6SolModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:                  codexBuiltinGPT6SolModelID,
		Object:              "model",
		Created:             1790035200, // 2026-09-22
		OwnedBy:             "openai",
		Type:                "openai",
		DisplayName:         "GPT-6 Sol",
		Version:             codexBuiltinGPT6SolModelID,
		Description:         "GPT-6 Sol for complex coding and agentic workflows.",
		ContextLength:       1050000,
		MaxCompletionTokens: 128000,
		SupportedParameters: []string{"tools"},
		Thinking: &ThinkingSupport{
			ZeroAllowed: true,
			Levels:      []string{"none", "low", "medium", "high", "xhigh", "max"},
		},
	}
}

func codexBuiltinGPT6LunaModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:                  codexBuiltinGPT6LunaModelID,
		Object:              "model",
		Created:             1791417600, // Local catalog registration: 2026-10-08.
		OwnedBy:             "openai",
		Type:                "openai",
		DisplayName:         "GPT-6 Luna",
		Version:             codexBuiltinGPT6LunaModelID,
		Description:         "Efficient GPT-6 model for focused, high-volume tasks.",
		ContextLength:       1050000,
		MaxCompletionTokens: 128000,
		SupportedParameters: []string{"tools"},
		Thinking: &ThinkingSupport{
			ZeroAllowed: true,
			Levels:      []string{"none", "low", "medium", "high", "xhigh", "max"},
		},
	}
}

func codexBuiltinGPT61SolModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:                  codexBuiltinGPT61SolModelID,
		Object:              "model",
		Created:             1790640000, // 2026-09-29
		OwnedBy:             "openai",
		Type:                "openai",
		DisplayName:         "GPT-6.1 Sol",
		Version:             codexBuiltinGPT61SolModelID,
		Description:         "Near-Astra performance for complex coding and professional work at a lower cost.",
		ContextLength:       1050000,
		MaxCompletionTokens: 128000,
		SupportedParameters: []string{"tools"},
		Thinking: &ThinkingSupport{
			Levels: []string{"low", "medium", "high", "xhigh", "max"},
		},
	}
}

func xaiBuiltinGrok46ModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:            xaiBuiltinGrok46ModelID,
		Object:        "model",
		Created:       1788307200, // 2026-09-02
		OwnedBy:       "xai",
		Type:          "xai",
		DisplayName:   "Grok 4.6",
		Name:          xaiBuiltinGrok46ModelID,
		Description:   "xAI Grok 4.6 for coding, agentic tasks, and knowledge work.",
		ContextLength: 500000,
		Thinking:      &ThinkingSupport{Levels: []string{"low", "medium", "high", "xhigh"}},
	}
}

func xaiBuiltinImageModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinImageModelID,
		Object:      "model",
		Created:     1735689600, // 2025-01-01
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Imagine Image",
		Name:        xaiBuiltinImageModelID,
		Description: "xAI Grok image generation model.",
	}
}

func xaiBuiltinImageQualityModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinImageQualityModelID,
		Object:      "model",
		Created:     1735689600, // 2025-01-01
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Imagine Image Quality",
		Name:        xaiBuiltinImageQualityModelID,
		Description: "xAI Grok higher-fidelity image generation model.",
	}
}

func xaiBuiltinVideoModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinVideoModelID,
		Object:      "model",
		Created:     1735689600, // 2025-01-01
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Imagine Video",
		Name:        xaiBuiltinVideoModelID,
		Description: "xAI Grok video generation model.",
	}
}

func xaiBuiltinVideo15PreviewModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinVideo15PreviewModelID,
		Object:      "model",
		Created:     1735689600, // 2025-01-01
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Imagine Video 1.5 Preview",
		Name:        xaiBuiltinVideo15PreviewModelID,
		Description: "xAI Grok preview video generation model.",
	}
}

func upsertModelInfos(models []*ModelInfo, extras ...*ModelInfo) []*ModelInfo {
	if len(extras) == 0 {
		return models
	}

	extraIDs := make(map[string]struct{}, len(extras))
	extraList := make([]*ModelInfo, 0, len(extras))
	for _, extra := range extras {
		if extra == nil {
			continue
		}
		id := strings.TrimSpace(extra.ID)
		if id == "" {
			continue
		}
		key := strings.ToLower(id)
		if _, exists := extraIDs[key]; exists {
			continue
		}
		extraIDs[key] = struct{}{}
		extraList = append(extraList, cloneModelInfo(extra))
	}

	if len(extraList) == 0 {
		return models
	}

	filtered := make([]*ModelInfo, 0, len(models)+len(extraList))
	for _, model := range models {
		if model == nil {
			continue
		}
		id := strings.TrimSpace(model.ID)
		if id == "" {
			continue
		}
		if _, exists := extraIDs[strings.ToLower(id)]; exists {
			continue
		}
		filtered = append(filtered, model)
	}

	filtered = append(filtered, extraList...)
	return filtered
}

// cloneModelInfos returns a shallow copy of the slice with each element deep-cloned.
func cloneModelInfos(models []*ModelInfo) []*ModelInfo {
	if len(models) == 0 {
		return nil
	}
	out := make([]*ModelInfo, len(models))
	for i, m := range models {
		out[i] = cloneModelInfo(m)
	}
	return out
}

// GetStaticModelDefinitionsByChannel returns static model definitions for a given channel/provider.
// It returns nil when the channel is unknown.
//
// Supported channels:
//   - claude
//   - gemini
//   - vertex
//   - aistudio
//   - codex
//   - kimi
//   - antigravity
//   - xai
func GetStaticModelDefinitionsByChannel(channel string) []*ModelInfo {
	key := strings.ToLower(strings.TrimSpace(channel))
	switch key {
	case "claude":
		return GetClaudeModels()
	case "gemini":
		return GetGeminiModels()
	case "vertex":
		return GetGeminiVertexModels()
	case "aistudio":
		return GetAIStudioModels()
	case "codex":
		return GetCodexProModels()
	case "kimi":
		return GetKimiModels()
	case "antigravity":
		return GetAntigravityModels()
	case "xai", "x-ai", "grok":
		return GetXAIModels()
	default:
		return nil
	}
}

// LookupStaticModelInfo searches all static model definitions for a model by ID.
// Returns nil if no matching model is found.
func LookupStaticModelInfo(modelID string) *ModelInfo {
	if modelID == "" {
		return nil
	}

	data := getModels()
	allModels := [][]*ModelInfo{
		data.Claude,
		data.Gemini,
		data.Vertex,
		data.AIStudio,
		data.CodexPro,
		data.Kimi,
		data.Antigravity,
		data.XAI,
	}
	for _, models := range allModels {
		for _, m := range models {
			if m != nil && m.ID == modelID {
				return cloneModelInfo(m)
			}
		}
	}

	return nil
}
