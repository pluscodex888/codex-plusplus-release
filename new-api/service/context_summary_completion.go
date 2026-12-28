package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

const ContextSummaryCompletionMaxBytes = 2 << 20
const ContextSummaryCompletionMaxItems = 256
const contextSummaryBackgroundClassificationRevision = 2

var contextSummaryControlWords = []string{
	"todo", "todos", "deadline", "deadlines", "permission", "permissions",
	"progress", "progresses", "progressed", "progressing", "completed", "uncompleted", "incomplete",
	"must", "should", "do not", "do nothing",
}

var (
	ErrContextSummaryCompletionInvalid  = errors.New("context summary completion is invalid or exceeds its budget")
	ErrContextSummaryCompletionMissing  = errors.New("context summary has no complete response candidate")
	ErrContextSummaryCompletionConflict = errors.New("context summary received conflicting terminal responses")
	ErrContextSummaryCompletionClosed   = errors.New("context summary completion was already finalized")
	ErrContextSummaryCompletionTools    = errors.New("context summary response contains an unresolved tool round")
)

// ContextSummaryCompletedSource is provenance, never a background classification.
// CanonicalItem retains the entire actual output item (or Chat message), including
// unknown fields. Responses distinguishes the two formats; cross-format identity
// cannot be inferred from equal text. Do not persist its plaintext outside the
// encrypted source authority or put it in logs or the hot summary cache.
type ContextSummaryCompletedSource struct {
	Identity         model.ContextSummarySourceIdentity
	CanonicalItem    json.RawMessage
	Responses        bool
	nativeCheckpoint *nativeCheckpointCandidate
}

func (s ContextSummaryCompletedSource) ProtectedRegistration() (model.ContextSummarySourceEventRegistration, error) {
	return model.NewProtectedSummarySource(s.Identity, 0)
}

// ContextSummaryCompletionCollector belongs to one authenticated outer request.
// It holds at most one bounded candidate. It performs no database/network work.
// The controller resets it for each dispatch, and explicitly accepts the final
// successful attempt after the relay/fallback decision. Observing a terminal
// frame alone neither persists a source nor authorizes background compression.
type ContextSummaryCompletionCollector struct {
	mu         sync.Mutex
	requestID  string
	generation uint64
	attemptID  string
	finalized  bool
	candidate  []ContextSummaryCompletedSource
	digest     string
	err        error
	nativeMode string
}

func NewContextSummaryCompletionCollector(requestID string) (*ContextSummaryCompletionCollector, error) {
	if strings.TrimSpace(requestID) == "" || len(requestID) > 256 {
		return nil, ErrContextSummaryCompletionInvalid
	}
	return &ContextSummaryCompletionCollector{requestID: requestID}, nil
}

// Reset creates an attempt-bound callback. A late callback from an abandoned
// attempt cannot overwrite or invalidate a newer attempt, even after Reset.
func (c *ContextSummaryCompletionCollector) Reset(attemptID string) (func([]byte, bool), error) {
	return c.ResetNativeCheckpoint(attemptID, "")
}

// Mode comes from the authenticated request DTO/trigger, never response flags.
func (c *ContextSummaryCompletionCollector) ResetNativeCheckpoint(attemptID, mode string) (func([]byte, bool), error) {
	if c == nil {
		return nil, ErrContextSummaryCompletionInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finalized {
		return nil, ErrContextSummaryCompletionClosed
	}
	c.generation++
	c.candidate, c.digest, c.err = nil, "", nil
	if strings.TrimSpace(attemptID) == "" || len(attemptID) > 256 || c.requestID == "" {
		c.err = ErrContextSummaryCompletionInvalid
		return nil, c.err
	}
	c.attemptID = attemptID
	if mode != "" && mode != NativeCheckpointCompact && mode != NativeCheckpointTrigger {
		return nil, ErrContextSummaryCompletionInvalid
	}
	if !NativeCheckpointCaptureEnabled() {
		mode = ""
	}
	c.nativeMode = mode
	generation := c.generation
	return func(body []byte, responses bool) { c.observe(generation, attemptID, body, responses) }, nil
}

// Discard invalidates outstanding callbacks without executing a commit. The
// next candidate requires Reset; this does not cancel or pause the user task.
func (c *ContextSummaryCompletionCollector) Discard() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.candidate, c.digest, c.err = nil, "", nil
}

