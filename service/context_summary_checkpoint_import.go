package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/tidwall/gjson"
)

const ContextSummaryCheckpointImportVersion = "aiot.client-checkpoint-import.v1"

type ContextSummaryCheckpointImportRequest struct {
	Version                string          `json:"version"`
	SourceID               string          `json:"source_id"`
	Branch                 string          `json:"branch"`
	ExpectedEpoch          int64           `json:"expected_epoch"`
	ExpectedSourceRevision int64           `json:"expected_source_revision"`
	NewLifecycleFromEpoch  int64           `json:"new_lifecycle_from_epoch,omitempty"`
	Checkpoint             json.RawMessage `json:"checkpoint"`
	History                json.RawMessage `json:"history"`
	PayloadKind            string          `json:"payload_kind"`
	CoveredPrefix          json.RawMessage `json:"covered_prefix,omitempty"`
}

type ContextSummaryCheckpointImportReceipt struct {
	ID               string `json:"id"`
	SourceID         string `json:"source_id"`
	Branch           string `json:"branch"`
	CheckpointDigest string `json:"checkpoint_digest"`
	HistoryDigest    string `json:"history_digest"`
	PayloadDigest    string `json:"payload_digest"`
	Provenance       string `json:"provenance"`
	Epoch            int64  `json:"epoch"`
	SourceRevision   int64  `json:"source_revision"`
	CreatedAt        int64  `json:"created_at"`
	ExpiresAt        int64  `json:"expires_at"`
}

type ContextSummaryCheckpointImportedHistory struct {
	Version       string          `json:"version"`
	SourceID      string          `json:"source_id"`
	Checkpoint    json.RawMessage `json:"checkpoint"`
	History       json.RawMessage `json:"history"`
	PayloadKind   string          `json:"payload_kind"`
	CoveredPrefix json.RawMessage `json:"covered_prefix"`
}

func checkpointImportDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func checkpointImportReceipt(row *model.ContextSummaryCheckpointImport) *ContextSummaryCheckpointImportReceipt {
	return &ContextSummaryCheckpointImportReceipt{ID: row.ID, SourceID: row.SourceID, Branch: row.Branch,
		CheckpointDigest: row.CheckpointDigest, HistoryDigest: row.HistoryDigest, PayloadDigest: row.PayloadDigest, Provenance: "client_reported",
		Epoch: row.LifecycleEpoch, SourceRevision: row.SourceRevision, CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt}
}

