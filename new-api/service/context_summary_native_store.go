package service

import (
	"context"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/tidwall/gjson"
)

// A revoked dormant mapping must not block an unrelated accepted response.
// Referenced mappings keep the original strict transaction/ledger validation.
func nativeCheckpointArchiveCandidates(ctx context.Context, store *model.ContextSummaryStore, scope model.ContextSummaryScope, branch string, epoch int64, old, referenced []ContextSummaryNativeCheckpoint) ([]ContextSummaryNativeCheckpoint, error) {
	if len(old) == 0 {
		return nil, nil
	}
	identities := make([]model.ContextSummarySourceIdentity, len(old))
	for i, binding := range old {
		identities[i] = binding.Source
	}
	confirmed, err := store.MatchCompletedSources(ctx, scope, branch, epoch, identities)
	if err != nil {
		return nil, err
	}
	if len(confirmed) != len(old) {
		return nil, model.ErrContextSummaryConflict
	}
	needed := make(map[string]bool, len(referenced))
	for _, binding := range referenced {
		needed[binding.CheckpointSHA256] = true
	}
	var archive []ContextSummaryNativeCheckpoint
	for i, binding := range old {
		if confirmed[i] || needed[binding.CheckpointSHA256] {
			archive = append(archive, binding)
		}
	}
	return archive, nil
}

// Each publication archives at most two independently bounded sets: the old
// authenticated hot bundle and the newly accepted checkpoints. This does not
// increase the reader's eight-mapping or aggregate cold recovery budget.
func sealNativeCheckpointWrites(cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, epoch, revision int64, groups ...[]ContextSummaryNativeCheckpoint) ([]model.ContextSummaryNativeCheckpointWrite, error) {
	if len(groups) > 2 {
		return nil, ErrContextSummaryCompletionInvalid
	}
	var writes []model.ContextSummaryNativeCheckpointWrite
	seen := map[string]bool{}
	for _, group := range groups {
		if err := validateNativeCheckpointBundle(group, scope, branch, revision); err != nil {
			return nil, err
		}
		remaining := model.ContextSummaryNativeCheckpointMaxBytes
		for _, binding := range group {
			if binding.Epoch != epoch || seen[binding.CheckpointSHA256] {
				return nil, model.ErrContextSummaryConflict
			}
			seen[binding.CheckpointSHA256] = true
			plain, err := common.Marshal(binding)
			if err != nil || len(plain) > remaining {
				return nil, contextsummary.ErrSummaryTooLarge
			}
			remaining -= len(plain)
			sealed, err := cipher.Seal(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: epoch, Revision: binding.SourceRevision, Kind: "native_checkpoint", NativeCheckpointSHA256: binding.CheckpointSHA256}, plain)
			if err != nil {
				return nil, err
			}
			writes = append(writes, model.ContextSummaryNativeCheckpointWrite{CheckpointSHA256: binding.CheckpointSHA256, BindingSHA256: nativeDigest(plain), BindingBytes: len(plain), BindingCiphertext: sealed, SourceRevision: binding.SourceRevision, Source: binding.Source})
		}
	}
	return writes, nil
}

// Only roots actually present in this request and their immutable ancestors are
// loaded. Unrelated hot entries cannot exhaust recovery's count/byte budget.
// Unknown ancestors remain unknown: preserve captured mappings, but the reader
// will refuse to claim restoration when it reaches the missing checkpoint.
func resolveNativeCheckpointClosure(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, epoch, revision int64, candidates []ContextSummaryNativeCheckpoint, input []json.RawMessage) ([]ContextSummaryNativeCheckpoint, error) {
	byHash := make(map[string]ContextSummaryNativeCheckpoint, len(candidates))
	for _, binding := range candidates {
		if _, exists := byHash[binding.CheckpointSHA256]; exists {
			return nil, model.ErrContextSummaryConflict
		}
		byHash[binding.CheckpointSHA256] = binding
	}
	var queue []string
	seen := map[string]bool{}
	add := func(items []json.RawMessage) error {
		for _, item := range items {
			value := gjson.ParseBytes(item)
			if value.Get("type").String() != "compaction" {
				continue
			}
			hash := nativeDigest([]byte(value.Get("encrypted_content").String()))
			if !seen[hash] {
				if len(seen) == nativeCheckpointLimit {
					return model.ErrContextSummaryConflict
				}
				seen[hash] = true
				queue = append(queue, hash)
			}
		}
		return nil
	}
	if err := add(input); err != nil {
		return nil, err
	}
	var closure []ContextSummaryNativeCheckpoint
	remaining := model.ContextSummaryNativeCheckpointMaxBytes
	for cursor := 0; cursor < len(queue); cursor++ {
		hash := queue[cursor]
		binding, found := byHash[hash]
		var plain []byte
		if !found {
			rows, err := store.NativeCheckpoints(ctx, scope, branch, epoch, []string{hash})
			if err != nil {
				return nil, err
			}
			if len(rows) == 0 {
				continue
			}
			if len(rows) != 1 || rows[0].CheckpointSHA256 != hash || rows[0].LifecycleEpoch != epoch || rows[0].SourceRevision > revision || rows[0].BindingBytes <= 0 {
				return nil, model.ErrContextSummaryConflict
			}
			if rows[0].BindingBytes > remaining {
				return nil, contextsummary.ErrSummaryTooLarge
			}
			row := rows[0]
			plain, err = cipher.Open(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: epoch, Revision: row.SourceRevision, Kind: "native_checkpoint", NativeCheckpointSHA256: hash}, string(row.BindingCiphertext))
			if err != nil {
				return nil, err
			}
			if len(plain) != row.BindingBytes || nativeDigest(plain) != row.BindingSHA256 || common.DecodeJsonStrict(plain, &binding) != nil || binding.CheckpointSHA256 != hash || binding.SourceRevision != row.SourceRevision || !row.MatchesSource(binding.Source) {
				return nil, model.ErrContextSummaryConflict
			}
		} else {
			var err error
			plain, err = common.Marshal(binding)
			if err != nil {
				return nil, err
			}
		}
		if len(plain) > remaining {
			return nil, contextsummary.ErrSummaryTooLarge
		}
		if binding.Epoch != epoch {
			return nil, model.ErrContextSummaryConflict
		}
		remaining -= len(plain)
		if err := validateNativeCheckpointBundle([]ContextSummaryNativeCheckpoint{binding}, scope, branch, revision); err != nil {
			return nil, err
		}
		closure = append(closure, binding)
		var original []json.RawMessage
		if err := common.Unmarshal(binding.Input, &original); err != nil {
			return nil, err
		}
		if err := add(original); err != nil {
			return nil, err
		}
	}
	return closure, nil
}