func (c *ContextSummaryCompletionCollector) observe(generation uint64, attemptID string, body []byte, responses bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finalized || c.generation != generation || c.err != nil {
		return
	}
	items, err := contextSummaryCompletedItems(body, responses)
	var native *nativeCheckpointCandidate
	if responses && c.nativeMode != "" {
		var output json.RawMessage
		items, output, err = nativeCheckpointCompletedItems(body, c.nativeMode)
		if err == nil && len(output) > 0 {
			native = &nativeCheckpointCandidate{replacement: output, producer: NativeCheckpointProducer{Kind: "accepted_relay_attempt", RequestID: c.requestID, AttemptID: attemptID, Mode: c.nativeMode}}
		}
	}
	if err != nil {
		c.candidate, c.digest, c.err = nil, "", err
		return
	}
	// Hash the bounded canonical outputs, not model-provided IDs or hashes.
	digestHash := sha256.New()
	fmt.Fprintf(digestHash, "%t\x00", responses)
	if native != nil {
		sum := sha256.Sum256(native.replacement)
		digestHash.Write(sum[:])
		digestHash.Write([]byte(native.producer.Mode))
	}
	sources := make([]ContextSummaryCompletedSource, 0, len(items))
	for index, item := range items {
		sum := sha256.Sum256(item)
		digestHash.Write(sum[:])
		event := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", c.requestID, attemptID, index)))
		sources = append(sources, ContextSummaryCompletedSource{
			Identity:      model.ContextSummarySourceIdentity{EventID: "completion:" + hex.EncodeToString(event[:]), EventRevision: 1, ContentSHA256: hex.EncodeToString(sum[:]), SourceKind: model.ContextSummarySourceAssistant, ClassificationRevision: contextSummaryBackgroundClassificationRevision},
			CanonicalItem: item, Responses: responses,
			nativeCheckpoint: native,
		})
	}
	digest := hex.EncodeToString(digestHash.Sum(nil))
	if c.digest != "" {
		if c.digest != digest {
			c.candidate, c.digest, c.err = nil, "", ErrContextSummaryCompletionConflict
		}
		return // A byte-equivalent duplicate terminal event has no new effect.
	}
	c.candidate, c.digest = sources, digest
}

