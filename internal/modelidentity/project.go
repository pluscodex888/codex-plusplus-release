package modelidentity

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/clientcompat"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	log "github.com/sirupsen/logrus"
)

// Project is invoked with the physical attempt's resolved wire model, never the
// user's routing selection. It derives a copy and has no model dispatch effects.
func Project(original []byte, negotiation *Negotiation, actualModel string) ([]byte, error) {
	return ProjectForFormat(original, negotiation, actualModel, "openai-response")
}

// ProjectForFormat receives the final physical model after alias resolution and
// evaluation. The format describes this hop's body, not the original ingress.
func ProjectForFormat(original []byte, negotiation *Negotiation, actualModel, sourceFormat string) ([]byte, error) {
	if negotiation == nil {
		return original, nil
	}
	model := thinking.ParseSuffix(actualModel).ModelName
	if !publicModel(model) {
		log.WithField("reason", "unsupported_public_model").Debug("model_identity_hint_skipped")
		return original, nil
	}
	policy := clientcompat.ModelIdentityPolicy{
		NegotiatedVersion: negotiation.version,
		ActualModel:       model,
		PublicProvider:    publicProvider(model),
	}
	var view clientcompat.ModelIdentityProjection
	switch sourceFormat {
	case "openai-response":
		view = clientcompat.ProjectModelIdentity(original, policy)
	case "openai":
		view = clientcompat.ProjectChatModelIdentity(original, policy)
	default:
		return original, nil
	}
	if !view.Applied {
		// An optional presentation hint must not interrupt a valid user task.
		// Retain user text and private aliases; never guess-remove a marker.
		log.WithField("reason", view.Reason).Debug("model_identity_hint_skipped")
		return original, nil
	}
	return view.Body, nil
}

func publicModel(model string) bool {
	if registry.LookupStaticModelInfo(model) != nil {
		return true
	}
	for _, info := range registry.GetCodexProModels() {
		if info != nil && info.ID == model {
			return true
		}
	}
	for _, info := range registry.GetXAIModels() {
		if info != nil && info.ID == model {
			return true
		}
	}
	switch strings.ToLower(model) {
	case "glm-5", "glm-5.1", "glm-5.2", "glm-5.3", "glm-5.3-flash",
		"deepseek-v4", "deepseek-v4-flash", "deepseek-v4-pro", "deepseek-v4.1-flash", "deepseek-v4.1-pro",
		"deepseek-chat", "deepseek-reasoner", "deepseek-v3", "deepseek-v3.1", "deepseek-v3.2", "deepseek-r1":
		return true
	default:
		return false
	}
}

// This describes model families, not the operator's relay provider/card label.
// Unknown identifiers never acquire a guessed provider.
func publicProvider(model string) clientcompat.PublicModelProvider {
	switch lower := strings.ToLower(model); {
	case strings.HasPrefix(lower, "gpt-"), strings.HasPrefix(lower, "chatgpt-"):
		return clientcompat.IdentityProviderOpenAI
	case strings.HasPrefix(lower, "claude-"):
		return clientcompat.IdentityProviderAnthropic
	case strings.HasPrefix(lower, "gemini-"):
		return clientcompat.IdentityProviderGoogle
	case strings.HasPrefix(lower, "deepseek-"):
		return clientcompat.IdentityProviderDeepSeek
	case strings.HasPrefix(lower, "glm-"):
		return clientcompat.IdentityProviderZhipu
	case strings.HasPrefix(lower, "grok-"):
		return clientcompat.IdentityProviderXAI
	default:
		return clientcompat.IdentityProviderUnknown
	}
}