// Validation does not prove that a client checkpoint was decrypted correctly.
// It records authenticated client-reported material under separate provenance.
func validateCheckpointImportPayload(request ContextSummaryCheckpointImportRequest) (*ContextSummaryCheckpointImportedHistory, error) {
	if request.Version != ContextSummaryCheckpointImportVersion || request.Branch != "main" ||
		(request.PayloadKind != "legacy_summary" && request.PayloadKind != "replacement_v2") ||
		len(request.Checkpoint) == 0 || len(request.Checkpoint)+len(request.History)+len(request.CoveredPrefix) > model.ContextSummaryCheckpointImportBytes ||
		common.ValidateJSONNoDuplicateObjectKeys(request.Checkpoint) != nil || common.ValidateJSONNoDuplicateObjectKeys(request.History) != nil {
		return nil, model.ErrContextSummaryInvalid
	}
	checkpoint, err := CanonicalContextSummaryItem(request.Checkpoint)
	if err != nil {
		return nil, model.ErrContextSummaryInvalid
	}
	item := gjson.ParseBytes(checkpoint)
	token := item.Get("encrypted_content")
	if item.Get("type").String() != "compaction" || token.Type != gjson.String ||
		(!strings.HasPrefix(token.String(), "codexpp_compact_v1.") && !strings.HasPrefix(token.String(), "codexpp_compact_v2.")) {
		return nil, model.ErrContextSummaryInvalid
	}
	items, history, err := canonicalNativeItems(request.History)
	if err != nil || len(items) == 0 || len(items) > ContextSummaryCompletionMaxItems {
		return nil, model.ErrContextSummaryInvalid
	}
	for _, raw := range items {
		value := gjson.ParseBytes(raw)
		kind := value.Get("type")
		role := value.Get("role").String()
		implicitMessage := !kind.Exists() && (role == "user" || role == "developer" || role == "assistant" || role == "system") &&
			(value.Get("content").Type == gjson.String || value.Get("content").IsArray())
		if !value.IsObject() || (kind.Exists() && kind.Type != gjson.String) || (kind.String() == "" && !implicitMessage) || kind.String() == "compaction" || kind.String() == "compaction_trigger" {
			return nil, model.ErrContextSummaryInvalid
		}
		for _, key := range []string{"encrypted_content", "encrypted_reasoning"} {
			opaque := value.Get(key)
			if opaque.Exists() && opaque.Type != gjson.Null && (opaque.Type != gjson.String || opaque.String() != "") {
				return nil, model.ErrContextSummaryInvalid
			}
		}
		effectiveKind := kind.String()
		if implicitMessage {
			effectiveKind = "message"
		}
		switch effectiveKind {
		case "message":
			content := value.Get("content")
			if (role != "user" && role != "developer" && role != "assistant" && role != "system") ||
				(content.Type != gjson.String && !content.IsArray()) {
				return nil, model.ErrContextSummaryInvalid
			}
		case "reasoning":
			if !checkpointImportReadableReasoning(value) {
				return nil, model.ErrContextSummaryInvalid
			}
		case "function_call", "custom_tool_call":
			name, callID := value.Get("name"), value.Get("call_id")
			if name.Type != gjson.String || strings.TrimSpace(name.String()) == "" ||
				callID.Type != gjson.String || strings.TrimSpace(callID.String()) == "" {
				return nil, model.ErrContextSummaryInvalid
			}
			field := "arguments"
			if effectiveKind == "custom_tool_call" {
				field = "input"
			}
			if value.Get(field).Type != gjson.String {
				return nil, model.ErrContextSummaryInvalid
			}
		case "function_call_output", "custom_tool_call_output":
			if !value.Get("output").Exists() {
				return nil, model.ErrContextSummaryInvalid
			}
		default:
			// References and unknown provider state are not portable readable
			// history, even if an unrelated field contains visible text.
			return nil, model.ErrContextSummaryInvalid
		}
	}
	// Imported tool receipts remain client-reported history, never executable
	// work or a provider completion witness. Reject incomplete/mismatched pairs.
	if !nativeCompleteTools(items) {
		return nil, model.ErrContextSummaryInvalid
	}
	covered := json.RawMessage("[]")
	if len(request.CoveredPrefix) > 0 {
		if common.ValidateJSONNoDuplicateObjectKeys(request.CoveredPrefix) != nil {
			return nil, model.ErrContextSummaryInvalid
		}
		var prefix []json.RawMessage
		if common.Unmarshal(request.CoveredPrefix, &prefix) != nil || prefix == nil || len(prefix) > ContextSummaryCompletionMaxItems {
			return nil, model.ErrContextSummaryInvalid
		}
		if request.PayloadKind == "legacy_summary" && len(prefix) != 0 {
			return nil, model.ErrContextSummaryInvalid
		}
		for index, raw := range prefix {
			canonical, err := CanonicalContextSummaryItem(raw)
			if err != nil {
				return nil, model.ErrContextSummaryInvalid
			}
			value := gjson.ParseBytes(canonical)
			role := value.Get("role").String()
			kind := value.Get("type")
			if (kind.Exists() && kind.String() != "message") || (role != "user" && role != "developer") ||
				(value.Get("content").Type != gjson.String && !value.Get("content").IsArray()) ||
				value.Get("encrypted_content").Exists() || value.Get("encrypted_reasoning").Exists() {
				return nil, model.ErrContextSummaryInvalid
			}
			prefix[index] = canonical
		}
		covered, err = common.Marshal(prefix)
		if err != nil {
			return nil, err
		}
	}
	return &ContextSummaryCheckpointImportedHistory{Version: request.Version, SourceID: request.SourceID,
		Checkpoint: checkpoint, History: history, PayloadKind: request.PayloadKind, CoveredPrefix: covered}, nil
}

func checkpointImportReadableReasoning(item gjson.Result) bool {
	for _, field := range []string{"content", "summary"} {
		value := item.Get(field)
		if value.Type == gjson.String && strings.TrimSpace(value.String()) != "" {
			return true
		}
		if !value.IsArray() {
			continue
		}
		for _, part := range value.Array() {
			switch part.Get("type").String() {
			case "text", "input_text", "output_text", "summary_text", "reasoning_text":
				text := part.Get("text")
				if text.Type == gjson.String && strings.TrimSpace(text.String()) != "" {
					return true
				}
			}
		}
	}
	return false
}

