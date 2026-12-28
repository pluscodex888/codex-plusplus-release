package contextcompact

// NewClientCycleWithReplay proves only the user/developer messages actually
// present, in order, in the frozen pre-conversion client window. Proof hashes
// use the original JSON, so a JPEG conversion does not invalidate the Codex
// replay of that original message. Image bytes still occur only in the package
// archive, not in the proof. The caller never supplies deletion counts.
func NewClientCycleWithReplay(scope ClientHistoryScope, boundary ClientHistoryBoundary, readable, replay []Object, nativeEnabled bool) (ClientCycle, error) {
	if len(replay) > len(readable) {
		return ClientCycle{}, ErrClientCycleConflict
	}
	proof := make([]string, 0, len(replay))
	position := 0
	for _, item := range replay {
		if !replayPrefixItem(item) {
			return ClientCycle{}, ErrClientCycleConflict
		}
		want, err := replayItemDigest(item)
		if err != nil {
			return ClientCycle{}, err
		}
		found := false
		for position < len(readable) {
			candidate := readable[position]
			position++
			if !replayPrefixItem(candidate) {
				continue
			}
			got, err := replayItemDigest(candidate)
			if err != nil {
				return ClientCycle{}, err
			}
			if got == want {
				found = true
				break
			}
		}
		if !found {
			return ClientCycle{}, ErrClientCycleConflict
		}
		proof = append(proof, want)
	}
	state, err := NewClientCycle(scope, boundary, readable, nativeEnabled)
	if err != nil {
		return ClientCycle{}, err
	}
	state.ReplayPrefix = proof
	return state, nil
}

// ReplayCoverage may be used only on an authenticated OpenClientCycle result.
// It covers the entire exact, ordered, adjacent proof, including repetitions.
// A similar phrase, a partial prefix or a repeated question after the packet
// never grants deletion. History validation and target choice are separate.
func (s ClientCycle) ReplayCoverage(preceding []Object) int {
	if s.Validate() != nil {
		return 0
	}
	if coverage := clientReplayCoverage(preceding, s.ReplayPrefix, s.ReplayProfile); coverage > 0 {
		return coverage
	}
	return clientReplayWithoutAbortedNotice(preceding, s.ReplayPrefix, s.ReplayProfile, s.Common.Items)
}
