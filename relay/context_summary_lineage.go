package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const contextSummaryRequestLineageKey = "context_summary_authenticated_request_lineage"

func prepareContextSummaryLineage(c *gin.Context, cipher *service.ContextSummaryCipher, key []byte, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte) ([]byte, *contextcompact.SummaryBinding) {
	var items []contextcompact.Object
	if common.DecodeJsonStrict(input, &items) != nil {
		return input, nil
	}
	var proof *contextcompact.SummaryBinding
	owned := false
	for _, item := range items {
		if !contextcompact.IsOwned(item) {
			continue
		}
		owned = true
		restored, _, _, binding, err := (contextcompact.Codec{Key: key}).ExpandItemWithSummary(item, scope.OwnerUserID, nil)
		if err == nil && binding == nil {
			// A successfully decoded owned item without a binding is strict v1.
			// Its account authentication alone does not prove session lineage.
			// Only the current scoped cold authority can supply that proof.
			binding = resolveLegacyContextSummaryLineage(cipher, scope, branch, snapshot, restored)
		}
		if err != nil || binding == nil || (proof != nil && !contextcompact.EqualSummaryBinding(proof, binding)) {
			c.Set(contextSummaryRequestLineageKey, nil)
			return input, nil
		}
		proof = binding
	}
	if owned {
		expanded, _, err := (contextcompact.Codec{Key: key}).Expand(items, scope.OwnerUserID)
		if err != nil {
			return input, nil
		}
		input, err = common.Marshal(expanded)
		if err != nil {
			return nil, nil
		}
	} else if value, exists := c.Get(contextSummaryRequestLineageKey); exists {
		proof, _ = value.(*contextcompact.SummaryBinding)
	}
	if proof == nil {
		return input, nil
	}
	carried, err := service.CarriedContextSummaryBody(input, proof)
	if err != nil {
		return input, nil
	}
	_, message, err := service.ResolveContextSummaryLineage(cipher, scope, branch, snapshot, proof, carried)
	if err != nil {
		return input, nil
	}
	if _, _, ok := summaryLineageMessageIndex(input, message); !ok {
		return input, nil
	}
	copy := *proof
	c.Set(contextSummaryRequestLineageKey, &copy)
	return input, &copy
}

// resolveLegacyContextSummaryLineage rebinds an exact, account-authenticated v1
// summary to the current session's published summary and still-current sources.
// It does not recover the checkpoint's original session or obsolete coverage.
// The canonical summary must be inside the authenticated checkpoint itself;
// matching plaintext appended beside an unrelated checkpoint grants nothing.
func resolveLegacyContextSummaryLineage(cipher *service.ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, restored []contextcompact.Object) *contextcompact.SummaryBinding {
	if cipher == nil || snapshot == nil || !snapshot.HasPayload || snapshot.ExpiresAt <= time.Now().UnixMilli() {
		return nil
	}
	proof, err := service.ContextSummaryCheckpointBinding(cipher, scope, branch, snapshot)
	if err != nil {
		return nil
	}
	input, err := common.Marshal(restored)
	if err != nil {
		return nil
	}
	carried, err := service.CarriedContextSummaryBody(input, proof)
	if err != nil {
		return nil
	}
	_, message, err := service.ResolveContextSummaryLineage(cipher, scope, branch, snapshot, proof, carried)
	if err != nil {
		return nil
	}
	if _, _, unique := summaryLineageMessageIndex(input, message); !unique {
		return nil
	}
	return proof
}

func summaryLineageMessageIndex(input []byte, message map[string]any) (int, string, bool) {
	if _, valid := contextsummary.HistoricalMessageText(message); !valid {
		return 0, "", false
	}
	var items []json.RawMessage
	if common.DecodeJsonStrict(input, &items) != nil {
		return 0, "", false
	}
	found, digest := -1, ""
	for index, item := range items {
		canonical, err := service.CanonicalContextSummaryItem(item)
		if err != nil {
			return 0, "", false
		}
		var candidate map[string]any
		if common.DecodeJsonStrict(canonical, &candidate) != nil || !contextsummary.EquivalentHistoricalMessage(candidate, message) {
			continue
		}
		if found >= 0 {
			return 0, "", false
		}
		found = index
		sum := sha256.Sum256(item)
		digest = hex.EncodeToString(sum[:])
	}
	return found, digest, found >= 0
}

func admitContextSummaryLineage(c *gin.Context, admission *contextSummaryAdmission) {
	if admission.lineage == nil {
		return
	}
	carried, err := service.CarriedContextSummaryBody(admission.input, admission.lineage)
	if err != nil {
		return
	}
	records, message, err := service.ResolveContextSummaryLineage(admission.cipher, admission.scope, admission.branch, admission.snapshot, admission.lineage, carried)
	if err != nil || len(records) == 0 {
		return
	}
	index, digest, present := summaryLineageMessageIndex(admission.input, message)
	if !present {
		return
	}
	refs := make([]model.ContextSummarySourceReference, 0, len(records))
	for _, record := range records {
		refs = append(refs, model.ContextSummarySourceReference{EventID: record.Ref, ContentSHA256: record.ContentSHA256})
	}
	resolved, err := admission.store.ResolveVerifiedBackgroundSources(c.Request.Context(), admission.scope, admission.branch, admission.epoch, refs)
	if err != nil || len(resolved) != len(records) {
		return
	}
	byRef := make(map[string]*model.ContextSummarySourceIdentity, len(resolved))
	for _, identity := range resolved {
		if identity != nil {
			byRef[identity.EventID] = identity
		}
	}
	prompt := make([]contextsummary.PromptSource, 0, len(records))
	for _, record := range records {
		identity := byRef[record.Ref]
		if identity == nil || identity.EventRevision != record.EventRevision || identity.ClassificationRevision != record.ClassificationRevision {
			return
		}
		prompt = append(prompt, contextsummary.PromptSource{Ref: record.Ref, Text: record.Text})
	}
	sum := sha256.Sum256(admission.input)
	inputHash := hex.EncodeToString(sum[:])
	selection := ContextSummaryV2Selection{UserID: admission.scope.OwnerUserID, InputSHA256: inputHash}
	if value, exists := c.Get(contextSummaryV2SelectionKey); exists {
		if current, ok := value.(ContextSummaryV2Selection); ok && current.InputSHA256 == inputHash && current.UserID == selection.UserID {
			selection = current
		}
	}
	selection.Inherited = []contextSummaryV2Inherited{{InputIndex: index, ItemSHA256: digest, Sources: prompt}}
	remaining := make([]ContextSummaryV2Source, 0, len(selection.Sources))
	for _, source := range selection.Sources {
		if byRef[source.SourceRef] != nil {
			// The exact same already-covered background may be redundantly
			// replayed beside its authenticated checkpoint. Replace both copies,
			// but present its source identity to the engine only once.
			selection.Inherited = append(selection.Inherited, contextSummaryV2Inherited{InputIndex: source.InputIndex, ItemSHA256: source.ItemSHA256, CoveredRefs: []string{source.SourceRef}})
		} else {
			remaining = append(remaining, source)
		}
	}
	selection.Sources = remaining
	// This revision is trusted only because the proof was authenticated and
	// resolved against the current encrypted source lineage above. It lets the
	// durable block planner distinguish a previously acknowledged partial
	// publication from a new source revision without trusting client fields.
	selection.AcknowledgedSummaryRevision = admission.lineage.SummaryRevision
	SetContextSummaryV2Selection(c, selection)
}
