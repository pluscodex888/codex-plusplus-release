package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// Only authenticated, digest-matched stored bytes can produce this error.
// Consumers may discard that optional history without accepting foreign state
// or weakening owner, lifecycle and source-revision checks.
var ErrContextSummaryStoredSourceFormat = fmt.Errorf("context_summary_stored_source_format: %w", model.ErrContextSummaryInvalid)

// Sources must be classified by trusted ingestion; the exact payload is an
// opaque ledger/recent-message bundle and never enters the summarizer prompt.
// Attachment references belong here, not downloaded attachment bytes.
type ContextSummarySourceBundle struct {
	Version           string                           `json:"version"`
	Sources           []contextsummary.Source          `json:"sources"`
	Exact             json.RawMessage                  `json:"exact"`
	NativeCheckpoints []ContextSummaryNativeCheckpoint `json:"native_checkpoints,omitempty"`
}

// The cold bundle still enforces its own total including Exact. This helper
// separates trusted qualification from the byte budget of one model prompt.
func ContextSummaryQualifiedSources(records []contextsummary.Source) ([]contextsummary.PromptSource, error) {
	return contextsummary.BackgroundSources(records, 2<<20)
}

// Generation eligibility must not change cold qualification or fingerprints:
// legacy coverage and exact records remain readable under their original refs.
// Only the disposable input of a new generation omits whole exact-text items.
func ContextSummaryGenerationSources(records []contextsummary.Source) ([]contextsummary.PromptSource, error) {
	sources, err := ContextSummaryQualifiedSources(records)
	if err != nil {
		return nil, err
	}
	eligible := contextSummaryCompressibleSources(sources)
	if len(sources) > 0 && len(eligible) == 0 {
		return nil, contextsummary.ErrExactSummarySource
	}
	return eligible, nil
}

func contextSummaryCompressibleSources(sources []contextsummary.PromptSource) []contextsummary.PromptSource {
	eligible := make([]contextsummary.PromptSource, 0, len(sources))
	for _, source := range sources {
		if !contextsummary.RequiresExactSummaryText(source.Text) {
			eligible = append(eligible, source)
		}
	}
	return eligible
}

func contextSummaryPendingGenerationSources(sources []contextsummary.PromptSource, covered map[string]string) int {
	pending := 0
	for _, source := range sources {
		if covered[source.Ref] == "" && !contextsummary.RequiresExactSummaryText(source.Text) {
			pending++
		}
	}
	return pending
}

func SaveContextSummarySource(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, expectedRevision int64, bundle ContextSummarySourceBundle, expectedEpoch ...int64) (*model.ContextSummarySnapshot, error) {
	return saveContextSummarySource(ctx, store, cipher, scope, branch, expectedRevision, bundle, nil, expectedEpoch...)
}

// A non-nil registration batch selects atomic completion publication, including
// an empty batch when every source identity is already retained. Validation and
// encryption stay outside the short database transaction.
func saveContextSummarySource(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, expectedRevision int64, bundle ContextSummarySourceBundle, registrations []model.ContextSummarySourceEventRegistration, expectedEpoch ...int64) (*model.ContextSummarySnapshot, error) {
	return saveContextSummarySourceWithNative(ctx, store, cipher, scope, branch, expectedRevision, bundle, registrations, nil, expectedEpoch...)
}