func ImportContextSummaryCheckpoint(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, request ContextSummaryCheckpointImportRequest) (*ContextSummaryCheckpointImportReceipt, error) {
	if store == nil || cipher == nil || request.ExpectedEpoch < 0 || request.ExpectedSourceRevision < 0 || request.NewLifecycleFromEpoch < 0 ||
		(request.NewLifecycleFromEpoch > 0 && (request.ExpectedEpoch <= request.NewLifecycleFromEpoch || request.ExpectedEpoch != request.NewLifecycleFromEpoch+1 || request.ExpectedSourceRevision != 0)) {
		return nil, model.ErrContextSummaryInvalid
	}
	payload, err := validateCheckpointImportPayload(request)
	if err != nil {
		return nil, err
	}
	epoch := request.ExpectedEpoch
	if epoch == 0 {
		epoch = 1
	}
	checkpointDigest, historyDigest := checkpointImportDigest(payload.Checkpoint), checkpointImportDigest(payload.History)
	id, err := model.ContextSummaryCheckpointImportID(scope, request.SourceID, request.Branch, epoch, checkpointDigest)
	if err != nil {
		return nil, err
	}
	plain, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sealed, err := cipher.Seal(ContextSummaryBinding{Scope: scope, Branch: request.Branch, LifecycleEpoch: epoch,
		Revision: 1, Kind: "client_import", ProjectionKey: id}, plain)
	if err != nil {
		return nil, err
	}
	row, err := store.PutCheckpointImport(ctx, scope, model.ContextSummaryCheckpointImportWrite{
		SourceID: request.SourceID, Branch: request.Branch, ExpectedEpoch: request.ExpectedEpoch, ExpectedSourceRevision: request.ExpectedSourceRevision,
		NewLifecycleFromEpoch: request.NewLifecycleFromEpoch,
		CheckpointDigest:      checkpointDigest, HistoryDigest: historyDigest, PayloadDigest: checkpointImportDigest(plain), Ciphertext: sealed})
	if err != nil {
		return nil, err
	}
	// No durable receipt is acknowledged until the committed bytes read back.
	receipt, _, _, err := LoadContextSummaryCheckpointImport(ctx, store, cipher, scope, row.ID)
	return receipt, err
}

func LoadContextSummaryCheckpointImport(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, receiptID string) (*ContextSummaryCheckpointImportReceipt, json.RawMessage, json.RawMessage, error) {
	receipt, payload, err := LoadContextSummaryCheckpointImportBundle(ctx, store, cipher, scope, receiptID)
	if err != nil {
		return nil, nil, nil, err
	}
	return receipt, payload.Checkpoint, payload.History, nil
}

func LoadContextSummaryCheckpointImportBundle(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, receiptID string) (*ContextSummaryCheckpointImportReceipt, *ContextSummaryCheckpointImportedHistory, error) {
	if store == nil || cipher == nil {
		return nil, nil, model.ErrContextSummaryInvalid
	}
	row, err := store.GetCheckpointImport(ctx, scope, receiptID)
	if err != nil {
		return nil, nil, err
	}
	plain, err := cipher.Open(ContextSummaryBinding{Scope: scope, Branch: row.Branch, LifecycleEpoch: row.LifecycleEpoch,
		Revision: 1, Kind: "client_import", ProjectionKey: row.ID}, string(row.Ciphertext))
	if err != nil {
		return nil, nil, err
	}
	var payload ContextSummaryCheckpointImportedHistory
	if common.DecodeJsonStrict(plain, &payload) != nil || payload.Version != ContextSummaryCheckpointImportVersion || payload.SourceID != row.SourceID ||
		checkpointImportDigest(plain) != row.PayloadDigest || checkpointImportDigest(payload.Checkpoint) != row.CheckpointDigest || checkpointImportDigest(payload.History) != row.HistoryDigest {
		return nil, nil, model.ErrContextSummaryConflict
	}
	id, err := model.ContextSummaryCheckpointImportID(scope, row.SourceID, row.Branch, row.LifecycleEpoch, row.CheckpointDigest)
	if err != nil || id != row.ID {
		return nil, nil, model.ErrContextSummaryConflict
	}
	return checkpointImportReceipt(row), &payload, nil
}
