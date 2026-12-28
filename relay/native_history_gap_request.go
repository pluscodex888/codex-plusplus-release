package relay

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const nativeGapContextKey = "codexpp_native_history_gap_projection"
const nativeGapField = "_codexpp_native_gap"
const nativeGapDomain = "aiopentool/native-history/gap/v1\x00"

// Canonical order must match CPA GapClaims. This is explicitly a lossy,
// durably archived source miss, never a provider-completed readable witness.
type nativeGapClaims struct {
	Version              int    `json:"version"`
	KeyID                string `json:"key_id"`
	Provenance           string `json:"provenance"`
	ArchiveID            string `json:"archive_id"`
	OwnerID              string `json:"owner_id"`
	SessionID            string `json:"session_id"`
	Branch               string `json:"branch"`
	Epoch                int64  `json:"epoch"`
	SourceRevision       int64  `json:"source_revision"`
	SourceDigest         string `json:"source_digest"`
	OriginalInputDigest  string `json:"original_input_digest"`
	ProjectedInputDigest string `json:"projected_input_digest"`
	DecisionsDigest      string `json:"decisions_digest"`
	Method               string `json:"method"`
	Path                 string `json:"path"`
	IssuedAt             int64  `json:"issued_at"`
	ExpiresAt            int64  `json:"expires_at"`
	IdentityNonce        string `json:"identity_nonce"`
	RecoveredInputDigest string `json:"recovered_input_digest,omitempty"`
}

