package contextcompact

import (
	"bytes"
	"fmt"

	"github.com/QuantumNous/new-api/common"
)

const maxClientReplacementWindows = 8

// A valid packet over an older window is unusable supplemental material, not
// authority to reject or overwrite the client's edited current history. The
// relay authenticates every packet again before durable recovery can drop it.
func clientReplacementSourceChanged() error {
	return fmt.Errorf("%w: %w", failure("context_compaction_client_replay_changed", "Client history changed; recover the current input without reusing stale checkpoints"), ErrClientCycleConflict)
}

// Ordinary backfill output can be appended to an unchanged client history.
// Fold only an authenticated exact replacement of all history before it. Each
// packet is opened once, with a cumulative decoded budget; no recursive reader
// call, source mirror or "last checkpoint wins" rule is involved.
func (c Codec) readClientReplacementWindows(userID int, scope ClientHistoryScope, items []Object, positions []int) (ClientHistoryView, error) {
	view := ClientHistoryView{scope: scope}
	decodedBytes, decodedItems, scanned, previous := 0, 0, 0, -1
	for number, at := range positions {
		for ; scanned < at; scanned++ {
			item := items[scanned]
			if IsClientCycle(item) {
				continue
			}
			raw, err := common.Marshal(item)
			if err != nil || len(raw) > maxCheckpointBytes-decodedBytes || decodedItems >= 32768 {
				return ClientHistoryView{}, ErrClientCycleConflict
			}
			decodedBytes += len(raw)
			decodedItems++
			if replayPrefixItem(item) {
				view.wireReplay = append(view.wireReplay, item)
			}
		}
		packet, err := c.OpenClientHistoryPacket(userID, scope, items[at])
		if err != nil {
			return ClientHistoryView{}, err
		}
		next := packet.Cycle
		raw, err := common.Marshal(packet)
		count := len(next.Common.Items) + len(next.Native.Items)
		if packet.Carry != nil {
			count += len(packet.Carry.Prefix) + len(packet.Carry.Suffix)
		}
		if next.NativeRebind != nil && next.NativeRebind.Result != nil {
			count += len(next.NativeRebind.Result.Native.Items)
		}
		if err != nil || len(raw) > maxCheckpointBytes-decodedBytes || count > 32768-decodedItems {
			return ClientHistoryView{}, ErrClientCycleConflict
		}
		decodedBytes += len(raw)
		decodedItems += count
		if number == 0 {
			prefix := items[:at]
			if packet.Carry != nil {
				if err := readFirstClientHistoryCarry(&view, packet, prefix); err != nil {
					return ClientHistoryView{}, err
				}
				previous, scanned = at, at+1
				continue
			}
			if (next.Accepted != nil && next.Accepted.Mode == ClientNativeInline || next.CommonTerminal != nil) && len(prefix) > 0 {
				// The first ordinary inline result can follow a complete plain
				// history without an earlier v5. Cover that prefix only when its
				// own pre-response freeze reproduces every bound source field.
				plain, plainErr := projectClientHistorySuffix(prefix)
				initial := ClientHistoryView{scope: scope, suffix: plain, wireReplay: view.wireReplay}
				expected, freezeErr := initial.FreezeNext(true)
				if freezeErr == nil {
					expected, freezeErr = clientExpectedReplayProfile(initial, expected, next.ReplayProfile)
				}
				if plainErr == nil && freezeErr == nil && next.ID == expected.ID && next.SourceSHA256 == expected.SourceSHA256 &&
					next.Boundary == expected.Boundary && clientReplacementReplayEqual(next.ReplayPrefix, expected.ReplayPrefix) {
					valid := validClientInlineReplacement(expected, next)
					if next.CommonTerminal != nil {
						valid = validClientCommonInlineReplacement(expected, next)
					}
					if !valid {
						return ClientHistoryView{}, ErrClientCycleConflict
					}
					view.cycle = &next
					previous, scanned = at, at+1
					continue
				}
			}
			view.replayCount = next.ReplayCoverage(prefix)
			if len(next.ReplayPrefix) > 0 && len(prefix) > 0 && view.replayCount == 0 && !clientNativeReconstructedPrefix(&next, prefix) {
				return ClientHistoryView{}, failure("context_compaction_client_replay_changed", "Client replay changed; preserve the current request and rebind its edited history before reusing the checkpoint")
			}
			view.prefix, err = projectClientHistorySuffix(prefix[:len(prefix)-view.replayCount])
			if err != nil {
				return ClientHistoryView{}, err
			}
		} else {
			segment := items[previous+1 : at]
			if packet.Carry != nil && len(segment) == 0 && sameClientHistoryPacket(view, packet) {
				previous, scanned = at, at+1
				continue
			}
			echoed := 0
			if view.carry == nil {
				var echoErr error
				echoed, echoErr = clientAcceptedOutputReplay(*view.cycle, segment)
				if echoErr != nil {
					return ClientHistoryView{}, echoErr
				}
			}
			view.suffix, err = appendClientHistorySuffix(view.suffix, segment[echoed:])
			if err != nil {
				return ClientHistoryView{}, err
			}
			if packet.Carry != nil {
				if err = replaceClientHistoryCarry(&view, packet); err != nil {
					return ClientHistoryView{}, err
				}
				previous, scanned = at, at+1
				continue
			}
			expected, freezeErr := view.FreezeNext(true)
			if freezeErr == nil {
				expected, freezeErr = clientExpectedReplayProfile(view, expected, next.ReplayProfile)
			}
			if freezeErr == nil && (next.SourceSHA256 != expected.SourceSHA256 || next.Boundary != expected.Boundary ||
				!clientReplacementReplayEqual(next.ReplayPrefix, expected.ReplayPrefix)) {
				return ClientHistoryView{}, clientReplacementSourceChanged()
			}
			if freezeErr != nil || next.ID != expected.ID || next.SourceSHA256 != expected.SourceSHA256 || next.Boundary != expected.Boundary ||
				!clientReplacementReplayEqual(next.ReplayPrefix, expected.ReplayPrefix) ||
				next.Accepted != nil && next.Accepted.Mode != ClientNativeStandalone && next.Accepted.Mode != ClientNativeInline {
				return ClientHistoryView{}, ErrClientCycleConflict
			}
			if next.CommonTerminal != nil && expected.CommonTerminal == nil {
				if !validClientCommonInlineReplacement(expected, next) {
					return ClientHistoryView{}, ErrClientCycleConflict
				}
			} else if next.Accepted != nil && next.Accepted.Mode == ClientNativeInline && expected.Accepted == nil {
				if !validClientInlineReplacement(expected, next) {
					return ClientHistoryView{}, ErrClientCycleConflict
				}
			} else if next.ID == view.cycle.ID && !clientSameCycleReplacement(*view.cycle, next) {
				return ClientHistoryView{}, ErrClientCycleConflict
			}
			view.prefix, view.suffix = clientSuffixProjection{}, clientSuffixProjection{}
			view.carry = nil
		}
		view.cycle = &next
		previous, scanned = at, at+1
	}
	// Only the exact authenticated inline output echo can already be inside the
	// final packet. Everything else remains new material, including repetitions.
	tail := items[previous+1:]
	rawTail, err := common.Marshal(tail)
	if err != nil || len(rawTail) > maxCheckpointBytes-decodedBytes || len(tail) > 32768-decodedItems {
		return ClientHistoryView{}, ErrClientCycleConflict
	}
	echoed := 0
	if view.carry == nil {
		var echoErr error
		echoed, echoErr = clientAcceptedOutputReplay(*view.cycle, tail)
		if echoErr != nil {
			return ClientHistoryView{}, echoErr
		}
	}
	view.suffix, err = appendClientHistorySuffix(view.suffix, tail[echoed:])
	return view, err
}

