package relay

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const continuationFitExpansionKey = "context_summary_continuation_owned_expansion"

// Created only after the existing authenticated codec succeeds. This retains
// digests and the bounded measurement candidate, never a reusable send permit.
type continuationFitRestoration struct {
	scope                                   model.ContextSummaryScope
	branch                                  string
	epoch, revision                         int64
	sourceDigest                            string
	lineage                                 *contextcompact.SummaryBinding
	originEnvelopeDigest, sourceInputDigest string
	checkpointCount                         int
}

func continuationFitOwnedCheckpoint(item map[string]json.RawMessage) bool {
	if len(item) != 3 {
		return false
	}
	var kind, id, content string
	if common.Unmarshal(item["type"], &kind) != nil || kind != "compaction" ||
		common.Unmarshal(item["id"], &id) != nil || !strings.HasPrefix(id, "cmp_aiot_") ||
		common.Unmarshal(item["encrypted_content"], &content) != nil {
		return false
	}
	base64url := func(value string) bool {
		if value == "" {
			return false
		}
		for _, c := range value {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
				return false
			}
		}
		return true
	}
	if !base64url(strings.TrimPrefix(id, "cmp_aiot_")) {
		return false
	}
	for _, prefix := range []string{"aiot-compact-v1:", "aiot-compact-v2:", "aiot-compact-v3:"} {
		if strings.HasPrefix(content, prefix) {
			return base64url(strings.TrimPrefix(content, prefix))
		}
	}
	return false
}

// Called exclusively by expandContextCompaction after all owned checkpoints
// were authenticated and fully expanded. Strict preflight rules exclude every
// other rewriting branch there: malformed items, stale triggers, continuation
// pointers, foreign checkpoints and parser recovery cannot produce this map.
func rememberContinuationFitOwnedExpansion(c *gin.Context, userID int, before, after []byte, parsedChanged bool) {
	if c == nil || c.Request == nil || userID <= 0 || parsedChanged || len(after) > continuationFitMaxBytes {
		return
	}
	if _, present := c.Get(continuationFitExpansionKey); present {
		return
	}
	candidate := parseContinuationFitCandidate(before)
	if candidate == nil || candidate.OptIn.Version != 2 {
		return
	}
	value, _ := c.Get(contextSummaryAdmissionKey)
	admission, ok := value.(*contextSummaryAdmission)
	if !ok || admission == nil || admission.store == nil || admission.cipher == nil || admission.snapshot == nil ||
		admission.snapshotReadError != nil || admission.sourceError != nil || admission.lineage == nil ||
		admission.scope.OwnerUserID != userID || admission.scope.SessionID != contextSummarySessionID(c) ||
		admission.epoch != admission.snapshot.LifecycleEpoch {
		return
	}
	var original, expanded map[string]json.RawMessage
	if common.DecodeJsonStrict(before, &original) != nil || common.DecodeJsonStrict(after, &expanded) != nil {
		return
	}
	oldInput, newInput := original["input"], expanded["input"]
	delete(original, "input")
	delete(expanded, "input")
	a, err := common.Marshal(original)
	if err != nil {
		return
	}
	b, err := common.Marshal(expanded)
	if err != nil {
		return
	}
	ad, err := continuationFitEnvelopeDigest(a)
	if err != nil {
		return
	}
	bd, err := continuationFitEnvelopeDigest(b)
	if err != nil || ad != bd {
		return
	}
	// The scoped admission independently restored this same original request.
	// Account-authenticated v1 alone is insufficient; it needs durable lineage.
	if !continuationFitSameInput(admission.input, newInput) {
		return
	}
	var input []map[string]json.RawMessage
	var readable any
	if common.DecodeJsonStrict(newInput, &input) != nil || len(input) < 2 ||
		common.DecodeJsonStrict(newInput, &readable) != nil || !continuationFitTextOnly(readable) {
		return
	}
	last := input[len(input)-1]
	if len(last) != 1 || string(last["type"]) != `"compaction_trigger"` {
		return
	}
	for _, item := range input[:len(input)-1] {
		if string(item["type"]) == `"compaction_trigger"` {
			return
		}
	}
	originDigest, err := continuationFitEnvelopeDigest(candidate.Wire)
	if err != nil {
		return
	}
	sourceDigest, err := continuationFitEnvelopeDigest(oldInput)
	if err != nil {
		return
	}
	var source []map[string]json.RawMessage
	if common.DecodeJsonStrict(oldInput, &source) != nil {
		return
	}
	count := 0
	for _, item := range source {
		if continuationFitOwnedCheckpoint(item) {
			count++
		}
	}
	var envelope map[string]json.RawMessage
	if common.DecodeJsonStrict(candidate.Wire, &envelope) != nil {
		return
	}
	envelope["input"], err = common.Marshal(input[:len(input)-1])
	if err != nil {
		return
	}
	wire, err := common.Marshal(envelope)
	if err != nil || len(wire) > continuationFitMaxBytes {
		return
	}
	lineageBytes, err := common.Marshal(admission.lineage)
	if err != nil {
		return
	}
	var lineage contextcompact.SummaryBinding
	if common.DecodeJsonStrict(lineageBytes, &lineage) != nil {
		return
	}
	candidate.Input, candidate.Wire = append([]byte(nil), newInput...), wire
	candidate.Restoration = &continuationFitRestoration{scope: admission.scope, branch: admission.branch,
		epoch: admission.epoch, revision: admission.snapshot.Revision, sourceDigest: admission.snapshot.SourceDigest,
		lineage: &lineage, originEnvelopeDigest: originDigest, sourceInputDigest: sourceDigest, checkpointCount: count}
	c.Set(continuationFitExpansionKey, candidate)
}

func continuationFitRestorationCurrent(c *gin.Context, info *relaycommon.RelayInfo, candidate *continuationFitCandidate) bool {
	if c == nil || c.Request == nil || info == nil || candidate == nil || candidate.Restoration == nil {
		return false
	}
	proof := candidate.Restoration
	value, _ := c.Get(contextSummaryAdmissionKey)
	admission, ok := value.(*contextSummaryAdmission)
	if !ok || admission == nil || admission.store == nil || admission.snapshotReadError != nil || admission.sourceError != nil ||
		admission.scope != proof.scope || info.UserId != proof.scope.OwnerUserID || contextSummarySessionID(c) != proof.scope.SessionID ||
		admission.branch != proof.branch || admission.epoch != proof.epoch || !contextcompact.EqualSummaryBinding(admission.lineage, proof.lineage) ||
		!continuationFitSameInput(admission.input, candidate.Input) {
		return false
	}
	current, err := admission.store.Metadata(c.Request.Context(), proof.scope, proof.branch)
	return err == nil && current.LifecycleEpoch == proof.epoch && current.Revision == proof.revision && current.SourceDigest == proof.sourceDigest
}
