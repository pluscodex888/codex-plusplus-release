package ratio_setting

import "strings"

const CompactModelSuffix = "-openai-compact"
const CompactWildcardModelKey = "*" + CompactModelSuffix

// IsCompactDerivedModel reports whether a model ID is an internal derivative
// used to select and price /v1/responses/compact traffic. These IDs belong in
// channel abilities, but must not be exposed as user-selectable models.
func IsCompactDerivedModel(modelName string) bool {
	return strings.HasSuffix(strings.TrimSpace(modelName), CompactModelSuffix)
}

func WithCompactModelSuffix(modelName string) string {
	if strings.HasSuffix(modelName, CompactModelSuffix) {
		return modelName
	}
	return modelName + CompactModelSuffix
}
