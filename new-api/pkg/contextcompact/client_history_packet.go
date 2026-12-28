package contextcompact

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const clientHistoryCarryFormat = "client-history-carry-v1"

// ClientHistoryPacket is an authenticated transport, not another paid cycle.
// Carry covers only input already present before an ordinary response. The
// response itself remains outside this packet and must be delivered unchanged.
type ClientHistoryPacket struct {
	Cycle ClientCycle         `json:"cycle"`
	Carry *ClientHistoryCarry `json:"carry,omitempty"`
}

// ClientHistoryCarry retains the complete representations around the old cycle.
// Prefix/Suffix contain original typed items, including known private reasoning;
// readers derive their readable projections afresh. No nested checkpoint is
// allowed. SourceViewSHA256 proves an exact replacement when the previous input
// is still present. Only AEAD authentication makes these fields trustworthy.
type ClientHistoryCarry struct {
	Version          int      `json:"version"`
	SourceViewSHA256 string   `json:"source_view_sha256"`
	Prefix           []Object `json:"prefix"`
	Suffix           []Object `json:"suffix"`
	ReplayPrefix     []string `json:"replay_prefix,omitempty"`
	ReplayProfile    string   `json:"replay_profile,omitempty"`
}

// WithNativeRebind keeps the original cycle/source/lane identity. It cannot
// obtain a lease, dispatch a request or prove settlement. Those are host duties.
// A caller cannot omit current tools/users by supplying its own carry arrays.
func (v ClientHistoryView) WithNativeRebind(slot ClientNativeRebind) (ClientHistoryPacket, error) {
	if v.cycle == nil || v.trigger || v.cycle.Scope != v.scope {
		return ClientHistoryPacket{}, ErrClientCycleConflict
	}
	next, err := cloneClientCycle(*v.cycle)
	if err != nil || !clientRebindTransition(next.NativeRebind, &slot, next) {
		return ClientHistoryPacket{}, ErrClientCycleConflict
	}
	source, err := clientHistoryViewDigest(v)
	if err != nil {
		return ClientHistoryPacket{}, err
	}
	next.NativeRebind = &slot
	carry := &ClientHistoryCarry{Version: 1, SourceViewSHA256: source,
		Prefix: append([]Object{}, v.prefix.native...), Suffix: append([]Object{}, v.suffix.native...)}
	if len(v.wireReplay) > 0 {
		carry.ReplayProfile = preferredClientReplayProfile(v.wireReplay)
		carry.ReplayPrefix, err = clientReplayProof(v.wireReplay, carry.ReplayProfile)
		if err != nil {
			return ClientHistoryPacket{}, err
		}
	}
	packet := ClientHistoryPacket{Cycle: next, Carry: carry}
	if err = packet.validate(v.scope); err != nil {
		return ClientHistoryPacket{}, err
	}
	// Clone all nested objects: neither the supplied slot nor a caller editing
	// this result may mutate the admitted immutable view.
	raw, err := common.Marshal(packet)
	var cloned ClientHistoryPacket
	if err != nil || common.DecodeJsonStrict(raw, &cloned) != nil {
		return ClientHistoryPacket{}, ErrClientCycleConflict
	}
	return cloned, nil
}

func (p ClientHistoryPacket) validate(scope ClientHistoryScope) error {
	if p.Cycle.Scope != scope || p.Cycle.HistoryImages != nil || p.Cycle.Validate() != nil {
		return ErrClientCycleConflict
	}
	if p.Carry == nil {
		return nil
	}
	c := p.Carry
	if c.Version != 1 || !validClientDigest(c.SourceViewSHA256) || p.Cycle.NativeRebind == nil ||
		c.Prefix == nil || c.Suffix == nil || !validClientReplayProfile(c.ReplayProfile) || len(c.ReplayPrefix) > 32768 {
		return ErrClientCycleConflict
	}
	for _, digest := range c.ReplayPrefix {
		if !validClientDigest(digest) {
			return ErrClientCycleConflict
		}
	}
	// projectClientHistorySuffix forbids all nested compaction packets and
	// unknown opaque history while retaining known independent reasoning.
	prefix, err := projectClientHistorySuffix(c.Prefix)
	if err != nil {
		return err
	}
	suffix, err := projectClientHistorySuffix(c.Suffix)
	if err != nil {
		return err
	}
	count := len(p.Cycle.Common.Items) + len(p.Cycle.Native.Items) + len(c.Prefix) + len(c.Suffix)
	if p.Cycle.NativeRebind.Result != nil {
		count += len(p.Cycle.NativeRebind.Result.Native.Items)
	}
	raw, err := common.Marshal(p)
	if err != nil || len(raw) > maxCheckpointBytes || count > 32768 {
		return ErrClientCycleConflict
	}
	view := ClientHistoryView{scope: scope, cycle: &p.Cycle, prefix: prefix, suffix: suffix}
	for _, native := range []bool{false, true} {
		items, readErr := view.History(native, native)
		if readErr != nil || len(items) > 32768 {
			return ErrClientCycleConflict
		}
	}
	return nil
}

