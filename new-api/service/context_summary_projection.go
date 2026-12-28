package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/tidwall/gjson"
)

// ContextSummaryProjectionResult is a destination-ready portable summary. The
// durable row is only a derived cache; the authenticated common snapshot stays
// the authority and is rechecked before every read.
type ContextSummaryProjectionResult struct {
	Message   map[string]any
	Row       *model.ContextSummaryProjection
	Reused    bool
	Persisted bool
}

// ReplaceOpaqueHistoryWithPortableSummary replaces only old provider state
// that is proven to precede the latest user turn. Pending or ambiguous tools
// make the operation a no-op so a provider call is never replayed or silently
// detached from its result.
func ReplaceOpaqueHistoryWithPortableSummary(input []byte, message map[string]any) ([]byte, []int, error) {
	var items []json.RawMessage
	if common.DecodeJsonStrict(input, &items) != nil || len(items) == 0 || message == nil {
		return input, nil, nil
	}
	messageRaw, err := common.Marshal(message)
	if err != nil {
		return input, nil, err
	}
	lastUser := -1
	calls := make(map[string]int)
	results := make(map[string]int)
	callIndexes := make(map[string]int)
	resultIndexes := make(map[string]int)
	for index, raw := range items {
		value := gjson.ParseBytes(raw)
		if value.Get("role").String() == "user" {
			lastUser = index
		}
		kind := value.Get("type").String()
		callID := value.Get("call_id").String()
		if kind == "function_call" || kind == "custom_tool_call" {
			if callID == "" {
				return input, nil, nil
			}
			calls[callID]++
			callIndexes[callID] = index
		}
		if kind == "function_call_output" || kind == "custom_tool_call_output" {
			if callID == "" || !value.Get("output").Exists() || (value.Get("status").Exists() && value.Get("status").String() != "completed") {
				return input, nil, nil
			}
			results[callID]++
			resultIndexes[callID] = index
		}
	}
	for callID, count := range calls {
		if count != 1 || results[callID] != 1 || resultIndexes[callID] <= callIndexes[callID] {
			return input, nil, nil
		}
	}
	for callID := range results {
		if calls[callID] != 1 {
			return input, nil, nil
		}
	}
	var remove []int
	for index, raw := range items {
		value := gjson.ParseBytes(raw)
		kind := value.Get("type").String()
		opaque := (kind == "reasoning" || kind == "compaction") && (value.Get("encrypted_content").String() != "" || value.Get("encrypted_reasoning").String() != "")
		if opaque && index < lastUser {
			remove = append(remove, index)
		}
	}
	if len(remove) == 0 {
		return input, nil, nil
	}
	removed := make(map[int]bool, len(remove))
	for _, index := range remove {
		removed[index] = true
	}
	projected := make([]json.RawMessage, 0, len(items)-len(remove)+1)
	inserted := false
	for index, raw := range items {
		if !inserted && removed[index] {
			projected = append(projected, messageRaw)
			inserted = true
		}
		if !removed[index] {
			projected = append(projected, raw)
		}
	}
	if !inserted {
		return input, nil, nil
	}
	out, err := common.Marshal(projected)
	return out, remove, err
}

