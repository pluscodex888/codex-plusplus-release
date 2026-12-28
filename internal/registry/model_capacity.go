package registry

// ClientModelCapacity is a detached observation of one client's exact model
// registration. Provider is the registry provider, not a pool route provider ID.
// Non-positive limits are unknown; the fields do not establish tokenizer units,
// output-limit enforcement, model availability, or permission to dispatch.
type ClientModelCapacity struct {
	ClientID            string
	Provider            string
	ModelID             string
	ContextLength       int
	InputTokenLimit     int
	OutputTokenLimit    int
	MaxCompletionTokens int
}

// GetClientModelCapacity reads only this client's current, exact registration.
// It never resolves aliases, normalizes IDs, or falls back to provider-wide,
// global, or static model metadata. The boolean means a matching registration
// exists, not that its optional limits are known or suitable for a request.
// Missing/partial observations must retain configured routing and the caller's
// existing legacy budget; they must not introduce a capability admission gate.
func (r *ModelRegistry) GetClientModelCapacity(clientID, modelID string) (ClientModelCapacity, bool) {
	if r == nil || r.mutex == nil || clientID == "" || modelID == "" {
		return ClientModelCapacity{}, false
	}
	r.mutex.RLock()
	defer r.mutex.RUnlock()

	registered := false
	for _, id := range r.clientModels[clientID] {
		if id == modelID {
			registered = true
			break
		}
	}
	if !registered {
		return ClientModelCapacity{}, false
	}
	info := r.clientModelInfos[clientID][modelID]
	if info == nil || info.ID != modelID {
		return ClientModelCapacity{}, false
	}
	return ClientModelCapacity{
		ClientID: clientID, Provider: r.clientProviders[clientID], ModelID: modelID,
		ContextLength: info.ContextLength, InputTokenLimit: info.InputTokenLimit,
		OutputTokenLimit: info.OutputTokenLimit, MaxCompletionTokens: info.MaxCompletionTokens,
	}, true
}
