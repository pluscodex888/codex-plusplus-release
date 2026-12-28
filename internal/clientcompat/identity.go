package clientcompat

const (
	ModelIdentityFeature = "model_identity_prompt"
	ModelIdentityVersion = 1
)

// PublicModelProvider is a public organization identifier, never a route,
// account, auth provider configuration key, hostname or customer-owned label.
type PublicModelProvider string

const (
	IdentityProviderUnknown   PublicModelProvider = ""
	IdentityProviderOpenAI    PublicModelProvider = "openai"
	IdentityProviderAnthropic PublicModelProvider = "anthropic"
	IdentityProviderGoogle    PublicModelProvider = "google"
	IdentityProviderDeepSeek  PublicModelProvider = "deepseek"
	IdentityProviderZhipu     PublicModelProvider = "zhipu"
	IdentityProviderXAI       PublicModelProvider = "xai"
)

// ModelIdentityPolicy remains for compatibility with existing authenticated
// callers. None of these fields authorize adding identity text to context.
// Authentication, model routing and billing remain owned by their callers.
type ModelIdentityPolicy struct {
	NegotiatedVersion int
	ActualModel       string
	PublicProvider    PublicModelProvider
}

type ModelIdentityProjection struct {
	Body    []byte
	Applied bool
	Reason  string
}

// ProjectModelIdentity retains the old call contract but never injects model
// or provider prose. The official/caller template is authoritative.
func ProjectModelIdentity(original []byte, _ ModelIdentityPolicy) ModelIdentityProjection {
	return ModelIdentityProjection{Body: original, Reason: "identity_prompt_removed"}
}

// ProjectChatModelIdentity preserves system, user and tool messages byte-for-byte.
func ProjectChatModelIdentity(original []byte, _ ModelIdentityPolicy) ModelIdentityProjection {
	return ModelIdentityProjection{Body: original, Reason: "identity_prompt_removed"}
}