func projectionDigest(raw []byte, spec model.ContextSummaryProjectionSpec) string {
	h := sha256.New()
	for _, part := range []string{string(raw), spec.DestinationProviderID, spec.DestinationChannelID, spec.DestinationModel, spec.WireProtocol, spec.Schema, spec.RecipeDigest} {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// LoadOrCreateContextSummaryProjection reads a previously persisted target
// view or derives it once from the current common summary. It never invokes a
// model and never treats a provider opaque checkpoint as readable plaintext.
func LoadOrCreateContextSummaryProjection(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, spec model.ContextSummaryProjectionSpec) (*ContextSummaryProjectionResult, error) {
	if store == nil || cipher == nil || snapshot == nil || strings.TrimSpace(branch) == "" {
		return nil, model.ErrContextSummaryInvalid
	}
	if spec.Branch == "" {
		spec.Branch = branch
	}
	if spec.Branch != branch {
		return nil, model.ErrContextSummaryConflict
	}
	if spec.SourceRevision == 0 {
		spec.SourceRevision = snapshot.Revision
	}
	if spec.LifecycleEpoch == 0 {
		spec.LifecycleEpoch = snapshot.LifecycleEpoch
	}
	if spec.SourceDigest == "" {
		spec.SourceDigest = snapshot.SourceDigest
	}
	if spec.SummaryRevision == 0 {
		spec.SummaryRevision = snapshot.SummaryRevision
	}
	if spec.SummarySourceRevision == 0 {
		spec.SummarySourceRevision = snapshot.SummarySourceRevision
	}
	if spec.State == "" {
		spec.State = "ready"
	}
	if spec.Schema == "" {
		spec.Schema = contextsummary.SchemaVersion
	}
	if spec.SummaryRevision < 1 || spec.SummarySourceRevision < 1 {
		return nil, model.ErrContextSummaryNotFound
	}
	proof, err := ContextSummaryCheckpointBinding(cipher, scope, branch, snapshot)
	if err != nil {
		return nil, err
	}
	if spec.ActualInvocationID == "" {
		spec.ActualInvocationID = snapshot.PublishedInvocationID
	}
	if spec.ActualInvocationID != "" {
		if invocation, invocationErr := store.Invocation(ctx, scope, spec.ActualInvocationID); invocationErr == nil {
			// Producer is the signed physical receipt when a pool/CPA stage
			// exists. The configured invocation fields remain a compatibility
			// fallback for older rows, but must not overwrite a known producer.
			spec.ActualProviderID = invocation.Producer.ProviderID
			if spec.ActualProviderID == "" {
				spec.ActualProviderID = invocation.Provider
			}
			spec.ActualModel = invocation.Producer.ActualModel
			if spec.ActualModel == "" {
				spec.ActualModel = invocation.ActualModel
			}
			if spec.ActualModel == "" {
				spec.ActualModel = invocation.Producer.UpstreamModel
			}
			if spec.ActualModel == "" {
				spec.ActualModel = invocation.Model
			}
		} else if !errors.Is(invocationErr, model.ErrContextSummaryNotFound) {
			return nil, invocationErr
		}
	}
	_, message, err := ResolveContextSummaryLineage(cipher, scope, branch, snapshot, proof)
	if err != nil {
		return nil, err
	}
	raw, err := common.Marshal(message)
	if err != nil || len(raw) > model.ContextSummaryProjectionMaxBytes {
		return nil, model.ErrContextSummaryInvalid
	}
	if spec.ProjectionDigest == "" {
		spec.ProjectionDigest = projectionDigest(raw, spec)
	}
	key, err := model.ContextSummaryProjectionKey(scope, spec)
	if err != nil {
		return nil, err
	}
	open := func(row *model.ContextSummaryProjection) (*ContextSummaryProjectionResult, error) {
		plain, openErr := cipher.Open(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: snapshot.LifecycleEpoch, Revision: snapshot.SummarySourceRevision, Kind: "projection", ProjectionKey: row.ID}, string(row.ProjectionCiphertext))
		if openErr != nil {
			return nil, openErr
		}
		var projected map[string]any
		if common.DecodeJsonStrict(plain, &projected) != nil || !contextsummary.EquivalentHistoricalMessage(projected, message) {
			return nil, model.ErrContextSummaryInvalid
		}
		return &ContextSummaryProjectionResult{Message: projected, Row: row, Reused: true, Persisted: true}, nil
	}
	if row, readErr := store.Projection(ctx, scope, snapshot, spec); readErr == nil {
		return open(row)
	} else if !errors.Is(readErr, model.ErrContextSummaryNotFound) {
		return nil, readErr
	}
	sealed, err := cipher.Seal(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: snapshot.LifecycleEpoch, Revision: snapshot.SummarySourceRevision, Kind: "projection", ProjectionKey: key}, raw)
	if err != nil {
		return nil, err
	}
	spec.ProjectionCiphertext = sealed
	row, reused, err := store.SaveProjection(ctx, scope, snapshot, spec)
	if err != nil {
		return nil, err
	}
	if reused {
		return open(row)
	}
	return &ContextSummaryProjectionResult{Message: message, Row: row, Reused: false, Persisted: true}, nil
}
