package contextcompact

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
)

// ClientHistoryView is an immutable per-request view. Its only body inputs are
// the request and an authenticated client packet. It has no mirror or source
// store interface. Authorization metadata is resolved before construction.
type ClientHistoryView struct {
	scope       ClientHistoryScope
	cycle       *ClientCycle
	prefix      clientSuffixProjection
	suffix      clientSuffixProjection
	trigger     bool
	replayCount int
	wireReplay  []Object
	carry       *ClientHistoryCarry
}

// RecoverClientHistoryInput authenticates every client-history packet before
// removing supplemental checkpoints whose current replay cannot be verified.
// from a current wire window after their replay proof no longer matches. The
// caller's current plaintext messages remain the source of truth; the packet
// is supplemental state and must not be sent to a provider or treated as
// executable history. This helper performs no authorization and is intended
// for the relay's durable degradation path.
func (c Codec) RecoverClientHistoryInput(userID int, scope ClientHistoryScope, input []Object, discardPackets bool) ([]Object, []int, error) {
	if userID <= 0 || !validClientScope(scope) || len(input) == 0 || len(input) > 32768 {
		return nil, nil, ErrClientCycleConflict
	}
	filtered := make([]Object, 0, len(input))
	positions := make([]int, 0, len(input))
	removed := make([]int, 0, 1)
	decodedBytes, decodedItems, packets := 0, 0, 0
	for index, item := range input {
		if IsClientCycle(item) {
			packets++
			if packets > maxClientReplacementWindows {
				return nil, nil, ErrClientCycleConflict
			}
			for key, value := range item {
				if key == "internal_chat_message_metadata_passthrough" {
					if value != nil {
						if _, ok := value.(map[string]any); !ok {
							return nil, nil, ErrClientCycleConflict
						}
					}
				} else if key != "type" && key != "id" && key != "encrypted_content" {
					return nil, nil, ErrClientCycleConflict
				}
			}
			packet, err := c.OpenClientHistoryPacket(userID, scope, item)
			if err != nil {
				return nil, nil, err
			}
			raw, err := common.Marshal(packet)
			count := len(packet.Cycle.Common.Items) + len(packet.Cycle.Native.Items)
			if packet.Carry != nil {
				count += len(packet.Carry.Prefix) + len(packet.Carry.Suffix)
			}
			if packet.Cycle.NativeRebind != nil && packet.Cycle.NativeRebind.Result != nil {
				count += len(packet.Cycle.NativeRebind.Result.Native.Items)
			}
			if err != nil || len(raw) > maxCheckpointBytes-decodedBytes || count > 32768-decodedItems {
				return nil, nil, ErrClientCycleConflict
			}
			decodedBytes += len(raw)
			decodedItems += count
			if discardPackets {
				// Preserve recoverable client-owned readable history when only
				// retained images/runtime context changed. Keep current images;
				// do not restore the old native checkpoint or execute old tools.
				if packets == 1 && packet.Carry == nil {
					onePacket := true
					for _, later := range input[index+1:] {
						if IsClientCycle(later) {
							onePacket = false
							break
						}
					}
					if onePacket {
						if recovered, ok := recoverClientImageReplay(packet.Cycle, input[:index]); ok && len(recovered)+len(input)-index-1 <= 32768 {
							complete := append(append([]Object{}, recovered...), input[index+1:]...)
							encoded, encodeErr := common.Marshal(complete)
							if encodeErr == nil && len(encoded) <= maxCheckpointBytes {
								filtered = recovered
								positions = make([]int, len(recovered))
								for i := range positions {
									positions[i] = index
								}
							}
						}
					}
				}
				removed = append(removed, index)
				continue
			}
		}
		filtered = append(filtered, item)
		positions = append(positions, index)
	}
	if len(filtered) == 0 {
		return nil, nil, ErrClientCycleConflict
	}
	// A provider-owned collaboration envelope is also supplemental. If its
	// encrypted body cannot be recovered, retain a truthful placeholder in the
	// derived common view and keep the exact envelope in the degradation archive.
	// Do not manufacture the task text or expose ciphertext to a destination.
	for index, item := range filtered {
		if item["type"] != "agent_message" {
			continue
		}
		raw, err := common.Marshal(item)
		if err != nil {
			return nil, nil, ErrClientCycleConflict
		}
		projected, handled, projectErr := responsescompat.ProjectCollaborationHistoryItem(raw)
		if projectErr == nil && handled {
			var readable Object
			if common.Unmarshal(projected, &readable) != nil {
				return nil, nil, ErrClientCycleConflict
			}
			filtered[index] = readable
			continue
		}
		if !handled || projectErr == nil {
			continue
		}
		filtered[index] = Object{"type": "message", "role": "user", "content": []any{Object{"type": "input_text", "text": "[History compatibility notice: an unreadable delegated message was omitted. Its missing content is unknown; do not infer instructions or repeat work from it.]"}}}
		// Include replaced envelopes as well as deleted packets in the archive's
		// original-position index, so the derived view is fully auditable.
		removed = append(removed, positions[index])
	}
	if len(removed) == 0 {
		return nil, nil, ErrClientCycleConflict
	}
	return filtered, removed, nil
}

