package service

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/levelwire"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	"github.com/QuantumNous/new-api/pkg/requestbody"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const poolRecoveryAttemptedKey = "pool_runtime_recovery_attempted"

type poolRecoveryBody struct {
	io.Reader
	io.Closer
}

// RecoverUnstartedPoolOutbound prepares at most one resend for the two CPA
// pre-admission codes. Failures retain the original upstream response verbatim.
// The caller must stop its response pinger before this eligibility check.
func RecoverUnstartedPoolOutbound(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, resp *http.Response) *http.Request {
	if c == nil || info == nil || req == nil || req.URL == nil || req.GetBody == nil || resp == nil || resp.Body == nil ||
		c.GetBool(poolRecoveryAttemptedKey) || c.Writer.Written() || req.Context().Err() != nil || !IsPoolStageCandidateForRequest(c, info) ||
		(resp.StatusCode != http.StatusServiceUnavailable && resp.StatusCode != http.StatusConflict) ||
		resp.Header.Get("X-Aiopentool-Pool-Managed") != "" || resp.Header.Get(poolwire.ReceiptHeader) != "" {
		return nil
	}
	owner, ok := info.Billing.(*PoolStageBillingSettler)
	if !ok || info.ChannelMeta == nil || req.Header.Get("Authorization") == "" {
		return nil
	}
	base, err := url.Parse(info.ChannelBaseUrl)
	if err != nil || base.User != nil || req.URL.User != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") ||
		!strings.EqualFold(base.Host, req.URL.Host) || base.Scheme != req.URL.Scheme {
		return nil
	}
	if resp.Request != nil && (resp.Request.URL == nil || resp.Request.URL.String() != req.URL.String()) {
		return nil
	}
	keyID, key, configured := poolSigningConfig()
	if !configured {
		return nil
	}
	claims, err := poolwire.VerifyRequest(req.Header.Get(poolwire.RequestHeader), map[string][]byte{keyID: key}, time.Now())
	if err != nil || claims.Method != req.Method || claims.Path != req.URL.Path {
		return nil
	}
	originalBody := resp.Body
	raw, readErr := io.ReadAll(io.LimitReader(originalBody, (4<<10)+1))
	resp.Body = &poolRecoveryBody{Reader: io.MultiReader(bytes.NewReader(raw), originalBody), Closer: originalBody}
	if readErr != nil || len(raw) > 4<<10 {
		return nil
	}
	var rejected struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if common.DecodeJsonStrict(raw, &rejected) != nil || !((resp.StatusCode == 503 && rejected.Error.Code == "pool_runtime_unavailable") ||
		(resp.StatusCode == 409 && rejected.Error.Code == "pool_runtime_revision_changed")) {
		return nil
	}
	owner.mu.Lock()
	defer owner.mu.Unlock()
	expected := owner.request
	if !owner.registered || owner.confirmed || claims.RequestID != expected.RequestID || claims.RequestDigest != expected.RequestDigest ||
		claims.OriginalDigest != expected.OriginalDigest || claims.PlanRevision != expected.PlanRevision || claims.Nonce != expected.RequestNonce ||
		claims.ExpiresAt != expected.ExpiresAt || string(claims.RequestedPool) != expected.RequestedPool || claims.RequestedProvider != expected.RequestedProvider ||
		claims.RequestedModel != expected.RequestedModel || claims.AllowCrossPool != expected.AllowCrossPool {
		return nil
	}
	var authorization poolRequestAuthorization
	if common.DecodeJsonStrict([]byte(expected.AuthorizationJSON), &authorization) != nil ||
		(claims.ExactTarget == nil) != (authorization.ExactTarget == nil) ||
		claims.ExactTarget != nil && *claims.ExactTarget != *authorization.ExactTarget {
		return nil
	}
	if authorization.ExactTarget != nil {
		// Purpose-scoped assistant authority is pinned to its original signed
		// manifest. Do not refresh/rebind/resend it under a different control
		// revision, including after a purpose target changes or is revoked.
		// A fresh authenticated request must obtain fresh purpose authority.
		return nil
	}
	body, err := req.GetBody()
	if err != nil {
		return nil
	}
	digest, err := requestbody.Digest(body, PoolOutboundBodyLimit(req))
	_ = body.Close()
	if err != nil || digest != expected.RequestDigest {
		return nil
	}
	// CPA consumes the routing identity nonce before pool admission. Reusing
	// that transport assertion after a pre-admission rejection is a replay.
	// Verify the old identity before refreshing it; preserve all business
	// identity fields and the independent durable pool request nonce.
	var identityKey []byte
	if req.Header.Get(levelwire.SignatureHeader) != "" {
		identityKey, err = levelwire.LoadKey()
		if err != nil || levelwire.Verify(req.Header, identityKey, time.Now()) != nil {
			return nil
		}
		if method := req.Header.Get("X-Answer-Level-Method"); method != "" &&
			(method != req.Method || req.Header.Get("X-Answer-Level-Path") != req.URL.EscapedPath()) {
			return nil
		}
		if req.Header.Get(levelwire.ProtocolHeader) != "" && levelwire.VerifyRequestDigest(req, digest) != nil {
			return nil
		}
	}
	// The refresh worker can replace the global manifest while this request
	// awaits CPA's pre-admission rejection. Compare the new signed entry with
	// this owner's actual admission snapshot, never a newer global baseline.
	previous := owner.admissionManifest
	lookup := func(snapshot *poolManifestSnapshot) (poolwire.ManifestEntry, bool) {
		if claims.RequestedModel == dedicatedImageRoute && claims.ExactTarget != nil &&
			claims.ExactTarget.ProviderID == dedicatedImageProvider && claims.ExactTarget.UpstreamModel == dedicatedImageUpstream {
			return dedicatedImageEntry(snapshot)
		}
		return poolManifestEntryForModel(snapshot, expected.RequestedModel)
	}
	entry, found := lookup(previous)
	if !found || previous.manifest.RuntimeRevision != expected.PlanRevision || string(entry.Pool) != expected.RequestedPool || entry.Provider != expected.RequestedProvider {
		return nil
	}
	c.Set(poolRecoveryAttemptedKey, true)
	if RefreshPoolRuntimeManifest(req.Context()) != nil {
		return nil
	}
	next := poolManifest.Load()
	updatedEntry, found := lookup(next)
	allowSameRevision := resp.StatusCode == 503 && rejected.Error.Code == "pool_runtime_unavailable"
	if !found || next == nil || !next.manifest.Ready || next.manifest.ExpiresAt <= time.Now().Unix() || updatedEntry != entry ||
		(next.manifest.RuntimeRevision == expected.PlanRevision && !allowSameRevision) ||
		(strings.HasPrefix(req.URL.Path, "/v1/server-assistant/") && !next.manifest.AssistantEnvelope) {
		return nil
	}
	claims.PlanRevision, claims.IssuedAt = next.manifest.RuntimeRevision, time.Now().Unix()
	assertion, err := poolwire.SignRequest(claims, key)
	if err != nil || c.Writer.Written() || req.Context().Err() != nil {
		return nil
	}
	retry := req.Clone(req.Context())
	if len(identityKey) > 0 && levelwire.Sign(retry.Header, identityKey, time.Now()) != nil {
		return nil
	}
	// Make the old replay factory available to the optional channel-owned
	// transport refresh. A native history sidecar may carry the pre-refresh
	// identity nonce and must be rebuilt before this retry is admitted.
	retry.GetBody = req.GetBody
	if err = RefreshPoolRecoveryTransport(retry); err != nil {
		return nil
	}
	updated, err := model.RebindUnstartedPoolStageRequest(req.Context(), expected, claims.PlanRevision, allowSameRevision)
	if err != nil {
		return nil
	}
	owner.request = updated
	owner.admissionManifest = next
	info.PoolPlanRevision = updated.PlanRevision
	retryBody, err := retry.GetBody()
	if err != nil {
		return nil
	}
	retry.Body = retryBody
	retry.Header.Set(poolwire.RequestHeader, assertion)
	return retry
}
