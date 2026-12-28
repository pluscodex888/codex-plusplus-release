package contextcompact

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// ResolveModel follows only the selected channel's server-owned mapping. It
// does not infer a provider from caller annotations or change authorization.
func ResolveModel(name, mapping string) (string, error) {
	name = strings.TrimSuffix(name, "-openai-compact")
	if strings.TrimSpace(mapping) == "" {
		return name, nil
	}
	var models map[string]string
	if err := common.DecodeJsonStrict([]byte(mapping), &models); err != nil {
		return "", err
	}
	seen := map[string]bool{name: true}
	for {
		next := models[name]
		if next == "" || next == name {
			return name, nil
		}
		if seen[next] {
			return "", errors.New("model_mapping_contains_cycle")
		}
		seen[next], name = true, next
	}
}