// ReadClientHistory accepts one current v5 window and a typed current suffix.
// Known independent reasoning retains native and readable representations;
// legacy/provider-only checkpoints require their explicit compatibility
// path; they cannot silently become a full-source client view. Unverified
// replay is never deleted. An ambiguous edited replay requires a new request
// revision instead of restoring the old instructions over the client's edit.
func (c Codec) ReadClientHistory(userID int, scope ClientHistoryScope, input []Object) (ClientHistoryView, error) {
	var empty ClientHistoryView
	if userID <= 0 || !validClientScope(scope) || len(input) == 0 || len(input) > 32768 {
		return empty, ErrClientCycleConflict
	}
	raw, err := common.Marshal(input)
	if err != nil || len(raw) > maxCheckpointBytes {
		return empty, ErrClientCycleConflict
	}
	var items []Object
	if common.DecodeJsonStrict(raw, &items) != nil {
		return empty, ErrClientCycleConflict
	}
	view := ClientHistoryView{scope: scope}
	if items[len(items)-1]["type"] == "compaction_trigger" {
		if len(items[len(items)-1]) != 1 {
			return empty, ErrClientCycleConflict
		}
		view.trigger = true
		items = items[:len(items)-1]
	}
	items, err = clientHistoryDataItems(items)
	if err != nil {
		return empty, err
	}
	packetPositions := make([]int, 0, 1)
	for i, item := range items {
		if IsClientCycle(item) {
			for key, value := range item {
				if key == "internal_chat_message_metadata_passthrough" {
					// Native inject/compact can attach transport metadata to an
					// existing checkpoint. It is never source, replay, scope or
					// permission proof; the authenticated ciphertext alone binds
					// those values. Preserve the caller's wire and ignore only
					// this known object/null field when opening the packet.
					if value != nil {
						if _, object := value.(map[string]any); !object {
							return empty, ErrClientCycleConflict
						}
					}
					continue
				}
				if key != "type" && key != "id" && key != "encrypted_content" {
					return empty, ErrClientCycleConflict
				}
			}
			if len(packetPositions) >= maxClientReplacementWindows {
				return empty, ErrClientCycleConflict
			}
			packetPositions = append(packetPositions, i)
			continue
		}
		if replayPrefixItem(item) {
			view.wireReplay = append(view.wireReplay, item)
		}
	}
	if len(packetPositions) == 0 {
		if len(items) == 0 {
			return empty, ErrClientCycleConflict
		}
		view.suffix, err = projectClientHistorySuffix(items)
		if err != nil {
			return empty, err
		}
		return view, nil
	}
	folded, err := c.readClientReplacementWindows(userID, scope, items, packetPositions)
	if err != nil {
		return empty, err
	}
	folded.trigger, folded.wireReplay = view.trigger, view.wireReplay
	view = folded
	// Account for expansion across both the retained prefix and the packet.
	expanded, err := view.History(false, false)
	if err != nil {
		return empty, err
	}
	if len(expanded) > 32768 {
		return empty, ErrClientCycleConflict
	}
	return view, nil
}

