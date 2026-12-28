package contextcompact

import (
	"bytes"

	"github.com/QuantumNous/new-api/common"
)

func appendClientHistorySuffix(before clientSuffixProjection, after []Object) (clientSuffixProjection, error) {
	return projectClientHistorySuffix(append(append([]Object{}, before.native...), after...))
}

func clientCarryReplayCoverage(carry *ClientHistoryCarry, preceding []Object) int {
	if carry == nil {
		return 0
	}
	return clientReplayCoverage(preceding, carry.ReplayPrefix, carry.ReplayProfile)
}

func readFirstClientHistoryCarry(view *ClientHistoryView, packet ClientHistoryPacket, preceding []Object) error {
	coverage := clientCarryReplayCoverage(packet.Carry, preceding)
	if coverage == 0 {
		material := append(append(append([]Object{}, packet.Cycle.Common.Items...), packet.Carry.Prefix...), packet.Carry.Suffix...)
		coverage = clientReplayWithoutAbortedNotice(preceding, packet.Carry.ReplayPrefix, packet.Carry.ReplayProfile, material)
	}
	if len(packet.Carry.ReplayPrefix) > 0 && len(preceding) > 0 && coverage == 0 {
		return failure("context_compaction_client_replay_changed", "Client replay changed; preserve the current request before using its history carry")
	}
	// A client may retain the exact known user prefix, or just this packet.
	// Uncovered earlier messages remain real input and are never discarded.
	prefix := append(append([]Object{}, preceding[:len(preceding)-coverage]...), packet.Carry.Prefix...)
	var err error
	view.prefix, err = projectClientHistorySuffix(prefix)
	if err != nil {
		return err
	}
	view.suffix, err = projectClientHistorySuffix(packet.Carry.Suffix)
	if err != nil {
		return err
	}
	view.cycle, view.carry, view.replayCount = &packet.Cycle, packet.Carry, coverage
	return nil
}

func sameClientHistoryPacket(view ClientHistoryView, packet ClientHistoryPacket) bool {
	if view.cycle == nil || view.carry == nil || packet.Carry == nil {
		return false
	}
	before, err := common.Marshal(ClientHistoryPacket{Cycle: *view.cycle, Carry: view.carry})
	after, nextErr := common.Marshal(packet)
	return err == nil && nextErr == nil && bytes.Equal(before, after)
}

func replaceClientHistoryCarry(view *ClientHistoryView, packet ClientHistoryPacket) error {
	if view.cycle == nil || packet.Carry == nil || packet.Cycle.Scope != view.scope {
		return ErrClientCycleConflict
	}
	want, err := clientHistoryViewDigest(*view)
	if err == nil && packet.Carry.SourceViewSHA256 != want {
		return clientReplacementSourceChanged()
	}
	if err != nil ||
		!clientRebindTransition(view.cycle.NativeRebind, packet.Cycle.NativeRebind, *view.cycle) {
		return ErrClientCycleConflict
	}
	// A rebind transport may change exactly one slot. Native/Accepted/common,
	// replay and every future cycle field retain their original bytes.
	expected, err := cloneClientCycle(*view.cycle)
	if err != nil {
		return err
	}
	expected.NativeRebind = packet.Cycle.NativeRebind
	before, err := common.Marshal(expected)
	after, nextErr := common.Marshal(packet.Cycle)
	if err != nil || nextErr != nil || !bytes.Equal(before, after) {
		return ErrClientCycleConflict
	}
	// Hash agreement alone is not deletion authority: compare both complete
	// typed representations and the actual retained-user proof explicitly.
	before, err = common.Marshal([][]Object{append([]Object{}, view.prefix.native...), append([]Object{}, view.suffix.native...)})
	after, nextErr = common.Marshal([][]Object{packet.Carry.Prefix, packet.Carry.Suffix})
	if err != nil || nextErr != nil || !bytes.Equal(before, after) {
		return ErrClientCycleConflict
	}
	proof, err := clientReplayProof(view.wireReplay, packet.Carry.ReplayProfile)
	if err != nil || !clientReplacementReplayEqual(proof, packet.Carry.ReplayPrefix) {
		return ErrClientCycleConflict
	}
	view.cycle, view.carry = &packet.Cycle, packet.Carry
	return nil
}