func bindNativeHistoryGapRequest(c *gin.Context, admission *contextSummaryAdmission) {
	bindNativeEnvelopeReadableRequest(c, admission)
	if c != nil {
		delete(c.Keys, nativeGapContextKey)
	}
	if !service.NativeCheckpointCaptureEnabled() || c == nil || c.Request == nil || admission == nil || admission.snapshot == nil {
		return
	}
	c.Set(nativeGapContextKey, func(body []byte, headers http.Header, method, path string) ([]byte, error) {
		if method != http.MethodPost || (path != "/v1/responses" && path != "/v1/server-assistant/responses") {
			return body, nil
		}
		if common.ValidateJSONNoDuplicateObjectKeys(body) != nil || gjson.GetBytes(body, nativeGapField).Exists() {
			return nil, model.ErrContextSummaryInvalid
		}
		// The v1 completed projection has priority. Do not combine two distinct
		// provenance contracts or promote the gap view into its completed ledger.
		if gjson.GetBytes(body, nativePortableField).Exists() {
			return body, nil
		}
		input := gjson.GetBytes(body, "input")
		if !input.IsArray() || len(input.Raw) > 2<<20 {
			return body, nil
		}
		indexes := []int{}
		for i, item := range input.Array() {
			if responsescompat.RecognizedNativeHistoryGapItem([]byte(item.Raw)) {
				indexes = append(indexes, i)
			}
		}
		if len(indexes) == 0 {
			return body, nil
		}
		if headers.Get("X-Answer-User-ID") != strconv.Itoa(admission.scope.OwnerUserID) || headers.Get("Session_id") != admission.scope.SessionID || headers.Get("X-Answer-Level-Nonce") == "" {
			return nil, model.ErrContextSummaryConflict
		}
		if admission.epoch != admission.snapshot.LifecycleEpoch || admission.branch != contextSummaryBranch {
			return nil, model.ErrContextSummaryConflict
		}
		// A preceding stream may commit after this callback was bound. Refresh
		// only the authenticated read view, as the portable callback already
		// does; retain admission's original completion CAS and request bytes.
		return withCurrentHistorySnapshot(c, admission, func(snapshot *model.ContextSummarySnapshot) ([]byte, error) {
			// Recover every available authenticated piece before projecting only the
			// remaining gaps. A partial recovery must not disable continuation.
			currentEdited := false
			inputItems := len(input.Array())
			readable, _, err := service.ProjectContextSummaryHistory(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, []byte(input.Raw), func(decision service.ContextSummaryHistoryDecision) error {
				// A changed item invalidates this supplemental source. Missing later
				// completion items alone do not invalidate the existing gap contract.
				for _, index := range decision.DifferenceIndexes {
					currentEdited = currentEdited || index >= 0 && index < inputItems
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			if currentEdited {
				// A changed readable item forbids prefix restoration, not an independent
				// absence check for unchanged native items. Start from current input;
				// QualifyNativeHistoryGaps below still requires an exact authenticated
				// witness for every omitted item and rejects present/unobserved sources.
				// Keep this fence even when no optional alternative can be produced.
				current, readErr := admission.store.Metadata(c.Request.Context(), admission.scope, admission.branch)
				if readErr != nil {
					return nil, readErr
				}
				if current.ID != snapshot.ID || current.ScopeKey != snapshot.ScopeKey || current.BranchKey != snapshot.BranchKey || current.LifecycleEpoch != snapshot.LifecycleEpoch || current.Revision != snapshot.Revision || current.SourceDigest != snapshot.SourceDigest {
					return nil, model.ErrContextSummaryConflict
				}
				readable = []byte(input.Raw)
			}
			restoredHistory := false
			{
				restoredInput, restored, restoreErr := service.RestoreCurrentNativeGapHistory(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, readable)
				if restoreErr != nil && !errors.Is(restoreErr, service.ErrNativeCheckpointBindingNotFound) {
					return nil, restoreErr
				}
				if restored {
					readable = restoredInput
					restoredHistory = true
				}
			}
			indexes = indexes[:0]
			for i, item := range gjson.ParseBytes(readable).Array() {
				if responsescompat.RecognizedNativeHistoryGapItem([]byte(item.Raw)) {
					indexes = append(indexes, i)
				}
			}
			if len(indexes) == 0 {
				return body, nil
			}
			var gaps []responsescompat.NativeHistoryGap
			if service.CurrentNativeGapContinuationEnabled() {
				if restoredHistory {
					gaps, err = service.QualifyCurrentNativeHistoryGaps(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, readable, indexes, []byte(input.Raw))
				} else {
					gaps, err = service.QualifyCurrentNativeHistoryGaps(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, readable, indexes)
				}
			} else if restoredHistory {
				gaps, err = service.QualifyNativeRestoredHistoryGaps(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, readable, indexes, []byte(input.Raw))
			} else {
				gaps, err = service.QualifyNativeHistoryGaps(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, readable, indexes)
			}
			if err != nil {
				// Qualification failure grants no omission. A legitimate GPT request
				// may own a binding at another offset or carry a later turn absent
				// from this mirror. Neither case grants omission authority, but this
				// optional alternative must not reject the unchanged native request.
				if errors.Is(err, service.ErrNativeHistoryGapSourcePresent) || errors.Is(err, service.ErrNativeHistoryGapSourceUnobserved) {
					return body, nil
				}
				return nil, err
			}
			view := body
			var recoveredInput json.RawMessage
			if !bytes.Equal(readable, []byte(input.Raw)) {
				recoveredInput = readable
				view, err = sjson.SetRawBytes(body, "input", readable)
				if err != nil {
					return nil, err
				}
			}
			projection, err := responsescompat.ProjectNativeHistoryGaps(view, gaps)
			if err != nil {
				return nil, err
			}
			keyID, key, err := nativePortableSigningKey()
			if err != nil {
				return nil, err
			}
			scope, _ := common.Marshal([]string{strconv.Itoa(admission.scope.OwnerUserID), admission.scope.SessionID, admission.branch})
			receipt, err := errorregression.RecordDegradation(c.Request.Context(), "context_native_history_degraded", body, projection.Body, errorregression.DegradationMetadata{RequestID: c.GetString(common.RequestIdKey), Model: gjson.GetBytes(body, "model").String(), Stage: "native_gap_authorization", Reason: "archived_native_gap", Disposition: errorregression.NativeGapPrepared, Scope: summaryCPADigest(scope), SourceRevision: snapshot.Revision, SourceEpoch: snapshot.LifecycleEpoch, RemovedIndexes: projection.Indexes, Fragments: projection.Fragments})
			if err != nil {
				return nil, fmt.Errorf("%w: native gap evidence unavailable", responsescompat.ErrHistoryUnavailable)
			}
			current, err := admission.store.Metadata(c.Request.Context(), admission.scope, admission.branch)
			if err != nil {
				return nil, err
			}
			if current.ID != snapshot.ID || current.ScopeKey != snapshot.ScopeKey || current.BranchKey != snapshot.BranchKey || current.LifecycleEpoch != snapshot.LifecycleEpoch || current.Revision != snapshot.Revision || current.SourceDigest != snapshot.SourceDigest {
				return nil, model.ErrContextSummaryConflict
			}
			projectedInput := []byte(gjson.GetBytes(projection.Body, "input").Raw)
			decisions, _ := common.Marshal(gaps)
			now := time.Now().Unix()
			claims := nativeGapClaims{1, keyID, "archived_native_gap", receipt.ID, strconv.Itoa(admission.scope.OwnerUserID), admission.scope.SessionID, admission.branch, snapshot.LifecycleEpoch, snapshot.Revision, snapshot.SourceDigest, summaryCPADigest([]byte(input.Raw)), summaryCPADigest(projectedInput), summaryCPADigest(decisions), method, path, now, now + 60, headers.Get("X-Answer-Level-Nonce"), ""}
			if len(recoveredInput) != 0 {
				claims.Version = 2
				claims.RecoveredInputDigest = summaryCPADigest(recoveredInput)
			}
			raw, err := common.Marshal(claims)
			if err != nil {
				return nil, err
			}
			encoded := base64.RawURLEncoding.EncodeToString(raw)
			mac := hmac.New(sha256.New, key)
			_, _ = mac.Write([]byte(nativeGapDomain + encoded))
			token := encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
			envelope, err := common.Marshal(struct {
				Token string                             `json:"token"`
				Gaps  []responsescompat.NativeHistoryGap `json:"gaps"`
			}{token, gaps})
			// RawMessage marshaling compacts whitespace/escapes after signing. Keep
			// the authenticated input bytes exactly as the receiver will hash them.
			if err == nil {
				envelope, err = sjson.SetRawBytes(envelope, "input", projectedInput)
			}
			if err == nil && len(recoveredInput) != 0 {
				envelope, err = sjson.SetRawBytes(envelope, "recovered_input", recoveredInput)
			}
			if err != nil {
				return nil, err
			}
			out, err := sjson.SetRawBytes(body, nativeGapField, envelope)
			if err == nil {
				c.Set(service.NativeHistoryRejectionExpectationKey, service.NewNativeHistoryRejectionExpectation(token, keyID, key, claims.ExpiresAt))
			}
			return out, err
		})
	})
}