func (v ClientHistoryView) HasCheckpoint() bool { return v.cycle != nil }
func (v ClientHistoryView) HasTrigger() bool    { return v.trigger }
func (v ClientHistoryView) ReplayCount() int    { return v.replayCount }

// NativeDomain only exposes a valid carried result's fingerprint. The host
// must still compare it with the actual selected credential domain; neither a
// populated string nor the available flag authorizes native history delivery.
func (v ClientHistoryView) NativeDomain() (domain string, available bool) {
	if v.cycle == nil || v.cycle.Scope != v.scope || v.cycle.Validate() != nil ||
		v.cycle.Native.Status != "ready" || !validClientDigest(v.cycle.Native.NativeDomain) {
		return "", false
	}
	return v.cycle.Native.NativeDomain, true
}

// FreezeNext uses deterministic content boundaries rather than request UUIDs
// or clocks, so a transport retry cannot obtain a new paid cycle. A carried
// window with no new material stays in its original cycle, including when one
// lane is ready and the other has failed or has an unknown dispatch outcome.
func (v ClientHistoryView) FreezeNext(nativeEnabled bool) (ClientCycle, error) {
	if v.cycle != nil && len(v.prefix.common) == 0 && len(v.suffix.common) == 0 {
		state, err := cloneClientCycle(*v.cycle)
		if err != nil {
			return ClientCycle{}, err
		}
		// Enabling an unused lane keeps its existing cycle/ledger identity.
		// This does not recreate a replaced source or authorize a retry: the
		// writer must still match the frozen source and acquire its own lease.
		if nativeEnabled && state.Native.Status == "not_requested" {
			state.Native.Status = "pending"
		}
		return state, state.Validate()
	}
	readable, err := v.History(false, false)
	if err != nil {
		return ClientCycle{}, err
	}
	boundary := ClientHistoryBoundary{Revision: 1, FirstEvent: clientWindowDigest(readable[:1]), LastEvent: clientWindowDigest(readable[len(readable)-1:])}
	if v.cycle != nil {
		boundary.ParentCycleID = v.cycle.ID
		boundary.Revision = v.cycle.Boundary.Revision + 1
	}
	return v.Freeze(boundary, nativeEnabled)
}

// History returns a new delivery copy on every call. Native compatibility must
// be established for the actual destination, not inferred from "GPT" in a name.
// Missing/disabled native output always falls back to the complete common view.
func (v ClientHistoryView) History(nativeEnabled, nativeCompatible bool) ([]Object, error) {
	if !validClientScope(v.scope) {
		return nil, ErrClientCycleConflict
	}
	var history []Object
	var err error
	useNative := nativeEnabled && nativeCompatible && (v.cycle == nil || v.cycle.Native.Status == "ready")
	if useNative && v.cycle != nil && len(v.cycle.Native.Items) > 0 && IsClaudeNativeCompaction(v.cycle.Native.Items[0]) {
		// The caller has matched the final credential domain. Keep Claude's
		// signed block first and project independently supplied history through
		// its readable form, including on the shared pool selection path.
		history, matched, err := v.HistoryForClaude(v.cycle.Native.Model, v.cycle.Native.Provider)
		if err != nil {
			return nil, err
		}
		if matched {
			return history, nil
		}
	}
	prefix, suffix := v.prefix.common, v.suffix.common
	if useNative {
		prefix, suffix = v.prefix.native, v.suffix.native
	}
	if v.cycle != nil {
		history, err = v.cycle.SelectHistory(nativeEnabled, nativeCompatible, nil)
		if err != nil {
			return nil, err
		}
		prefix, history = clientProjectNativeReconstruction(v.cycle, prefix, history)
		history = append(history, suffix...)
	} else {
		history = suffix
	}
	history = append(append([]Object(nil), prefix...), history...)
	raw, err := common.Marshal(history)
	if err != nil || len(history) == 0 || len(raw) > maxCheckpointBytes {
		return nil, ErrClientCycleConflict
	}
	var cloned []Object
	if common.DecodeJsonStrict(raw, &cloned) != nil {
		return nil, ErrClientCycleConflict
	}
	return cloned, nil
}

