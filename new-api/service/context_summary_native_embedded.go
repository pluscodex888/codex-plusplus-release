package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/tidwall/gjson"
)

// RestoreNativeCheckpointSummaryHistory is solely for private typed summaries.
// Every nested checkpoint still requires its complete authenticated replacement,
// source ledger, current revision and lifecycle. Protected prefix messages are
// carried verbatim; they do not become verified summary background.
func RestoreNativeCheckpointSummaryHistory(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte) ([]byte, bool, error) {
	return restoreNativeCheckpointHistory(ctx, store, cipher, scope, branch, snapshot, input, true)
}

// RestoreNativeCheckpointPortableHistory restores the authenticated checkpoint
// inside a disposable cross-provider view. Current protected prefix messages
// remain verbatim and never become completed-source authority. The complete
// replacement, source registry, tool pairing and final version fence still apply.
// The original GPT request and the strict general reader remain unchanged.
func RestoreNativeCheckpointPortableHistory(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte) ([]byte, bool, error) {
	return restoreNativeCheckpointPortable(ctx, store, cipher, scope, branch, snapshot, input, false)
}

// RestoreNativeCheckpointGapHistory may retain unresolved opaque items. It is
// only an intermediate input to independently qualified, durably archived gap
// handling, never a completed portable witness or a directly sendable request.
func RestoreNativeCheckpointGapHistory(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte) ([]byte, bool, error) {
	return restoreNativeCheckpointPortable(ctx, store, cipher, scope, branch, snapshot, input, true)
}

func restoreNativeCheckpointPortable(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte, allowGaps bool) ([]byte, bool, error) {
	if snapshot == nil || store == nil || cipher == nil {
		return input, false, nil
	}
	originalInput := input
	input, boundChanged, err := portableBoundReasoning(ctx, store, cipher, scope, branch, snapshot, input)
	if err != nil {
		return originalInput, false, err
	}
	// The hot snapshot may omit older completed reasoning identities, or the
	// current user may have shortened/edited the protected prefix. Look up only
	// exact current items in the same epoch's durable witness index. No omitted
	// message is reintroduced and unknown opaque items remain unmodified.
	view, indexes, err := projectNativePortableColdWitnesses(ctx, store, cipher, scope, branch, snapshot, input)
	if err != nil {
		return originalInput, false, err
	}
	out, restored, err := restoreNativeCheckpointHistory(ctx, store, cipher, scope, branch, snapshot, view, true, true, allowGaps)
	if err != nil {
		return originalInput, false, err
	}
	// Explicit JSON null is the absence of ciphertext, not an unresolved native
	// state. Normalize only the disposable complete portable view, after source
	// and version checks. Gap qualification and strict summary inputs stay exact.
	nullChanged := false
	if !allowGaps {
		out, nullChanged, err = portableNullReasoningEncryption(out)
		if err != nil {
			return originalInput, false, err
		}
	}
	return out, restored || boundChanged || len(indexes) > 0 || nullChanged, nil
}

// projectNativePortableColdWitnesses resolves only exact items visible in this
// bounded view. It is reused after authenticated checkpoint expansion so late
// archived completions need not mutate the checkpoint's immutable source list.
func projectNativePortableColdWitnesses(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte) ([]byte, []int, error) {
	records, observed, err := nativeCompletedWitnessEvidence(ctx, store, cipher, scope, branch, snapshot.LifecycleEpoch, input, nil, nil)
	if err != nil {
		return input, nil, err
	}
	var items []json.RawMessage
	if err = common.Unmarshal(input, &items); err != nil {
		return input, nil, err
	}
	comparison := append([]json.RawMessage(nil), items...)
	identities := make(map[string]model.ContextSummarySourceIdentity, len(records))
	for hash, r := range records {
		identities[hash] = model.ContextSummarySourceIdentity{EventID: r.Ref, EventRevision: r.EventRevision, ContentSHA256: r.ContentSHA256, SourceKind: model.ContextSummarySourceAssistant, ClassificationRevision: r.ClassificationRevision}
	}
	for i, item := range items {
		comparable, e := ContextSummaryHistoryComparableItem(item)
		if e != nil {
			return input, nil, e
		}
		if witness, ok := observed[string(comparable)]; ok {
			comparison[i] = witness
		}
	}
	saved, err := common.Marshal(comparison)
	if err != nil {
		return input, nil, err
	}
	view, indexes, err := projectCompletedHistoryFromWitnesses(ctx, store, scope, branch, snapshot, saved, input, identities)
	if err != nil {
		return input, nil, err
	}
	if len(indexes) == 0 && len(identities) != 0 {
		// Citation/logprob transport changes do not erase unchanged readable
		// text. This proves only that readable context remains; it never
		// registers the current message or its metadata as completed output.
		readable, e := portableReadableMetadataWitness(ctx, store, cipher, scope, branch, snapshot, input)
		if e != nil {
			return input, nil, e
		}
		if readable {
			view, indexes, err = projectCompletedHistoryFromWitnessesWithSummary(ctx, store, scope, branch, snapshot, saved, input, identities, true)
			if err != nil {
				return input, nil, err
			}
		}
	}
	return view, indexes, nil
}

// ContextSummaryNativeProtectedPrefixMessage recognizes current messages that
// can be carried unchanged before a verified native checkpoint. Image references
// are inert protected input: this check never downloads or summarizes them.
func ContextSummaryNativeProtectedPrefixMessage(raw []byte) bool {
	return nativeSummaryProtectedMessage(raw)
}

func nativeProtectedLiteralText(raw []byte) bool {
	if !nativeSummaryProtectedMessage(raw) {
		return false
	}
	content := gjson.GetBytes(raw, "content")
	if content.Type == gjson.String {
		return strings.TrimSpace(content.String()) != ""
	}
	for _, part := range content.Array() {
		if strings.TrimSpace(part.Get("text").String()) != "" {
			return true
		}
	}
	return false
}

func nativeSummaryProtectedMessage(raw []byte) bool {
	value := gjson.ParseBytes(raw)
	kind, role := value.Get("type"), value.Get("role").String()
	if !value.IsObject() || (kind.Exists() && (kind.Type != gjson.String || kind.String() != "message")) ||
		(role != "user" && role != "developer" && role != "system") {
		return false
	}
	for _, field := range []string{"encrypted_content", "encrypted_reasoning", "tool_calls", "function_call", "call_id"} {
		if value.Get(field).Exists() {
			return false
		}
	}
	content := value.Get("content")
	if content.Type == gjson.String {
		return true
	}
	if !content.IsArray() {
		return false
	}
	for _, part := range content.Array() {
		kind := part.Get("type").String()
		if !part.IsObject() {
			return false
		}
		switch kind {
		case "input_text", "text":
			if part.Get("text").Type != gjson.String {
				return false
			}
		case "input_image":
			if role != "user" {
				return false
			}
			url, file := part.Get("image_url"), part.Get("file_id")
			if url.Exists() == file.Exists() {
				return false
			}
			reference := url
			if file.Exists() {
				reference = file
			}
			if reference.Type != gjson.String || strings.TrimSpace(reference.String()) == "" {
				return false
			}
			if detail := part.Get("detail"); detail.Exists() && (detail.Type != gjson.String || (detail.String() != "auto" && detail.String() != "high" && detail.String() != "low")) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
