package relay

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const checkpointImportsHeader = "X-AiOpenTool-Checkpoint-Imports"

var errClientCheckpointImport = errors.New("client_checkpoint_import_unavailable")

// Only a local cause can stop cross-channel fallback. An upstream JSON error
// with the same code or message does not carry this private sentinel.
func IsClientCheckpointImportFailure(err error) bool {
	return errors.Is(err, errClientCheckpointImport)
}

// Imports are explicit authenticated client history, not provider completion
// witnesses. Each attempt restores its own copy before ordinary degradation.
func projectImportedClientCheckpoints(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	if c == nil || c.Request == nil || info == nil || c.GetHeader(checkpointImportsHeader) == "" {
		return body, nil
	}
	fail := func(err error) ([]byte, error) { return nil, fmt.Errorf("%w: %w", errClientCheckpointImport, err) }
	ids := strings.Split(c.GetHeader(checkpointImportsHeader), ",")
	if len(c.Request.Header.Values(checkpointImportsHeader)) != 1 || len(ids) > 16 {
		return fail(model.ErrContextSummaryInvalid)
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if len(id) != 64 || id != strings.ToLower(id) || seen[id] {
			return fail(model.ErrContextSummaryInvalid)
		}
		if _, err := hex.DecodeString(id); err != nil {
			return fail(model.ErrContextSummaryInvalid)
		}
		seen[id] = true
	}
	// A second invocation for an already restored per-attempt body is a no-op.
	// No receipt can inject text unless its exact checkpoint is still present.
	if !hasClientOwnedCompaction(body) {
		return body, nil
	}
	sessionID := contextSummarySessionID(c)
	if info.UserId <= 0 || sessionID == "" || len(c.Request.Header.Values("Session_id")) > 1 || len(c.Request.Header.Values("X-CodexPP-Session-Id")) > 1 {
		return fail(model.ErrContextSummaryConflict)
	}
	scope := model.ContextSummaryScope{OwnerUserID: info.UserId, SessionID: sessionID}
	var store *model.ContextSummaryStore
	var cipher *service.ContextSummaryCipher
	var expectedEpoch int64
	if value, exists := c.Get(contextSummaryAdmissionKey); exists {
		admission, ok := value.(*contextSummaryAdmission)
		if !ok || admission == nil || admission.scope != scope || admission.branch != contextSummaryBranch {
			return fail(model.ErrContextSummaryConflict)
		}
		store, cipher = admission.store, admission.cipher
		if store == nil || cipher == nil {
			return fail(errors.New("checkpoint import storage unavailable"))
		}
		current, err := store.Session(c.Request.Context(), scope)
		if err != nil {
			return fail(err)
		}
		if current.LifecycleEpoch != admission.epoch {
			return fail(model.ErrContextSummaryConflict)
		}
		expectedEpoch = admission.epoch
	} else {
		key, err := model.LoadContextCompactionKey(c.Request.Context())
		if err != nil {
			return fail(err)
		}
		cipher, err = service.NewContextSummaryCipher(key)
		if err != nil {
			return fail(err)
		}
		store = model.NewContextSummaryStore(model.DB, nil)
		current, err := store.Session(c.Request.Context(), scope)
		if err != nil {
			return fail(err)
		}
		expectedEpoch = current.LifecycleEpoch
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() || len(input.Raw) > service.ContextSummaryCompletionMaxBytes || common.ValidateJSONNoDuplicateObjectKeys(body) != nil {
		return fail(model.ErrContextSummaryInvalid)
	}
	var items []json.RawMessage
	if common.DecodeJsonStrict([]byte(input.Raw), &items) != nil {
		return fail(model.ErrContextSummaryInvalid)
	}
	canonical := make([][]byte, len(items))
	for i, item := range items {
		var err error
		canonical[i], err = service.CanonicalContextSummaryItem(item)
		if err != nil {
			return fail(model.ErrContextSummaryInvalid)
		}
	}
	type imported struct {
		receipt *service.ContextSummaryCheckpointImportReceipt
		bundle  *service.ContextSummaryCheckpointImportedHistory
	}
	imports := make(map[string]imported, len(ids))
	budget := len(input.Raw)
	for _, id := range ids {
		receipt, bundle, err := service.LoadContextSummaryCheckpointImportBundle(c.Request.Context(), store, cipher, scope, id)
		if err != nil {
			return fail(err)
		}
		budget += len(bundle.Checkpoint) + len(bundle.History) + len(bundle.CoveredPrefix)
		if budget > service.ContextSummaryCompletionMaxBytes {
			return fail(model.ErrContextSummaryInvalid)
		}
		key := string(bundle.Checkpoint)
		if _, duplicate := imports[key]; duplicate || receipt.Epoch != expectedEpoch || receipt.Branch != contextSummaryBranch || receipt.Provenance != "client_reported" {
			return fail(model.ErrContextSummaryConflict)
		}
		imports[key] = imported{receipt: receipt, bundle: bundle}
	}
	dropped := make(map[int]bool)
	replacements := make(map[int][]json.RawMessage)
	used := make(map[string]bool)
	for index, item := range canonical {
		entry, found := imports[string(item)]
		if !found {
			continue
		}
		if used[entry.receipt.ID] {
			return fail(model.ErrContextSummaryConflict)
		}
		used[entry.receipt.ID] = true
		var history, covered []json.RawMessage
		if common.DecodeJsonStrict(entry.bundle.History, &history) != nil || common.DecodeJsonStrict(entry.bundle.CoveredPrefix, &covered) != nil {
			return fail(model.ErrContextSummaryInvalid)
		}
		// Only exact, explicitly covered prior messages may be removed. A
		// same-text message after the checkpoint is a new instruction, not a copy.
		for _, prior := range covered {
			matched := false
			for i := 0; i < index; i++ {
				if !dropped[i] && bytes.Equal(canonical[i], prior) {
					dropped[i], matched = true, true
					break
				}
			}
			if !matched {
				return fail(model.ErrContextSummaryConflict)
			}
		}
		replacements[index] = history
	}
	if len(used) != len(imports) {
		return fail(model.ErrContextSummaryConflict)
	}
	projected := make([]json.RawMessage, 0, len(items))
	for i, item := range items {
		if dropped[i] {
			continue
		}
		if replacement, found := replacements[i]; found {
			projected = append(projected, replacement...)
		} else {
			projected = append(projected, item)
		}
	}
	if len(projected) > service.ContextSummaryCompletionMaxItems {
		return fail(model.ErrContextSummaryInvalid)
	}
	parts := make([][]byte, len(projected))
	for i := range projected {
		parts[i] = projected[i]
	}
	inputBytes := append(append([]byte{'['}, bytes.Join(parts, []byte{','})...), ']')
	if len(inputBytes) > service.ContextSummaryCompletionMaxBytes {
		return fail(model.ErrContextSummaryInvalid)
	}
	out, err := sjson.SetRawBytes(body, "input", inputBytes)
	if err != nil {
		return fail(err)
	}
	for _, field := range []string{"previous_response_id", "conversation"} {
		out, err = sjson.DeleteBytes(out, field)
		if err != nil || gjson.GetBytes(out, field).Exists() {
			return fail(model.ErrContextSummaryConflict)
		}
	}
	// Receipt reads are independently scoped. Fence the assembled view again so
	// a reset between two reads cannot combine different session lifecycles.
	current, err := store.Session(c.Request.Context(), scope)
	if err != nil {
		return fail(err)
	}
	if current.LifecycleEpoch != expectedEpoch {
		return fail(model.ErrContextSummaryConflict)
	}
	bindClientCheckpointCompletionInput(c, scope, expectedEpoch, inputBytes)
	c.Set("codexpp_history_projection", true)
	c.Set("client_checkpoint_import_receipts", append([]string(nil), ids...))
	return out, nil
}