// Finalize consumes the candidate exactly once, including when commit fails:
// an uncertain write must be reconciled by the caller, never blindly replayed.
// commit executes outside the collector lock. It must bind the authenticated
// owner/branch/epoch and register these sources only as protected. accepted must
// mean successful final relay completion, not merely observing a terminal SSE.
func (c *ContextSummaryCompletionCollector) Finalize(ctx context.Context, accepted bool, commit func(context.Context, []ContextSummaryCompletedSource) error) error {
	if c == nil {
		return ErrContextSummaryCompletionInvalid
	}
	c.mu.Lock()
	if c.finalized {
		c.mu.Unlock()
		return ErrContextSummaryCompletionClosed
	}
	c.finalized = true
	c.generation++
	sources, err := c.candidate, c.err
	c.candidate, c.digest = nil, ""
	c.mu.Unlock()
	if !accepted {
		return nil
	}
	if err != nil {
		return err
	}
	if len(sources) == 0 {
		return ErrContextSummaryCompletionMissing
	}
	if ctx == nil || commit == nil {
		return ErrContextSummaryCompletionInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return commit(ctx, sources)
}

func contextSummaryCompletedItems(body []byte, responses bool) ([]json.RawMessage, error) {
	if len(body) == 0 || len(body) > ContextSummaryCompletionMaxBytes || common.ValidateJSONNoDuplicateObjectKeys(body) != nil {
		return nil, ErrContextSummaryCompletionInvalid
	}
	var envelope map[string]json.RawMessage
	if common.Unmarshal(body, &envelope) != nil || envelope == nil {
		return nil, ErrContextSummaryCompletionInvalid
	}
	if detail := bytes.TrimSpace(envelope["error"]); len(detail) > 0 && !bytes.Equal(detail, []byte("null")) {
		return nil, ErrContextSummaryCompletionInvalid
	}
	var items []json.RawMessage
	if responses {
		var status string
		if common.Unmarshal(envelope["status"], &status) != nil || status != "completed" || common.Unmarshal(envelope["output"], &items) != nil {
			return nil, ErrContextSummaryCompletionInvalid
		}
	} else {
		var choices []struct {
			Message      json.RawMessage `json:"message"`
			FinishReason string          `json:"finish_reason"`
		}
		if common.Unmarshal(envelope["choices"], &choices) != nil || len(choices) != 1 {
			return nil, ErrContextSummaryCompletionInvalid
		}
		if choices[0].FinishReason == "tool_calls" || choices[0].FinishReason == "function_call" {
			return nil, ErrContextSummaryCompletionTools
		}
		if choices[0].FinishReason != "stop" {
			return nil, ErrContextSummaryCompletionInvalid
		}
		items = []json.RawMessage{choices[0].Message}
	}
	if len(items) == 0 || len(items) > ContextSummaryCompletionMaxItems {
		return nil, ErrContextSummaryCompletionInvalid
	}
	canonical := make([]json.RawMessage, 0, len(items))
	budget := ContextSummaryCompletionMaxBytes
	for _, item := range items {
		var fields map[string]json.RawMessage
		if common.Unmarshal(item, &fields) != nil || fields == nil {
			return nil, ErrContextSummaryCompletionInvalid
		}
		var status, kind, role string
		if value, exists := fields["status"]; exists && (common.Unmarshal(value, &status) != nil || status != "completed") {
			return nil, ErrContextSummaryCompletionInvalid
		}
		if responses {
			if common.Unmarshal(fields["type"], &kind) != nil {
				return nil, ErrContextSummaryCompletionInvalid
			}
			// A completed generation can propose tools whose execution is still
			// pending. Preserve exact provenance, without declaring those tools
			// executed or admitting their arguments to compression. Projection
			// separately requires the matching receipts before dropping state.
			if kind != "message" && kind != "reasoning" && kind != "compaction" && !completedHistoryTool(fields, kind) {
				return nil, ErrContextSummaryCompletionTools
			}
			if kind == "compaction" {
				var opaque string
				if common.Unmarshal(fields["encrypted_content"], &opaque) != nil || opaque == "" {
					return nil, ErrContextSummaryCompletionInvalid
				}
			}
		}
		if !responses || kind == "message" {
			if common.Unmarshal(fields["role"], &role) != nil || role != "assistant" {
				return nil, ErrContextSummaryCompletionInvalid
			}
		}
		for _, key := range []string{"tool_calls", "function_call"} {
			value := bytes.TrimSpace(fields[key])
			if len(value) > 0 && !bytes.Equal(value, []byte("null")) && !bytes.Equal(value, []byte("[]")) {
				return nil, ErrContextSummaryCompletionTools
			}
		}
		encoded, err := CanonicalContextSummaryItem(item)
		if err != nil || len(encoded) > budget {
			return nil, ErrContextSummaryCompletionInvalid
		}
		budget -= len(encoded)
		canonical = append(canonical, encoded)
	}
	return canonical, nil
}

func completedHistoryTool(fields map[string]json.RawMessage, kind string) bool {
	var id, callID, name, payload string
	if raw, exists := fields["status"]; exists {
		var status string
		if common.Unmarshal(raw, &status) != nil || status != "completed" {
			return false
		}
	}
	if common.Unmarshal(fields["id"], &id) != nil || strings.TrimSpace(id) == "" {
		return false
	}
	if kind == "web_search_call" {
		var status string
		return common.Unmarshal(fields["status"], &status) == nil && status == "completed"
	}
	if kind != "function_call" && kind != "custom_tool_call" {
		return false
	}
	if common.Unmarshal(fields["call_id"], &callID) != nil || strings.TrimSpace(callID) == "" || common.Unmarshal(fields["name"], &name) != nil || strings.TrimSpace(name) == "" {
		return false
	}
	if kind == "custom_tool_call" {
		return common.Unmarshal(fields["input"], &payload) == nil
	}
	return common.Unmarshal(fields["arguments"], &payload) == nil && common.ValidateJSONNoDuplicateObjectKeys([]byte(payload)) == nil
}

// ObserveCompletedRelayResponse is shared by existing adapter completion hooks.
// With a nil observer it preserves the old smart-session behavior and performs
// no extra serialization, storage or IO. The observer only stages in memory.
func ObserveCompletedRelayResponse(info *relaycommon.RelayInfo, body []byte, responses bool) error {
	if info == nil {
		return nil
	}
	if info.ContextSummaryResponseObserver != nil {
		info.ContextSummaryResponseObserver(body, responses)
	}
	if info.SmartSchedulingActive && info.SmartSchedulingSessionID != "" {
		return RecordSmartSessionResponse(info.SmartSchedulingSessionID, body, responses, info.RequestId)
	}
	return nil
}

// CommitContextSummaryCompletion is the only production write path for an
// observed response. Every accepted response stays in the encrypted source
// ledger; only unambiguous background is marked eligible for compression.
// Goals, tasks, permissions, credentials, progress and uncertain prose stay
// protected and therefore cannot enter a summary prompt.
func CommitContextSummaryCompletion(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, input []byte, sources []ContextSummaryCompletedSource) error {
	if store == nil {
		return ErrContextSummaryCompletionInvalid
	}
	session, err := store.Session(ctx, scope)
	if err != nil {
		return err
	}
	current, err := store.Metadata(ctx, scope, branch)
	if err != nil && !errors.Is(err, model.ErrContextSummaryNotFound) {
		return err
	}
	var revision int64
	if current != nil {
		revision = current.Revision
	}
	return CommitContextSummaryCompletionAtVersion(ctx, store, cipher, scope, branch, session.LifecycleEpoch, revision, input, sources)
}

// CommitContextSummaryCompletionAtVersion binds completion to the source read
// before dispatch. A late response must not replace a newer branch snapshot.
func CommitContextSummaryCompletionAtVersion(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, expectedEpoch, expectedRevision int64, input []byte, sources []ContextSummaryCompletedSource, lineage ...*contextcompact.SummaryBinding) error {
	if store == nil || cipher == nil || scope.OwnerUserID <= 0 || len(input) == 0 || len(sources) == 0 || len(sources) > ContextSummaryCompletionMaxItems {
		return ErrContextSummaryCompletionInvalid
	}
	if len(input) > ContextSummaryCompletionMaxBytes || common.ValidateJSONNoDuplicateObjectKeys(input) != nil {
		return ErrContextSummaryCompletionInvalid
	}
	var inputItems []json.RawMessage
	if common.DecodeJsonStrict(input, &inputItems) != nil {
		return ErrContextSummaryCompletionInvalid
	}
	session, err := store.Session(ctx, scope)
	if err != nil {
		return err
	}
	if session.LifecycleEpoch != expectedEpoch || expectedRevision < 0 {
		return model.ErrContextSummaryConflict
	}
	current, err := store.Current(ctx, scope, branch)
	if err != nil && !errors.Is(err, model.ErrContextSummaryNotFound) {
		return err
	}
	if current != nil && current.LifecycleEpoch == expectedEpoch && current.Revision > expectedRevision {
		return archiveConcurrentCompletedSources(ctx, store, cipher, scope, branch, expectedEpoch, expectedRevision, input, sources)
	}
	if (current == nil && expectedRevision != 0) || (current != nil && (current.Revision != expectedRevision || current.LifecycleEpoch != expectedEpoch)) {
		return model.ErrContextSummaryConflict
	}
	records := make([]contextsummary.Source, 0, len(sources))
	oldByDigest := make(map[string]contextsummary.Source)
	var witnesses map[string]json.RawMessage
	var nativeBindings []ContextSummaryNativeCheckpoint
	if current != nil {
		bundle, loadErr := LoadContextSummarySource(cipher, scope, branch, current)
		if loadErr != nil {
			return loadErr
		}
		for _, record := range bundle.Sources {
			oldByDigest[record.ContentSHA256] = record
		}
		witnesses = ContextSummaryHistoryWitnesses(bundle)
		nativeBindings = append(nativeBindings, bundle.NativeCheckpoints...)
	}
	seenRefs := make(map[string]bool)
	retainedDigests := make(map[string]bool)
	if len(lineage) > 1 {
		return ErrContextSummaryCompletionInvalid
	}
	if len(lineage) == 1 && lineage[0] != nil {
		carried, lineageErr := CarriedContextSummaryBody(input, lineage[0])
		if lineageErr != nil {
			return lineageErr
		}
		retained, message, lineageErr := ResolveContextSummaryLineage(cipher, scope, branch, current, lineage[0], carried)
		if lineageErr != nil {
			return lineageErr
		}
		references := make([]model.ContextSummarySourceReference, 0, len(retained))
		for _, record := range retained {
			references = append(references, model.ContextSummarySourceReference{EventID: record.Ref, ContentSHA256: record.ContentSHA256})
		}
		resolved, err := store.ResolveVerifiedBackgroundSources(ctx, scope, branch, expectedEpoch, references)
		if err != nil {
			return err
		}
		for i, record := range retained {
			if resolved[i] == nil || resolved[i].EventRevision != record.EventRevision || resolved[i].ClassificationRevision != record.ClassificationRevision {
				return model.ErrContextSummaryConflict
			}
		}
		present := false
		for _, item := range inputItems {
			canonical, err := CanonicalContextSummaryItem(item)
			if err != nil {
				return err
			}
			var candidate map[string]any
			if err := common.DecodeJsonStrict(canonical, &candidate); err != nil {
				return err
			}
			present = present || contextsummary.EquivalentHistoricalMessage(candidate, message)
		}
		if !present {
			return model.ErrContextSummaryConflict
		}
		for _, record := range retained {
			records = append(records, record)
			seenRefs[record.Ref], retainedDigests[record.ContentSHA256] = true, true
		}
	}
	// Retain only completed identities still present, with unchanged contents,
	// in this request. Client-provided assistant messages never create trust.
	for index, item := range inputItems {
		canonical, canonicalErr := CanonicalContextSummaryItem(item)
		if canonicalErr != nil {
			return canonicalErr
		}
		if comparable, err := ContextSummaryHistoryComparableItem(item); err == nil {
			if witnessed, exists := witnesses[string(comparable)]; exists {
				canonical = witnessed
				inputItems[index] = witnessed
			}
		}
		sum, rawSum := sha256.Sum256(canonical), sha256.Sum256(item)
		digest := hex.EncodeToString(sum[:])
		record, exists := oldByDigest[digest]
		if !exists { // Preserve legacy exact-byte identities without reclassifying.
			record, exists = oldByDigest[hex.EncodeToString(rawSum[:])]
		}
		if exists && !seenRefs[record.Ref] {
			records = append(records, record)
			seenRefs[record.Ref] = true
			retainedDigests[digest] = true
		}
	}
	registrations := make([]model.ContextSummarySourceEventRegistration, 0, len(sources))
	oldNativeCount := len(nativeBindings)
	captureRecords, captureObserved := oldByDigest, witnesses
	captureLoaded := false
	for _, source := range sources {
		if source.nativeCheckpoint != nil && NativeCheckpointCaptureEnabled() {
			if !captureLoaded {
				captureRecords, captureObserved, err = nativeCheckpointCaptureEvidence(ctx, store, cipher, scope, branch, expectedEpoch, input, oldByDigest, witnesses)
				if err != nil {
					return err
				}
				captureLoaded = true
			}
			binding, bindingErr := nativeCheckpointBinding(scope, branch, expectedEpoch, expectedRevision+1, input, source)
			if bindingErr != nil {
				return bindingErr
			}
			binding.ObservedSources, bindingErr = captureNativeCheckpointWitnesses(ctx, store, scope, branch, expectedEpoch, input, captureRecords, captureObserved)
			if bindingErr != nil {
				return bindingErr
			}
			for _, old := range nativeBindings {
				if old.CheckpointSHA256 == binding.CheckpointSHA256 {
					return model.ErrContextSummaryConflict
				}
			}
			nativeBindings = append(nativeBindings, binding)
			if len(nativeBindings)-oldNativeCount > nativeCheckpointLimit {
				return ErrContextSummaryCompletionInvalid
			}
		}
		canonical, canonicalErr := CanonicalContextSummaryItem(source.CanonicalItem)
		if canonicalErr != nil {
			return canonicalErr
		}
		sum := sha256.Sum256(canonical)
		contentHash := hex.EncodeToString(sum[:])
		if source.Identity.ContentSHA256 != contentHash || source.Identity.SourceKind != model.ContextSummarySourceAssistant {
			return ErrContextSummaryCompletionInvalid
		}
		inputItems = append(inputItems, canonical)
		text, ok := completedSourceText(source.CanonicalItem, source.Responses)
		if seenRefs[source.Identity.EventID] || retainedDigests[contentHash] {
			continue
		}
		// Provenance comes from the accepted terminal response, not from finding
		// its new output in the earlier input. Eligibility still uses the same
		// conservative classification and is rechecked against the event ledger.
		// Opaque reasoning still needs an exact completed-source identity for
		// later history projection. Its empty text stays protected and never
		// becomes a summary prompt or a claim that ciphertext was decrypted.
		verified := ok && autoClassifyBackground(text)
		records = append(records, contextsummary.Source{Ref: source.Identity.EventID, Text: text, ContentSHA256: contentHash, EventRevision: source.Identity.EventRevision, ClassificationRevision: source.Identity.ClassificationRevision, VerifiedBackground: verified, ContainsCredentials: !verified, InactiveWork: !verified})
		seenRefs[source.Identity.EventID] = true
		retainedDigests[contentHash] = true
		identity := source.Identity
		identity.ContentSHA256 = contentHash
		var registration model.ContextSummarySourceEventRegistration
		if verified {
			registration, err = model.NewVerifiedBackgroundSummarySource(identity, 0)
		} else {
			registration, err = model.NewProtectedSummarySource(identity, 0)
		}
		if err != nil {
			return err
		}
		registration, err = sealCompletedSourceWitness(cipher, scope, branch, expectedEpoch, source, registration)
		if err != nil {
			return err
		}
		registrations = append(registrations, registration)
	}
	if len(records) == 0 {
		return ErrContextSummaryCompletionMissing
	}
	exact, err := common.Marshal(inputItems)
	if err != nil {
		return err
	}
	bundle := ContextSummarySourceBundle{Version: "aiot.context-summary.source.v2", Sources: records, Exact: exact}
	// Persist the authenticated old and newly accepted mappings before reducing
	// the hot snapshot. A later request may legitimately carry an omitted one.
	closure, err := resolveNativeCheckpointClosure(ctx, store, cipher, scope, branch, expectedEpoch, expectedRevision+1, nativeBindings, inputItems)
	if err != nil {
		return err
	}
	oldArchive, err := nativeCheckpointArchiveCandidates(ctx, store, scope, branch, expectedEpoch, nativeBindings[:oldNativeCount], closure)
	if err != nil {
		return err
	}
	nativeWrites, err := sealNativeCheckpointWrites(cipher, scope, branch, expectedEpoch, expectedRevision+1, oldArchive, nativeBindings[oldNativeCount:])
	if err != nil {
		return err
	}
	nativeBindings = closure
	if len(nativeBindings) > 0 {
		bundle.Version = "aiot.context-summary.source.v3"
		bundle.NativeCheckpoints = nativeBindings
	}
	_, err = saveContextSummarySourceWithNative(ctx, store, cipher, scope, branch, expectedRevision, bundle, registrations, nativeWrites, expectedEpoch)
	if errors.Is(err, contextsummary.ErrSummaryTooLarge) && len(nativeWrites) > 0 && len(bundle.NativeCheckpoints) > 0 {
		// The individually bounded cold mappings are already sealed. Keeping
		// their exact input again inside the hot snapshot can exceed its budget
		// and discard the accepted checkpoint entirely. Publish the same exact
		// history and sources with those mappings only in the atomic cold index.
		// ErrSummaryTooLarge is returned before any database write; all other
		// errors keep their existing conflict/unknown-write behavior.
		bundle.Version = "aiot.context-summary.source.v2"
		bundle.NativeCheckpoints = nil
		_, err = saveContextSummarySourceWithNative(ctx, store, cipher, scope, branch, expectedRevision, bundle, registrations, nativeWrites, expectedEpoch)
		if errors.Is(err, contextsummary.ErrSummaryTooLarge) && len(sources) == 1 && sources[0].nativeCheckpoint != nil {
			// Input plus accepted replacement may itself exceed the hot budget.
			// The cold write already preserves that exact input atomically. A
			// completed native compaction's hot view is its actual replacement,
			// not the pre-compaction input with the checkpoint appended again.
			bundle.Exact = sources[0].nativeCheckpoint.replacement
			bundle.Sources = nil
			for _, record := range records {
				if record.Ref == sources[0].Identity.EventID && record.ContentSHA256 == sources[0].Identity.ContentSHA256 {
					bundle.Sources = append(bundle.Sources, record)
				}
			}
			if len(bundle.Sources) != 1 {
				return ErrContextSummaryCompletionInvalid
			}
			_, err = saveContextSummarySourceWithNative(ctx, store, cipher, scope, branch, expectedRevision, bundle, registrations, nativeWrites, expectedEpoch)
		}
	}
	if errors.Is(err, model.ErrContextSummaryConflict) {
		// The accepted output is already on the client. A confirmed source race
		// must not discard its provenance or replace the concurrently newer view.
		return archiveConcurrentCompletedSources(ctx, store, cipher, scope, branch, expectedEpoch, expectedRevision, input, sources)
	}
	return err
}

// CanonicalContextSummaryItem normalizes JSON encoding only. Every field and
// value, including unknown fields and exact numeric values, remains part of the
// identity. It never converts protocols or grants a source classification.
func CanonicalContextSummaryItem(raw []byte) ([]byte, error) {
	if len(raw) == 0 || len(raw) > ContextSummaryCompletionMaxBytes {
		return nil, ErrContextSummaryCompletionInvalid
	}
	var item map[string]any
	if common.DecodeJsonStrict(raw, &item) != nil || item == nil {
		return nil, ErrContextSummaryCompletionInvalid
	}
	return common.Marshal(item)
}

func completedSourceText(raw json.RawMessage, responses bool) (string, bool) {
	var fields map[string]json.RawMessage
	if common.Unmarshal(raw, &fields) != nil || fields == nil {
		return "", false
	}
	if responses {
		var kind string
		if common.Unmarshal(fields["type"], &kind) != nil || kind != "message" {
			return "", false
		}
	} else {
		var role string
		if common.Unmarshal(fields["role"], &role) != nil || role != "assistant" {
			return "", false
		}
	}
	var content string
	if common.Unmarshal(fields["content"], &content) == nil {
		content = strings.TrimSpace(content)
		return content, content != ""
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if common.Unmarshal(fields["content"], &parts) != nil {
		return "", false
	}
	var b strings.Builder
	for _, part := range parts {
		if part.Type != "text" && part.Type != "output_text" {
			return "", false
		}
		b.WriteString(part.Text)
	}
	content = strings.TrimSpace(b.String())
	return content, content != ""
}

// This classifier is deliberately conservative. A single suspicious marker
// keeps the complete source protected; it never redacts or rewrites plaintext.
func autoClassifyBackground(text string) bool {
	text = strings.ToLower(strings.TrimSpace(text))
	if text == "" || len(text) > 64<<10 {
		return false
	}
	for _, marker := range []string{
		"password", "passwd", "api_key", "apikey", "access_token", "refresh_token", "authorization", "secret", "credential", "token:",
		"目标", "任务", "权限", "密码", "密钥", "凭据", "进度", "完成", "未完成", "待办", "取消", "不要", "必须", "应该",
	} {
		if strings.Contains(text, marker) {
			return false
		}
	}
	// English control words require lexical boundaries: "progressively" is
	// background prose, not the task-state word "progress". Credential markers
	// above deliberately retain substring matching, including identifiers.
	for _, marker := range contextSummaryControlWords {
		if containsSummaryControlWord(text, marker) {
			return false
		}
	}
	return true
}

func containsSummaryControlWord(text, marker string) bool {
	wordLetter := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsMark(r) }
	for offset := 0; offset < len(text); {
		at := strings.Index(text[offset:], marker)
		if at < 0 {
			return false
		}
		at += offset
		end := at + len(marker)
		before, _ := utf8.DecodeLastRuneInString(text[:at])
		after, _ := utf8.DecodeRuneInString(text[end:])
		// Numbers and identifier separators remain conservative boundaries, so
		// "progress45" and "task_progress" are still protected task state.
		if (at == 0 || !wordLetter(before)) && (end == len(text) || !wordLetter(after)) {
			return true
		}
		offset = end
	}
	return false
}
