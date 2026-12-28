package relay

import (
	"bytes"
	"io"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/requestbody"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const nativeEnvelopeReadableKey = "codexpp_native_envelope_readable"
const nativeEnvelopeStreamKey = "codexpp_native_envelope_stream"

// The envelope has two independently owned inputs. Its raw part retains the
// native provider history. This callback prepares only the ordinary part for
// configured foreign destinations, before the existing whole-wire pool MAC.
// It does not repurpose an ordinary-path portable token for a different URL.
func bindNativeEnvelopeReadableRequest(c *gin.Context, a *contextSummaryAdmission) {
	if c == nil {
		return
	}
	delete(c.Keys, nativeEnvelopeReadableKey)
	delete(c.Keys, nativeEnvelopeStreamKey)
	if !service.NativeCheckpointCaptureEnabled() || c.Request == nil || a == nil {
		return
	}
	if a.store != nil && a.cipher != nil && a.epoch > 0 {
		c.Set(nativeEnvelopeStreamKey, func(open requestbody.Open, size int64, h http.Header, method, path string) (io.ReadCloser, int64, error) {
			if method != http.MethodPost || path != "/v1/server-assistant/responses" || h.Get("X-Answer-User-ID") != strconv.Itoa(a.scope.OwnerUserID) || h.Get("Session_id") != a.scope.SessionID || h.Get("X-Answer-Level-Nonce") == "" || a.branch != contextSummaryBranch {
				return nil, 0, nil
			}
			view, err := requestbody.ReadHistoryView(c.Request.Context(), open, size)
			if err != nil {
				return nil, 0, nil
			}
			// Large-input admission captures only bounded completion outputs. Read
			// the matching recovery snapshot lazily, without retaining full input
			// or granting the collector permission to publish a new snapshot.
			snapshot, err := a.store.Current(c.Request.Context(), a.scope, a.branch)
			if err != nil || snapshot.LifecycleEpoch != a.epoch {
				return nil, 0, nil
			}
			local := *a
			local.snapshot = snapshot
			out, err := nativeEnvelopeReadableView(c, &local, view.JSON, h, method, path)
			if err != nil || bytes.Equal(out, view.JSON) {
				return nil, 0, nil
			}
			// Local output references are never signed, logged, or dispatched.
			// Each unchanged receipt is reattached from the original body first.
			reader, length, err := view.Expand(out)
			if err != nil {
				return nil, 0, nil
			}
			return reader, length, nil
		})
	}
	if a.snapshot == nil {
		return
	}
	c.Set(nativeEnvelopeReadableKey, func(body []byte, h http.Header, method, path string) ([]byte, error) {
		return nativeEnvelopeReadableView(c, a, body, h, method, path)
	})
}

func nativeEnvelopeReadableView(c *gin.Context, a *contextSummaryAdmission, body []byte, h http.Header, method, path string) ([]byte, error) {
	if method != http.MethodPost || path != "/v1/server-assistant/responses" || h.Get("X-Answer-User-ID") != strconv.Itoa(a.scope.OwnerUserID) || h.Get("Session_id") != a.scope.SessionID || h.Get("X-Answer-Level-Nonce") == "" || a.epoch != a.snapshot.LifecycleEpoch || a.branch != contextSummaryBranch {
		return body, nil
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() || len(input.Raw) > 2<<20 || nativePortableInputIsReadable([]byte(input.Raw)) || common.ValidateJSONNoDuplicateObjectKeys(body) != nil || gjson.GetBytes(body, nativePortableField).Exists() || gjson.GetBytes(body, nativeGapField).Exists() {
		return body, nil
	}
	readable, err := withCurrentHistorySnapshot(c, a, func(snapshot *model.ContextSummarySnapshot) ([]byte, error) {
		view, indexes, e := service.ProjectContextSummaryHistoryWithLineage(c.Request.Context(), a.store, a.cipher, a.scope, a.branch, snapshot, []byte(input.Raw), a.lineage)
		if e != nil {
			return nil, e
		}
		if len(indexes) == 0 || !nativePortableInputIsReadable(view) {
			var restored bool
			view, restored, e = service.RestoreNativeCheckpointPortableHistory(c.Request.Context(), a.store, a.cipher, a.scope, a.branch, snapshot, view)
			if e != nil {
				return nil, e
			}
			if !restored && len(indexes) == 0 {
				return nil, nil
			}
		}
		if len(view) > 2<<20 || !nativePortableInputIsReadable(view) {
			return nil, nil
		}
		current, e := a.store.Metadata(c.Request.Context(), a.scope, a.branch)
		if e != nil {
			return nil, e
		}
		if current.ID != snapshot.ID || current.ScopeKey != snapshot.ScopeKey || current.BranchKey != snapshot.BranchKey || current.LifecycleEpoch != snapshot.LifecycleEpoch || current.Revision != snapshot.Revision || current.SourceDigest != snapshot.SourceDigest {
			return nil, model.ErrContextSummaryConflict
		}
		return view, nil
	})
	// This supplemental view grants no partial omission and cannot block the
	// unchanged native request on a source miss, timeout or concurrent update.
	if err != nil || len(readable) == 0 {
		return body, nil
	}
	out, err := sjson.SetRawBytes(body, "input", readable)
	if err != nil {
		return body, nil
	}
	// A readable replacement must not reactivate a provider's old opaque prefix.
	for _, field := range []string{"previous_response_id", "conversation"} {
		out, err = sjson.DeleteBytes(out, field)
		if err != nil {
			return body, nil
		}
	}
	return out, nil
}
