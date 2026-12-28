package relay

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const nativePortableContextKey = "codexpp_native_history_projection"
const nativePortableField = "_codexpp_native_history"
const nativePortableDomain = "aiopentool/native-checkpoint/portable/v1\x00"

// Field order is the versioned canonical CPA nativehistory contract. Owner and
// session are additionally compared with that request's verified levelwire ID.
type nativePortableClaims struct {
	Version             int    `json:"version"`
	KeyID               string `json:"key_id"`
	OwnerID             string `json:"owner_id"`
	SessionID           string `json:"session_id"`
	Branch              string `json:"branch"`
	Epoch               int64  `json:"epoch"`
	SourceRevision      int64  `json:"source_revision"`
	SourceDigest        string `json:"source_digest"`
	OriginalInputDigest string `json:"original_input_digest"`
	PortableInputDigest string `json:"portable_input_digest"`
	Method              string `json:"method"`
	Path                string `json:"path"`
	IssuedAt            int64  `json:"issued_at"`
	ExpiresAt           int64  `json:"expires_at"`
	IdentityNonce       string `json:"identity_nonce"`
}

func nativePortableSigningKey() (string, []byte, error) {
	id, path := os.Getenv("CONTEXT_SUMMARY_RELAY_KEY_ID"), os.Getenv("CONTEXT_SUMMARY_RELAY_KEY_FILE")
	// Reuse the already-installed key only when the separate summary pair is
	// entirely absent. Partial/malformed configuration must never downgrade.
	if id == "" && path == "" {
		id, path = "levelwire-v1", strings.TrimSpace(os.Getenv("USER_LEVEL_SIGNING_KEY_FILE"))
	}
	if id == "" || len(id) > 128 || strings.TrimSpace(id) != id || strings.ContainsAny(id, "\x00\r\n") || path == "" {
		return "", nil, errors.New("native checkpoint signing configuration unavailable")
	}
	key, err := readContextSummaryConfig(path, 4096)
	key = bytes.TrimSpace(key)
	if err != nil || len(key) < 32 {
		return "", nil, errors.New("native checkpoint signing configuration unavailable")
	}
	return id, key, nil
}

func bindNativeCheckpointPortableRequest(c *gin.Context, admission *contextSummaryAdmission) {
	if c != nil {
		delete(c.Keys, nativePortableContextKey)
	}
	if !service.NativeCheckpointCaptureEnabled() {
		return
	}
	if c == nil || admission == nil || admission.snapshot == nil {
		return
	}
	_, err := service.LoadContextSummarySource(admission.cipher, admission.scope, admission.branch, admission.snapshot)
	if err != nil {
		return
	}
	c.Set(nativePortableContextKey, func(body []byte, headers http.Header, method, path string) ([]byte, error) {
		portable, proof, err := nativeReadableSelfProjection(c, admission, body)
		if err != nil {
			return body, err
		}
		// The identity nonce is produced after channel overrides are removed.
		if method != http.MethodPost || path != "/v1/responses" || headers.Get("X-Answer-User-ID") != strconv.Itoa(admission.scope.OwnerUserID) || headers.Get("Session_id") != admission.scope.SessionID || headers.Get("X-Answer-Level-Nonce") == "" {
			if proof != nil {
				return body, errNativeReadableProof
			}
			return body, nil
		}
		input := gjson.GetBytes(body, "input")
		if !input.IsArray() {
			return body, nil
		}
		changed := proof != nil
		if !changed && nativePortableInputIsReadable([]byte(input.Raw)) {
			return body, nil
		}
		sourceSnapshot := admission.snapshot
		if !changed {
			portable, err = withCurrentHistorySnapshot(c, admission, func(snapshot *model.ContextSummarySnapshot) ([]byte, error) {
				sourceSnapshot = snapshot
				// Ordinary accepted GPT reasoning has a completed source even
				// when no native compact endpoint was ever called. Preserve the
				// native input for GPT and sign the verified readable alternative
				// for the physical non-GPT target selected inside CPA.
				view, indexes, projectionErr := service.ProjectContextSummaryHistoryWithLineage(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, []byte(input.Raw), admission.lineage)
				if projectionErr != nil {
					return nil, projectionErr
				}
				if len(indexes) > 0 && nativePortableInputIsReadable(view) {
					changed = true
					return view, nil
				}
				// Recent reasoning and older native checkpoints have distinct
				// authenticated sources. A partial recent projection must still
				// expand the older checkpoint, using the same source snapshot and
				// this derived view; otherwise the opaque tail discards the entire
				// sidecar and a configured foreign target receives native history.
				view, restored, restoreErr := service.RestoreNativeCheckpointPortableHistory(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, view)
				changed = len(indexes) > 0 || restored
				return view, restoreErr
			})
		}
		if err != nil {
			logger.LogWarn(c, "native checkpoint portable history unavailable: source binding did not resolve")
			return body, nil
		}
		if !changed {
			return body, nil
		}
		// A partial projection is not a portable history: CPA rejects any
		// remaining opaque field, including null/empty fields. Do not attach an
		// unusable sidecar to a native request that can still be sent unchanged.
		if !nativePortableInputIsReadable(portable) {
			if proof != nil {
				return body, errNativeReadableProof
			}
			return body, nil
		}
		keyID, key, err := nativePortableSigningKey()
		if err != nil {
			if proof != nil {
				return body, err
			}
			logger.LogWarn(c, "native checkpoint portable history unavailable: signing configuration unavailable")
			return body, nil
		}
		now := time.Now().Unix()
		claims := nativePortableClaims{Version: 1, KeyID: keyID, OwnerID: strconv.Itoa(admission.scope.OwnerUserID), SessionID: admission.scope.SessionID, Branch: admission.branch, Epoch: admission.epoch, SourceRevision: sourceSnapshot.Revision, SourceDigest: sourceSnapshot.SourceDigest, OriginalInputDigest: summaryCPADigest([]byte(input.Raw)), PortableInputDigest: summaryCPADigest(portable), Method: method, Path: path, IssuedAt: now, ExpiresAt: now + 60, IdentityNonce: headers.Get("X-Answer-Level-Nonce")}
		if proof != nil {
			claims.SourceRevision, claims.SourceDigest = proof.revision, proof.sourceDigest
		}
		canonical, err := common.Marshal(claims)
		if err != nil {
			return body, err
		}
		encoded := base64.RawURLEncoding.EncodeToString(canonical)
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write([]byte(nativePortableDomain + encoded))
		token := encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
		payload, err := common.Marshal(struct {
			Token string `json:"token"`
		}{token})
		if err == nil {
			payload, err = sjson.SetRawBytes(payload, "input", portable)
		}
		if err != nil {
			return body, err
		}
		out, err := sjson.SetRawBytes(body, nativePortableField, payload)
		if err == nil {
			c.Set(service.NativeHistoryRejectionExpectationKey, service.NewNativeHistoryRejectionExpectation(token, keyID, key, claims.ExpiresAt))
		}
		return out, err
	})
}

// Keep this check aligned with CPA nativehistory.hasOpaqueInput. The original
// request remains the authority; absence of a fully readable alternative does
// not permit deletion of unknown native history.
func nativePortableInputIsReadable(input []byte) bool {
	if !gjson.ValidBytes(input) {
		return false
	}
	items := gjson.ParseBytes(input)
	if !items.IsArray() {
		return false
	}
	for _, item := range items.Array() {
		if item.Get("type").String() == "compaction" || item.Get("encrypted_content").Exists() || item.Get("encrypted_reasoning").Exists() {
			return false
		}
	}
	return true
}