func clientHistoryViewDigest(v ClientHistoryView) (string, error) {
	if v.cycle == nil || v.cycle.Scope != v.scope || v.cycle.Validate() != nil {
		return "", ErrClientCycleConflict
	}
	// Carry/packet identity is deliberately absent. This is the complete
	// logical input, and can be flattened repeatedly without nested packets.
	raw, err := common.Marshal(struct {
		Cycle  ClientCycle `json:"cycle"`
		Prefix []Object    `json:"prefix"`
		Suffix []Object    `json:"suffix"`
	}{*v.cycle, append([]Object{}, v.prefix.native...), append([]Object{}, v.suffix.native...)})
	if err != nil || len(raw) > maxCheckpointBytes {
		return "", ErrClientCycleConflict
	}
	return clientBytesDigest(raw), nil
}

// clientRebindTransition validates only monotone transport state. It is not a
// replacement for the durable unique native_rebind invocation lane.
func clientRebindTransition(before, after *ClientNativeRebind, cycle ClientCycle) bool {
	if after == nil || after.ValidateFor(cycle) != nil {
		return false
	}
	if before == nil {
		return after.Status == "intent"
	}
	if before.ValidateFor(cycle) != nil {
		return false
	}
	oldRaw, oldErr := common.Marshal(before)
	newRaw, newErr := common.Marshal(after)
	if oldErr != nil || newErr != nil {
		return false
	}
	if bytes.Equal(oldRaw, newRaw) {
		return true
	}
	oldIdentity, newIdentity := *before, *after
	oldIdentity.Status, newIdentity.Status = "intent", "intent"
	oldIdentity.Invocation, newIdentity.Invocation = nil, nil
	oldIdentity.Result, newIdentity.Result = nil, nil
	oldRaw, _ = common.Marshal(oldIdentity)
	newRaw, _ = common.Marshal(newIdentity)
	if !bytes.Equal(oldRaw, newRaw) {
		return false
	}
	switch before.Status {
	case "intent":
		// A host can publish only the settled result, without exposing its
		// intermediate reserved/dispatched packets to the client.
		return after.Status == "reserved" || after.Status == "dispatched" || after.Status == "unknown" || after.Status == "failed" || after.Status == "ready"
	case "reserved", "dispatched", "unknown":
		if before.Invocation == nil || after.Invocation == nil {
			return false
		}
		oldInvocation, newInvocation := *before.Invocation, *after.Invocation
		if oldInvocation.DeliverySHA256 == "" && before.Status == "reserved" {
			newInvocation.DeliverySHA256 = ""
			// A delegated offer becomes fixed at its first actual local send.
			// Every subsequent state must retain the same signed requirement.
			newInvocation.DispatchMode, newInvocation.RequiredDomain, newInvocation.OfferSHA256 = "", "", ""
		}
		if oldInvocation != newInvocation {
			return false
		}
		if before.Status == "unknown" {
			// Reconciliation of this exact invocation is allowed; re-dispatch,
			// a new identity and turning unknown into retryable failed are not.
			return after.Status == "ready"
		}
		return after.Status == "dispatched" || after.Status == "unknown" || after.Status == "failed" || after.Status == "ready"
	default:
		return false // ready/failed are immutable except identical replay above.
	}
}