func clientReplacementReplayEqual(first, second []string) bool {
	if len(first) != len(second) {
		return false
	}
	for i := range first {
		if first[i] != second[i] {
			return false
		}
	}
	return true
}

// Same-cycle backfill may add a native result but cannot reinterpret the ready
// common source, replace a completed native result, or turn an unknown attempt
// back into a retryable pending/failed lane. A complete canonical duplicate is
// idempotent after the exact-prefix check. Changed results obey the packet's
// existing cycle validation and, for ready native, its standalone terminal.
func clientSameCycleReplacement(before, after ClientCycle) bool {
	if before.CommonTerminal != nil || after.CommonTerminal != nil {
		oldTerminal, oldErr := common.Marshal(before.CommonTerminal)
		newTerminal, newErr := common.Marshal(after.CommonTerminal)
		if oldErr != nil || newErr != nil || !bytes.Equal(oldTerminal, newTerminal) {
			return false
		}
	}
	// A native result cannot silently replace an unrelated metadata slot. Slot
	// transitions require their own typed replacement proof, not this branch.
	oldRebind, oldRebindErr := common.Marshal(before.NativeRebind)
	newRebind, newRebindErr := common.Marshal(after.NativeRebind)
	if oldRebindErr != nil || newRebindErr != nil || !bytes.Equal(oldRebind, newRebind) {
		return false
	}
	oldCycle, oldErr := common.Marshal(before)
	newCycle, newErr := common.Marshal(after)
	if oldErr != nil || newErr != nil {
		return false
	}
	if bytes.Equal(oldCycle, newCycle) {
		return true
	}
	oldCommon, oldErr := common.Marshal(before.Common)
	newCommon, newErr := common.Marshal(after.Common)
	if oldErr != nil || newErr != nil {
		return false
	}
	commonChanged := !bytes.Equal(oldCommon, newCommon)
	commonChecked := before
	if commonChanged {
		if before.Common.Status == "ready" {
			return false
		}
		// A previously unfinished common lane may complete alongside native
		// backfill. Re-run the existing pure result validator against its exact
		// carried source; source ID alone cannot permit losing user/tool/image
		// records. An already ready common result remains immutable above.
		var err error
		switch after.Common.Status {
		case "ready":
			commonChecked, err = before.WithResult(false, ClientCycleResult{CycleID: after.ID, SourceSHA256: after.SourceSHA256,
				DeliverySHA256: after.Common.DeliverySHA256, SourceQuality: after.Common.SourceQuality,
				Model: after.Common.Model, Provider: after.Common.Provider, Items: after.Common.Items})
		case "failed", "unknown":
			// Only a pending outcome can advance to a recorded local failure.
			// WithFailure alone is not sufficient: it permits unknown->failed.
			if before.Common.Status != "pending" {
				return false
			}
			commonChecked, err = before.WithFailure(false, after.Common.Status == "unknown")
		default:
			return false
		}
		if err != nil {
			return false
		}
		validated, err := common.Marshal(commonChecked.Common)
		if err != nil || !bytes.Equal(validated, newCommon) {
			return false
		}
	}
	oldNative, oldErr := common.Marshal(before.Native)
	newNative, newErr := common.Marshal(after.Native)
	if oldErr != nil || newErr != nil {
		return false
	}
	if bytes.Equal(oldNative, newNative) {
		// When only common changed, no unrelated Accepted or other metadata
		// may be silently replaced under the same cycle identity.
		validated, err := common.Marshal(commonChecked)
		return commonChanged && err == nil && bytes.Equal(validated, newCycle)
	}
	if before.Native.Status == "ready" || before.Native.Status == "failed" {
		return false
	}
	if before.Native.Status == "unknown" && after.Native.Status != "ready" {
		return false
	}
	if after.Native.Status == "ready" {
		return after.Accepted != nil && after.Accepted.Mode == ClientNativeStandalone
	}
	return after.Native.Status == "pending" || after.Native.Status == "failed" || after.Native.Status == "unknown"
}
