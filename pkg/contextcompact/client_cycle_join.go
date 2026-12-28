package contextcompact

import (
	"bytes"

	"github.com/QuantumNous/new-api/common"
)

// JoinClientCyclePackets authenticates three client-supplied packets before
// joining independent results of the same frozen cycle. source must still carry
// its full readable source. The current owner/scope are supplied by the host's
// existing authorization boundary, never taken from a packet. This does not
// check revocation, settle usage, grant a send, acknowledge a client save, or
// load a server body. Carry/rebind packets require a separate transport contract.
//
// Only the cycle is returned. Current prefix/suffix messages must remain outside
// this operation; callers must bind a later replacement to their current window
// before publishing it. This helper is not connected to any business writer.
func (c Codec) JoinClientCyclePackets(ownerID int, scope ClientHistoryScope, source, left, right Object) (ClientCycle, error) {
	base, err := c.OpenClientCycle(ownerID, scope, source)
	if err != nil {
		return ClientCycle{}, err
	}
	first, err := c.OpenClientCycle(ownerID, scope, left)
	if err != nil {
		return ClientCycle{}, err
	}
	second, err := c.OpenClientCycle(ownerID, scope, right)
	if err != nil {
		return ClientCycle{}, err
	}
	return joinClientCycleLanes(base, first, second)
}

// joinClientCycleLanes is a pure operation on already authenticated values.
// AEAD alone does not prove source preservation, so both results are validated
// again against the complete source, including protected text/tools/images.
func joinClientCycleLanes(base, left, right ClientCycle) (ClientCycle, error) {
	if base.Validate() != nil || base.Common.Status == "ready" || base.NativeRebind != nil || base.HistoryImages != nil {
		return ClientCycle{}, ErrClientCycleConflict
	}
	for _, next := range []ClientCycle{left, right} {
		if !clientJoinSameSource(base, next) || !clientJoinTransition(base, next, false) || !clientJoinTransition(base, next, true) {
			return ClientCycle{}, ErrClientCycleConflict
		}
	}
	commonLane, err := clientJoinLane(base.Common, left.Common, right.Common)
	if err != nil {
		return ClientCycle{}, err
	}
	nativeLane, err := clientJoinLane(base.Native, left.Native, right.Native)
	if err != nil {
		return ClientCycle{}, err
	}
	joined := base
	joined.Common, joined.Native = commonLane, nativeLane
	if nativeLane.Status == "ready" {
		// Accepted output and credential domain belong to the selected native
		// result, not whichever independent result happened to arrive last.
		for _, candidate := range []ClientCycle{left, right} {
			if clientJoinEqual(candidate.Native, nativeLane) {
				if joined.Accepted != nil && !clientJoinEqual(joined.Accepted, candidate.Accepted) {
					return ClientCycle{}, ErrClientCycleConflict
				}
				joined.Accepted = candidate.Accepted
			}
		}
	}
	return cloneClientCycle(joined)
}

func clientJoinEqual(left, right any) bool {
	a, aErr := common.Marshal(left)
	b, bErr := common.Marshal(right)
	return aErr == nil && bErr == nil && bytes.Equal(a, b)
}

func clientJoinSameSource(base, next ClientCycle) bool {
	if next.Validate() != nil || next.Version != base.Version || next.Scope != base.Scope || next.Boundary != base.Boundary ||
		next.ID != base.ID || next.SourceSHA256 != base.SourceSHA256 || next.ReplayProfile != base.ReplayProfile ||
		!clientReplacementReplayEqual(next.ReplayPrefix, base.ReplayPrefix) || next.HistoryImages != nil || next.NativeRebind != nil ||
		!clientJoinEqual(next.CommonTerminal, base.CommonTerminal) ||
		!clientJoinEqual(next.TaskIndex, base.TaskIndex) || next.ActiveTaskID != base.ActiveTaskID ||
		!clientJoinEqual(next.TaskSharedItems, base.TaskSharedItems) {
		return false
	}
	if base.Accepted != nil {
		// In-band answers gain readable output before a common plan is made.
		// Both results must bind that exact accepted terminal, not just the
		// older pre-response input fingerprint.
		return clientJoinEqual(base.Accepted, next.Accepted)
	}
	if next.Accepted == nil {
		return next.Native.Status != "ready"
	}
	a := next.Accepted
	return a.Mode == ClientNativeStandalone && clientWindowDigest(base.Common.Items) == base.SourceSHA256 &&
		compactionInputDigestMatchesCommon(a.NativeInputSHA256, base.Common.Items) &&
		a.CommonSourceSHA256 == base.SourceSHA256 && a.AppendedOutputCount == 0
}

func clientJoinTransition(base, next ClientCycle, native bool) bool {
	before, after := base.Common, next.Common
	if native {
		before, after = base.Native, next.Native
	}
	if clientJoinEqual(before, after) {
		return true
	}
	if before.Status != "pending" && !(before.Status == "unknown" && after.Status == "ready") {
		return false
	}
	if after.Status == "ready" {
		checked, err := base.WithResult(native, ClientCycleResult{CycleID: next.ID, SourceSHA256: next.SourceSHA256,
			DeliverySHA256: after.DeliverySHA256, SourceQuality: after.SourceQuality, Model: after.Model, Provider: after.Provider, Items: after.Items})
		if err != nil {
			return false
		}
		actual := checked.Common
		if native {
			actual = checked.Native
			// Preserve the authenticated actual account domain; WithResult
			// deliberately does not invent a domain for a new native result.
			actual.NativeDomain = after.NativeDomain
		}
		return clientJoinEqual(actual, after)
	}
	if after.Status != "failed" && after.Status != "unknown" {
		return false
	}
	checked, err := base.WithFailure(native, after.Status == "unknown")
	if err != nil {
		return false
	}
	actual := checked.Common
	if native {
		actual = checked.Native
	}
	return clientJoinEqual(actual, after)
}

func clientJoinLane(base, left, right ClientCycleLane) (ClientCycleLane, error) {
	if clientJoinEqual(left, right) || clientJoinEqual(right, base) {
		return left, nil
	}
	if clientJoinEqual(left, base) {
		return right, nil
	}
	// A subsequently authenticated result may reconcile the existing unknown
	// invocation. No state is reset to pending and no dispatch is authorized.
	if left.Status == "unknown" && right.Status == "ready" {
		return right, nil
	}
	if right.Status == "unknown" && left.Status == "ready" {
		return left, nil
	}
	// Conflicting ready results or a failed/ready disagreement need their
	// actual invocation reconciliation; arrival order is not authority.
	return ClientCycleLane{}, ErrClientCycleConflict
}