// Freeze binds both generation lanes to exactly the current readable window.
// Editing branch/revision is the host's metadata decision. A supplied parent
// must equal the packet actually carried by this request, never a server copy.
func (v ClientHistoryView) Freeze(boundary ClientHistoryBoundary, nativeEnabled bool) (ClientCycle, error) {
	parent := ""
	if v.cycle != nil {
		parent = v.cycle.ID
		if boundary.Revision <= v.cycle.Boundary.Revision {
			return ClientCycle{}, ErrClientCycleConflict
		}
	}
	if boundary.ParentCycleID != parent {
		return ClientCycle{}, ErrClientCycleConflict
	}
	readable, err := v.History(false, false)
	if err != nil {
		return ClientCycle{}, err
	}
	state, err := NewClientCycle(v.scope, boundary, readable, nativeEnabled)
	if err != nil {
		return ClientCycle{}, err
	}
	// A new source revision carries the authenticated task directory forward.
	// The directory is a client-side projection, so it does not alter the
	// frozen source digest or execution authority; dropping it here would make
	// a normal turn forget all inactive goals before they can be selected again.
	if v.cycle != nil {
		state.TaskIndex = cloneClientTaskIndexes(v.cycle.TaskIndex)
		state.ActiveTaskID = v.cycle.ActiveTaskID
		state.TaskSharedItems = append([]Object(nil), v.cycle.TaskSharedItems...)
		if err = state.Validate(); err != nil {
			return ClientCycle{}, err
		}
	}
	// Prove this request's actual wire replay, including original images whose
	// bytes have become JPEG in the readable view. Earlier replay was already
	// authenticated by ReadClientHistory; new messages occur in this suffix.
	if len(v.wireReplay) > 0 {
		state.ReplayProfile = preferredClientReplayProfile(v.wireReplay)
		state.ReplayPrefix, err = clientReplayProof(v.wireReplay, state.ReplayProfile)
		if err != nil {
			return ClientCycle{}, err
		}
	}
	return state, nil
}

// NativeMaterial describes the source actually available for one backfill to
// the current boundary. It is not a dispatch permit or a claim of restored raw
// history. The host still checks invocation state, budget and real usage.
func (v ClientHistoryView) NativeMaterial(nativeCompatible bool) ([]Object, string, error) {
	quality := "full_source"
	if v.prefix.hasPrivateReasoning || v.suffix.hasPrivateReasoning {
		// An uncheckpointed request can already contain native reasoning.
		// Preserving it or projecting its public summary is not decryption.
		quality = "mixed"
	}
	if v.cycle != nil {
		quality = "summary_only"
		if v.cycle.Common.Status != "ready" || len(v.prefix.common) > 0 || len(v.suffix.common) > 0 {
			// A pending common lane retains its complete frozen input, but
			// that input may itself include an older summary. A ready summary
			// with new client material is likewise mixed, not summary-only.
			// Neither case proves that older original history was restored.
			quality = "mixed"
		}
		if nativeCompatible && v.cycle.Native.Status == "ready" {
			quality = "native_plus_delta"
		}
	}
	history, err := v.History(true, nativeCompatible)
	if err != nil {
		return nil, "", err
	}
	return history, quality, nil
}