// SealClientHistoryPacket is reader-before-writer functionality. With no carry
// it preserves the old v5 encoding. A carry uses a distinct authenticated format
// marker: OpenClientCycle must reject it instead of silently dropping suffixes.
func (c Codec) SealClientHistoryPacket(userID int, packet ClientHistoryPacket) (Object, error) {
	if userID <= 0 || packet.validate(packet.Cycle.Scope) != nil {
		return nil, ErrClientCycleConflict
	}
	if packet.Carry == nil {
		return c.SealClientCycle(userID, packet.Cycle)
	}
	// Share one image archive across the old common and complete carry. Only
	// already-normalized images pass; optional transport never silently rewrites
	// a newly supplied original image while claiming an exact source proof.
	items := append(append(append([]Object{}, packet.Cycle.Common.Items...), packet.Carry.Prefix...), packet.Carry.Suffix...)
	prepared, archive, err := PrepareHistoryImages(items, nil)
	if err != nil {
		return nil, err
	}
	restored, err := RestoreHistoryImages(prepared, archive)
	if err != nil || clientWindowDigest(restored) != clientWindowDigest(items) {
		return nil, failure("context_compaction_image_not_prepared", "Historical images must be normalized before freezing the carry")
	}
	commonCount, prefixCount := len(packet.Cycle.Common.Items), len(packet.Carry.Prefix)
	carry := *packet.Carry
	packet.Carry = &carry
	packet.Cycle.Common.Items = prepared[:commonCount]
	packet.Cycle.HistoryImages = archive
	carry.Prefix = prepared[commonCount : commonCount+prefixCount]
	carry.Suffix = prepared[commonCount+prefixCount:]
	raw, err := common.Marshal(packet)
	if err != nil || len(raw) == 0 || len(raw) > maxCheckpointBytes {
		return nil, ErrClientCycleConflict
	}
	zipped, err := gzipCheckpoint(raw, gzip.DefaultCompression)
	if err == nil && !compressedCheckpointRatioAllowed(len(raw), len(zipped)) {
		zipped, err = gzipCheckpoint(raw, gzip.HuffmanOnly)
	}
	if err != nil || !compressedCheckpointRatioAllowed(len(raw), len(zipped)) {
		return nil, ErrClientCycleConflict
	}
	payload, err := common.Marshal(clientCycleEnvelope{Version: 5, Format: clientHistoryCarryFormat, Bytes: len(raw), SHA256: clientBytesDigest(raw), GZIP: zipped})
	if err != nil || len(payload) > maxCheckpointBytes {
		return nil, ErrClientCycleConflict
	}
	return c.sealPayload(userID, 5, clientCyclePrefix, payload)
}

// OpenClientHistoryPacket accepts old v5 cycles and the carry format. It never
// trusts a caller-supplied scope/epoch from ciphertext as current authority.
func (c Codec) OpenClientHistoryPacket(userID int, scope ClientHistoryScope, item Object) (ClientHistoryPacket, error) {
	var empty ClientHistoryPacket
	if userID <= 0 || !validClientScope(scope) || !IsClientCycle(item) {
		return empty, ErrClientCycleConflict
	}
	content, _ := item["encrypted_content"].(string)
	encoded := strings.TrimPrefix(content, clientCyclePrefix)
	if len(encoded) > base64.RawURLEncoding.EncodedLen(maxCheckpointBytes+64) {
		return empty, ErrClientCycleConflict
	}
	wire, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return empty, ErrClientCycleConflict
	}
	aead, err := c.aead()
	if err != nil {
		return empty, err
	}
	if len(wire) < aead.NonceSize()+aead.Overhead() {
		return empty, ErrClientCycleConflict
	}
	plain, err := aead.Open(nil, wire[:aead.NonceSize()], wire[aead.NonceSize():], checkpointVersionAAD(userID, 5))
	if err != nil {
		return empty, failure("context_compaction_auth_failed", "Client history authentication failed")
	}
	var envelope clientCycleEnvelope
	if common.DecodeJsonStrict(plain, &envelope) != nil || envelope.Version != 5 {
		return empty, ErrClientCycleConflict
	}
	if envelope.Format == "" {
		cycle, err := c.OpenClientCycle(userID, scope, item)
		return ClientHistoryPacket{Cycle: cycle}, err
	}
	if envelope.Format != clientHistoryCarryFormat || envelope.Bytes <= 0 || envelope.Bytes > maxCheckpointBytes ||
		!validClientDigest(envelope.SHA256) || !compressedCheckpointRatioAllowed(envelope.Bytes, len(envelope.GZIP)) {
		return empty, ErrClientCycleConflict
	}
	source := bytes.NewReader(envelope.GZIP)
	reader, err := gzip.NewReader(source)
	if err != nil {
		return empty, ErrClientCycleConflict
	}
	reader.Multistream(false)
	raw, readErr := io.ReadAll(io.LimitReader(reader, int64(envelope.Bytes)+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || len(raw) != envelope.Bytes || source.Len() != 0 || clientBytesDigest(raw) != envelope.SHA256 {
		return empty, ErrClientCycleConflict
	}
	var packet ClientHistoryPacket
	if common.DecodeJsonStrict(raw, &packet) != nil || packet.Carry == nil || packet.Cycle.Scope != scope {
		return empty, ErrClientCycleConflict
	}
	commonCount, prefixCount := len(packet.Cycle.Common.Items), len(packet.Carry.Prefix)
	items := append(append(append([]Object{}, packet.Cycle.Common.Items...), packet.Carry.Prefix...), packet.Carry.Suffix...)
	items, err = RestoreHistoryImages(items, packet.Cycle.HistoryImages)
	if err != nil || len(items) < commonCount+prefixCount {
		return empty, ErrClientCycleConflict
	}
	packet.Cycle.Common.Items = items[:commonCount]
	packet.Cycle.HistoryImages = nil
	packet.Carry.Prefix = items[commonCount : commonCount+prefixCount]
	packet.Carry.Suffix = items[commonCount+prefixCount:]
	if packet.validate(scope) != nil {
		return empty, ErrClientCycleConflict
	}
	return packet, nil
}
