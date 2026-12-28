package registry

// Task metadata for exact models already defined by the local provider catalog.
// This supplements older catalog versions; it never adds models, asserts a
// credential's availability, or guesses the task of an unknown ID/alias.
var antigravityOutputModalities = map[string]string{
	"gemini-3.8-flash-tiered":    "TEXT",
	"claude-opus-4-6-thinking":   "TEXT",
	"claude-sonnet-4-6":          "TEXT",
	"gemini-3-flash":             "TEXT",
	"gemini-3-flash-agent":       "TEXT",
	"gemini-pro-agent":           "TEXT",
	"gemini-3.1-pro-low":         "TEXT",
	"gpt-oss-120b-medium":        "TEXT",
	"gemini-3.1-flash-lite":      "TEXT",
	"gemini-3.5-flash-low":       "TEXT",
	"gemini-3.5-flash-extra-low": "TEXT",
	"gemini-3.1-flash-image":     "IMAGE",
}

var xaiOutputModalities = map[string]string{
	"grok-build-0.1":                "TEXT",
	"grok-4.3":                      "TEXT",
	"grok-4.20-0309-reasoning":      "TEXT",
	"grok-4.20-0309-non-reasoning":  "TEXT",
	"grok-4.20-multi-agent-0309":    "TEXT",
	"grok-3-mini":                   "TEXT",
	"grok-3-mini-fast":              "TEXT",
	"grok-composer-2.5-fast":        "TEXT",
	xaiBuiltinGrok46ModelID:         "TEXT",
	xaiBuiltinImageModelID:          "IMAGE",
	xaiBuiltinImageQualityModelID:   "IMAGE",
	xaiBuiltinVideoModelID:          "VIDEO",
	xaiBuiltinVideo15PreviewModelID: "VIDEO",
}

func withCatalogOutputModalities(models []*ModelInfo, tasks map[string]string) []*ModelInfo {
	for i, model := range models {
		if model == nil || model.UserDefined || len(model.SupportedOutputModalities) != 0 {
			continue
		}
		if modality := tasks[model.ID]; modality != "" {
			models[i] = cloneModelInfo(model)
			models[i].SupportedOutputModalities = []string{modality}
		}
	}
	return models
}
