package responsescompat

// Legacy negotiation identifiers remain wire-compatible. They no longer
// authorize adding text to instructions, messages, or systemInstruction.
const ModelIdentityMarker = "[aiot:model_identity_prompt:v1]"
const ModelIdentityMaxBytes = 16 << 20

// ProjectModelIdentityWire preserves the caller's complete document exactly,
// including custom identities, official templates, tool results and attachments.
func ProjectModelIdentityWire(body []byte, _, _ string) ([]byte, string) {
	return body, "identity_prompt_removed"
}