func saveContextSummarySourceWithNative(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, expectedRevision int64, bundle ContextSummarySourceBundle, registrations []model.ContextSummarySourceEventRegistration, native []model.ContextSummaryNativeCheckpointWrite, expectedEpoch ...int64) (*model.ContextSummarySnapshot, error) {
	if store == nil || cipher == nil || !validContextSummarySourceVersion(bundle) || len(bundle.Exact) == 0 {
		return nil, model.ErrContextSummaryInvalid
	}
	// Reject before JSON validation/marshalling allocates copies. Even protected
	// or inactive records consume storage, despite being excluded from prompts.
	if len(bundle.Exact) > 2<<20 || len(bundle.Sources) > contextsummary.MaxSourceRecords {
		return nil, contextsummary.ErrSummaryTooLarge
	}
	budget := (2 << 20) - len(bundle.Exact) - 1024 - len(bundle.Sources)*160
	for _, source := range bundle.Sources {
		// JSON string escaping costs at most six bytes per input byte.
		if budget < 0 || len(source.Ref) > budget/6 {
			return nil, contextsummary.ErrSummaryTooLarge
		}
		budget -= 6 * len(source.Ref)
		if len(source.Text) > budget/6 {
			return nil, contextsummary.ErrSummaryTooLarge
		}
		budget -= 6 * len(source.Text)
	}
	if _, err := ContextSummaryQualifiedSources(bundle.Sources); err != nil {
		return nil, err
	}
	if err := common.ValidateJSONNoDuplicateObjectKeys(bundle.Exact); err != nil {
		return nil, model.ErrContextSummaryInvalid
	}
	if err := validateNativeCheckpointBundle(bundle.NativeCheckpoints, scope, branch, expectedRevision+1); err != nil {
		return nil, err
	}
	plain, err := common.Marshal(bundle)
	if err != nil || len(plain) > 2<<20 {
		return nil, contextsummary.ErrSummaryTooLarge
	}
	sum := sha256.Sum256(plain)
	digest := hex.EncodeToString(sum[:])
	session, err := store.Session(ctx, scope)
	if err != nil {
		return nil, err
	}
	if len(expectedEpoch) > 1 || (len(expectedEpoch) == 1 && session.LifecycleEpoch != expectedEpoch[0]) {
		return nil, model.ErrContextSummaryConflict
	}
	for _, binding := range bundle.NativeCheckpoints {
		if binding.Epoch != session.LifecycleEpoch {
			return nil, model.ErrContextSummaryConflict
		}
	}
	current, err := store.Current(ctx, scope, branch)
	if err != nil && !errors.Is(err, model.ErrContextSummaryNotFound) {
		return nil, err
	}
	if current != nil && err == nil {
		if current.Revision != expectedRevision {
			return nil, model.ErrContextSummaryConflict
		}
		if current.SourceDigest == digest && registrations == nil && len(native) == 0 {
			return current, nil
		}
	} else if expectedRevision != 0 {
		return nil, model.ErrContextSummaryConflict
	}
	sealed, err := cipher.Seal(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: session.LifecycleEpoch, Revision: expectedRevision + 1, Kind: "source"}, plain)
	if err != nil {
		return nil, err
	}
	if registrations != nil || len(native) > 0 {
		return store.PutSourceWithCompletedEventsAndNativeCheckpointsAtEpoch(ctx, scope, branch, session.LifecycleEpoch, expectedRevision, digest, sealed, registrations, native)
	}
	return store.PutSourceAtEpoch(ctx, scope, branch, session.LifecycleEpoch, expectedRevision, digest, sealed)
}

func LoadContextSummarySource(cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot) (*ContextSummarySourceBundle, error) {
	if snapshot == nil {
		return nil, model.ErrContextSummaryInvalid
	}
	plain, err := cipher.Open(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: snapshot.LifecycleEpoch, Revision: snapshot.Revision, Kind: "source"}, string(snapshot.ExactCiphertext))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(plain)
	if hex.EncodeToString(sum[:]) != snapshot.SourceDigest {
		return nil, model.ErrContextSummaryConflict
	}
	var bundle ContextSummarySourceBundle
	if err = common.DecodeJsonStrict(plain, &bundle); err != nil || !validContextSummarySourceVersion(bundle) {
		return nil, ErrContextSummaryStoredSourceFormat
	}
	if err = validateNativeCheckpointBundle(bundle.NativeCheckpoints, scope, branch, snapshot.Revision); err != nil {
		return nil, err
	}
	for _, binding := range bundle.NativeCheckpoints {
		if binding.Epoch != snapshot.LifecycleEpoch {
			return nil, model.ErrContextSummaryConflict
		}
	}
	return &bundle, nil
}
