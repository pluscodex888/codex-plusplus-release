package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	"github.com/QuantumNous/new-api/pkg/requestbody"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const poolOriginalDigestKey = "pool_stage_original_digest"

var ErrPoolStageNotReady = errors.New("pool_stage_not_ready")

type poolManifestSnapshot struct {
	manifest     poolwire.Manifest
	entries      map[string]poolwire.ManifestEntry
	known        map[string]bool
	capacity     *poolwire.ModelCapacityProjection
	claudeTypes  *poolwire.ClaudeProviderTypes
	sourceOrigin string
}

// poolManifestEntryKey keeps signed proof provenance exact. The same
// canonical model may be served by more than one virtual provider; indexing
// only by model would either reject a valid manifest or let one provider's
// billing proof authorize another provider's stage.
func poolManifestEntryKey(entry poolwire.ManifestEntry) string {
	return string(entry.Pool) + "\x00" + entry.Provider + "\x00" + entry.Model
}

// Admission selects the configured public route, never a physical billing
// proof with an overlapping upstream name. CPA's existing plan chooses its
// primary/backup order; this function does not rank owned and virtual pools.
// Legacy manifests retain their strict unique-entry behavior.
func poolManifestEntryForModel(snapshot *poolManifestSnapshot, modelName string) (poolwire.ManifestEntry, bool) {
	if snapshot == nil || strings.TrimSpace(modelName) == "" {
		return poolwire.ManifestEntry{}, false
	}
	var found poolwire.ManifestEntry
	matched := false
	if snapshot.manifest.AdmissionRoutes != nil {
		for _, entry := range snapshot.manifest.AdmissionRoutes {
			if entry.Model != modelName {
				continue
			}
			if matched {
				return poolwire.ManifestEntry{}, false
			}
			found, matched = entry, true
		}
		return found, matched
	}
	for _, entry := range snapshot.entries {
		if entry.Model != modelName {
			continue
		}
		if matched {
			return poolwire.ManifestEntry{}, false
		}
		found, matched = entry, true
	}
	return found, matched
}

var poolManifest atomic.Pointer[poolManifestSnapshot]
var poolManifestWorker sync.Once
var poolAdmissionRefreshMu sync.Mutex
var poolAdmissionRefreshAt time.Time

// refreshPoolManifestForAdmission closes the startup race where the first
// signed pool request arrives before the background manifest worker has
// published a ready snapshot. It is deliberately bounded and rate-limited:
// a failed management refresh keeps admission fail-closed and never turns
// ordinary requests into an unbounded network wait.
func refreshPoolManifestForAdmission(ctx context.Context) {
	// Other admissions must not queue behind management I/O. They retain the
	// current fail-closed result and can observe the refreshed snapshot later.
	if !poolAdmissionRefreshMu.TryLock() {
		return
	}
	defer poolAdmissionRefreshMu.Unlock()
	if time.Since(poolAdmissionRefreshAt) < 5*time.Second {
		return
	}
	poolAdmissionRefreshAt = time.Now()
	refreshCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_ = RefreshPoolRuntimeManifest(refreshCtx)
}

func poolSigningConfig() (string, []byte, bool) {
	key := []byte(os.Getenv("POOL_ROUTING_STAGE_KEY"))
	id := strings.TrimSpace(os.Getenv("POOL_ROUTING_STAGE_KEY_ID"))
	if id == "" {
		id = "pool-v1"
	}
	return id, key, len(key) >= 32
}

// RefreshPoolRuntimeManifest performs bounded management I/O outside the relay
// path. A failure keeps the old snapshot only until its original expiry.
func RefreshPoolRuntimeManifest(ctx context.Context) error {
	id, key, ok := poolSigningConfig()
	if !ok {
		return ErrPoolStageNotReady
	}
	endpoint := strings.TrimSpace(os.Getenv("POOL_ROUTING_MANIFEST_URL"))
	secret := os.Getenv("POOL_ROUTING_MANIFEST_KEY")
	parsed, err := url.Parse(endpoint)
	if err != nil || secret == "" || parsed.User != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return ErrPoolStageNotReady
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ErrPoolStageNotReady
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set(poolwire.ManifestExtensionsHeader, poolwire.ManifestModelCapacityV1)
	req.Header.Set(poolwire.ManifestAdmissionRoutesHeader, poolwire.ManifestAdmissionRoutesV1)
	req.Header.Set(poolwire.ManifestClaudeProviderTypesHeader, poolwire.ManifestClaudeProviderTypesV1)
	if os.Getenv("CONTEXT_SUMMARY_CLIENT_NATIVE_CANDIDATES_V2_ENABLED") == "true" {
		req.Header.Set(poolwire.ManifestNativeCandidatesHeader, poolwire.ManifestNativeCandidatesV2)
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return ErrPoolStageNotReady
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ErrPoolStageNotReady
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return ErrPoolStageNotReady
	}
	var envelope struct {
		Assertion string `json:"assertion"`
	}
	if common.DecodeJsonStrict(raw, &envelope) != nil {
		return ErrPoolStageNotReady
	}
	manifest, err := poolwire.VerifyManifest(envelope.Assertion, map[string][]byte{id: key}, time.Now())
	if err != nil {
		return ErrPoolStageNotReady
	}
	entries := make(map[string]poolwire.ManifestEntry, len(manifest.Entries))
	for _, entry := range manifest.Entries {
		key := poolManifestEntryKey(entry)
		if _, exists := entries[key]; exists {
			return ErrPoolStageNotReady
		}
		entries[key] = entry
	}
	known := make(map[string]bool, len(entries))
	if previous := poolManifest.Load(); previous != nil {
		for name := range previous.known {
			known[name] = true
		}
	}
	if manifest.Ready {
		remember := make([]string, 0, len(entries))
		for _, entry := range entries {
			known[entry.Model] = true
			remember = append(remember, entry.Model)
		}
		for _, entry := range manifest.AdmissionRoutes {
			known[entry.Model] = true
			remember = append(remember, entry.Model)
		}
		if os.Getenv("POOL_ROUTING_EXECUTION_ENABLED") == "true" {
			if err := model.RememberPoolManagedModels(poolChannelIDs(), remember); err != nil {
				return ErrPoolStageNotReady
			}
		}
	}
	// This optional directory is advisory protocol metadata. A legacy or malformed
	// extension must not invalidate the existing authenticated routing manifest.
	claudeTypes, _ := poolwire.ParseClaudeProviderTypes(manifest.ClaudeProviderTypes, manifest.RuntimeRevision)
	poolManifest.Store(&poolManifestSnapshot{manifest: manifest, entries: entries, known: known, capacity: poolManifestCapacity(manifest), claudeTypes: claudeTypes, sourceOrigin: clientPoolNativeOrigin(parsed)})
	return nil
}

// A direct-only installation needs the authenticated protocol directory but
// does not acquire pool execution or accounting permission by reading it.
// Incomplete legacy configuration must not start a new network worker.
func poolManifestMetadataConfigured() bool {
	if _, _, ok := poolSigningConfig(); !ok || len(poolChannelIDs()) == 0 || os.Getenv("POOL_ROUTING_MANIFEST_KEY") == "" {
		return false
	}
	endpoint, err := url.Parse(strings.TrimSpace(os.Getenv("POOL_ROUTING_MANIFEST_URL")))
	return err == nil && clientPoolNativeOrigin(endpoint) != ""
}

// StartPoolRuntimeManifestRefresh has a fixed interval and a 5 s query bound.
// Metadata refresh never grants model dispatch and never holds a scheduler lock.
func StartPoolRuntimeManifestRefresh(ctx context.Context) {
	poolEnabled := os.Getenv("POOL_ROUTING_EXECUTION_ENABLED") == "true"
	if !poolEnabled && !poolManifestMetadataConfigured() {
		return
	}
	poolManifestWorker.Do(func() {
		// Restore the fence synchronously before any new relay can enter. An
		// unavailable database leaves the whole configured channel fail-closed.
		if poolEnabled {
			if rows, err := model.LoadPoolManagedModels(poolChannelIDs()); err == nil {
				known := make(map[string]bool, len(rows))
				for _, row := range rows {
					known[row.Model] = true
				}
				poolManifest.Store(&poolManifestSnapshot{entries: map[string]poolwire.ManifestEntry{}, known: known})
			}
		}
		// The persisted model fence above only identifies models that were
		// managed before a restart; it does not prove that the current signed
		// manifest is ready.  Refresh once, synchronously and with the existing
		// five-second bound, so the first request cannot race the background
		// refresh and receive a spurious pool_stage_disabled response.  A failed
		// refresh deliberately leaves the fence closed and the normal admission
		// path still fails closed.
		_ = RefreshPoolRuntimeManifest(ctx)
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					_ = RefreshPoolRuntimeManifest(ctx)
					if os.Getenv("POOL_ROUTING_EXECUTION_ENABLED") != "true" {
						continue
					}
					if _, err := ReconcilePoolStageReceipts(time.Now(), 64); err != nil {
						common.SysLog("pool receipt reconciliation pending: " + err.Error())
					}
					if _, err := model.ReconcilePoolFallbackLogs(64); err != nil {
						common.SysLog("pool fallback usage log pending: " + err.Error())
					}
				}
			}
		}()
	})
}

func poolChannelAllowed(id int) bool {
	for _, candidate := range poolChannelIDs() {
		if candidate == id {
			return true
		}
	}
	return false
}

// poolRelayChannelID fails closed when a RelayInfo is constructed before the
// channel metadata middleware has run. RelayInfo embeds *ChannelMeta, so a
// direct field read would otherwise panic on an ordinary or malformed request.
// This guard is intentionally allocation-free and stays on the read-only
// candidate path.
func poolRelayChannelID(info *relaycommon.RelayInfo) int {
	if info == nil || info.ChannelMeta == nil {
		return 0
	}
	return info.ChannelId
}

func poolChannelIDs() []int {
	ids := make([]int, 0)
	for _, raw := range strings.Split(os.Getenv("POOL_ROUTING_CHANNEL_IDS"), ",") {
		if candidate, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && candidate > 0 {
			ids = append(ids, candidate)
		}
	}
	return ids
}

// IsPoolStageCandidate includes last-known controlled entries. Expired control
// must fail closed rather than re-enter an unrelated legacy billing/fallback.
func IsPoolStageCandidate(info *relaycommon.RelayInfo) bool {
	return poolStageCandidate(info, poolRelayChannelID(info))
}

// Admission runs before the adaptor initializes ChannelMeta. Use the channel
// selected by authenticated middleware without eagerly initializing metadata:
// getChannel relies on nil metadata to preserve the selected first attempt.
func IsPoolStageCandidateForRequest(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if d := poolImageDelegationFor(c, info); d != nil {
		if d.TargetModel == poolwire.DedicatedImageModel {
			return os.Getenv("POOL_ROUTING_EXECUTION_ENABLED") == "true" && poolChannelAllowed(poolAdmissionChannelID(c, info))
		}
		copy := *info
		copy.OriginModelName = d.TargetModel
		return poolStageCandidate(&copy, poolAdmissionChannelID(c, info))
	}
	if isPoolNativeCompact(info) && c != nil && c.GetBool("context_compaction_request") && !c.GetBool(PoolClientNativeCompactRequestKey) {
		// A negotiated platform summary has its own transaction owner. The
		// native endpoint fix must not add an outer pool settlement to it.
		return false
	}
	if c != nil && c.Request != nil && info != nil && os.Getenv("POOL_ROUTING_EXECUTION_ENABLED") == "true" &&
		poolChannelAllowed(poolAdmissionChannelID(c, info)) && TeamAssistantOfficialGLM(c.Request.Context(), info.OriginModelName) {
		// A controlled assistant cannot silently become an unsigned legacy
		// request when a fresh manifest has lost its model/purpose entry.
		return true
	}
	return poolStageCandidate(info, poolAdmissionChannelID(c, info))
}

// The compact derivative is an internal channel selector, not a new pool
// model. Resolve it only for the exact native compact operation; an ordinary
// request bearing the same suffix must retain its exact model identity.
func isPoolNativeCompact(info *relaycommon.RelayInfo) bool {
	if info == nil || info.RelayMode != relayconstant.RelayModeResponsesCompact || !strings.HasSuffix(info.OriginModelName, ratio_setting.CompactModelSuffix) {
		return false
	}
	path, err := url.ParseRequestURI(info.RequestURLPath)
	if err != nil || path.Path != "/v1/responses/compact" {
		return false
	}
	base := strings.TrimSuffix(info.OriginModelName, ratio_setting.CompactModelSuffix)
	return base != "" && !contextcompact.SupportsModel(base)
}

func poolAdmissionModel(info *relaycommon.RelayInfo) string {
	if isPoolNativeCompact(info) {
		return strings.TrimSuffix(info.OriginModelName, ratio_setting.CompactModelSuffix)
	}
	return info.OriginModelName
}

func poolAdmissionChannelID(c *gin.Context, info *relaycommon.RelayInfo) int {
	if info == nil {
		return 0
	}
	if info.ChannelMeta != nil || c == nil {
		return poolRelayChannelID(info)
	}
	return common.GetContextKeyInt(c, constant.ContextKeyChannelId)
}

func poolStageCandidate(info *relaycommon.RelayInfo, channelID int) bool {
	if info == nil || os.Getenv("POOL_ROUTING_EXECUTION_ENABLED") != "true" || !poolChannelAllowed(channelID) {
		return false
	}
	snapshot := poolManifest.Load()
	if snapshot == nil {
		return true
	}
	name := poolAdmissionModel(info)
	_, exists := snapshot.entries[name]
	return exists || snapshot.known[name]
}

// CapturePoolOriginalRequest must run before history/model adapters alter the
// body. It is a no-op while the feature is disabled and stores only SHA-256.
func CapturePoolOriginalRequest(c *gin.Context, requests ...dto.Request) error {
	info := &relaycommon.RelayInfo{
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: c.GetInt("channel_id")},
		OriginModelName: common.GetContextKeyString(c, constant.ContextKeyOriginalModel),
		RelayMode:       relayconstant.Path2RelayMode(c.Request.URL.Path), RequestURLPath: c.Request.URL.String(),
	}
	if os.Getenv("POOL_ROUTING_EXECUTION_ENABLED") == "true" && poolChannelAllowed(info.ChannelId) && len(requests) == 1 {
		capturePoolImageDelegation(c, info.OriginModelName, requests[0])
	}
	if !IsPoolStageCandidateForRequest(c, info) {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return err
	}
	open, err := requestbody.Factory(storage)
	if err != nil {
		return err
	}
	body, err := open()
	if err != nil {
		return err
	}
	defer body.Close()
	digest, err := requestbody.Digest(body, requestbody.MaxPartBytes)
	if err != nil {
		return err
	}
	c.Set(poolOriginalDigestKey, digest)
	return nil
}

type poolRequestAuthorization struct {
	SessionKey         string                    `json:"session_key,omitempty"`
	SessionFallback    *poolwire.SessionFallback `json:"session_fallback,omitempty"`
	ImageDelegation    *poolImageDelegation      `json:"image_delegation,omitempty"`
	IsStream           bool                      `json:"is_stream"`
	TokenName          string                    `json:"token_name"`
	PromptTokens       int                       `json:"prompt_tokens"`
	MaxTokens          int                       `json:"max_tokens"`
	ReasoningEffort    string                    `json:"reasoning_effort"`
	OwnedGroupRatio    types.GroupRatioInfo      `json:"owned_group_ratio"`
	OwnedUsingGroup    string                    `json:"owned_using_group"`
	ChannelID          int                       `json:"channel_id"`
	TimedPool          bool                      `json:"timed_pool"`
	ModelLimitsEnabled bool                      `json:"model_limits_enabled"`
	AllowedModels      map[string]bool           `json:"allowed_models,omitempty"`
	ExactTarget        *poolwire.ExactTarget     `json:"exact_target,omitempty"`
}

// Only an authenticated, server-created assistant context can select a purpose
// target. Public provider hints and ordinary pool requests have no such right.
func poolAssistantExactTarget(c *gin.Context, info *relaycommon.RelayInfo, snapshot *poolManifestSnapshot) (*poolwire.ExactTarget, error) {
	if c == nil || c.Request == nil || info == nil || !TeamAssistantOfficialGLM(c.Request.Context(), info.OriginModelName) {
		return nil, nil
	}
	var found *poolwire.ExactTarget
	for _, target := range snapshot.manifest.PurposeTargets {
		if target.Purpose != poolwire.PurposeTeamAssistantOfficial || target.Model != info.OriginModelName {
			continue
		}
		if found != nil || strings.TrimSpace(target.ProviderID) == "" || strings.TrimSpace(target.UpstreamModel) == "" {
			return nil, ErrPoolStageNotReady
		}
		found = &poolwire.ExactTarget{ProviderID: target.ProviderID, UpstreamModel: target.UpstreamModel}
	}
	if found == nil {
		return nil, ErrPoolStageNotReady
	}
	return found, nil
}

// BeginPoolStageRelay is called after ordinary auth/token/prompt validation and
// token estimation, but before the first legacy reserve. Only an exact model in
// a fresh, signed, ready manifest on a configured CPA channel can opt in.
func BeginPoolStageRelay(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta, ownedRatio types.GroupRatioInfo) (bool, error) {
	channelID := poolAdmissionChannelID(c, info)
	if os.Getenv("POOL_ROUTING_EXECUTION_ENABLED") != "true" || info == nil || !poolChannelAllowed(channelID) {
		return false, nil
	}
	snapshot := poolManifest.Load()
	if snapshot == nil || !snapshot.manifest.Ready || snapshot.manifest.ExpiresAt <= time.Now().Unix() {
		requestCtx := context.Background()
		if c != nil && c.Request != nil {
			requestCtx = c.Request.Context()
		}
		refreshPoolManifestForAdmission(requestCtx)
		snapshot = poolManifest.Load()
	}
	if snapshot == nil {
		return false, ErrPoolStageNotReady
	}
	nativeCompact := isPoolNativeCompact(info)
	if nativeCompact && c.GetBool("context_compaction_request") && !c.GetBool(PoolClientNativeCompactRequestKey) {
		return false, nil
	}
	name := poolRequestAdmissionModel(c, info)
	delegation := poolImageDelegationFor(c, info)
	dedicated := delegation != nil && delegation.TargetModel == poolwire.DedicatedImageModel
	entry, matched := poolManifestEntryForModel(snapshot, name)
	if dedicated {
		entry, matched = dedicatedImageEntry(snapshot)
		if !matched {
			return false, ErrPoolStageNotReady
		}
	}
	if !matched && !snapshot.known[name] {
		if c != nil && c.Request != nil && TeamAssistantOfficialGLM(c.Request.Context(), name) {
			return false, ErrPoolStageNotReady
		}
		return false, nil
	}
	if !matched || !snapshot.manifest.Ready || snapshot.manifest.ExpiresAt <= time.Now().Unix() {
		return false, ErrPoolStageNotReady
	}
	exactTarget, targetErr := poolAssistantExactTarget(c, info, snapshot)
	if dedicated {
		exactTarget = &poolwire.ExactTarget{ProviderID: dedicatedImageProvider, UpstreamModel: dedicatedImageUpstream}
	}
	if targetErr != nil || exactTarget != nil && entry.Pool != poolwire.Virtual {
		return false, ErrPoolStageNotReady
	}
	if info.Billing != nil || info.IsPlayground || meta == nil {
		return false, ErrPoolStageNotReady
	}
	if entry.Pool == poolwire.Virtual && (info.TimedPoolGrant != "" || info.IsChannelTest) {
		return false, ErrPoolStageNotReady
	}
	if c.Request.URL.Path != "/v1/chat/completions" && c.Request.URL.Path != "/v1/responses" && !(dedicated && isImageDelegationPath(c.Request.URL.Path, delegation.SourceModel)) && !(nativeCompact && c.Request.URL.Path == "/v1/responses/compact") && !clientCommonOnlyPoolAdmission(c, info) {
		return false, ErrPoolStageNotReady
	}
	if meta.ImagePriceRatio != 0 || info.AudioUsage {
		return false, ErrPoolStageNotReady
	}
	// Vision input is already part of promptTokens and the signed input-token
	// usage. It does not add an image-generation pricing dimension. Preserve
	// the image and its estimate, while keeping unsupported media fail-closed.
	for _, file := range meta.Files {
		if file == nil || file.FileType != types.FileTypeImage {
			return false, ErrPoolStageNotReady
		}
	}
	if promptTokens < 0 || meta.MaxTokens < 0 {
		return false, ErrPoolStageNotReady
	}
	original := c.GetString(poolOriginalDigestKey)
	if len(original) != 64 {
		return false, ErrPoolStageNotReady
	}
	nonce := make([]byte, 24)
	if _, err := rand.Read(nonce); err != nil {
		return false, err
	}
	authorization := poolRequestAuthorization{IsStream: info.IsStream, TokenName: c.GetString("token_name"), PromptTokens: promptTokens, MaxTokens: meta.MaxTokens, ReasoningEffort: info.ReasoningEffort, OwnedGroupRatio: ownedRatio, OwnedUsingGroup: info.UsingGroup, ChannelID: channelID, TimedPool: info.TimedPoolGrant != ""}
	if delegation != nil {
		frozen := *delegation
		frozen.BillingModel = entry.BillingModel
		if dedicated {
			frozen.BillingModel = delegation.TargetModel
		} else if frozen.BillingModel == "" {
			frozen.BillingModel = entry.Model
		}
		authorization.ImageDelegation = &frozen
	}
	authorization.ExactTarget = exactTarget
	authorization.ModelLimitsEnabled = common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled)
	if authorization.ModelLimitsEnabled {
		rawLimits, _ := c.Get(string(constant.ContextKeyTokenModelLimit))
		limits, ok := rawLimits.(map[string]bool)
		allowed := limits[entry.Model]
		if d := authorization.ImageDelegation; d != nil {
			allowed = poolStageModelsAllowed(limits, authorization, entry.Model, d.BillingModel)
		}
		if !ok || !allowed {
			if dedicated {
				return false, ErrPoolImagePermission
			}
			return false, ErrPoolStageNotReady
		}
		authorization.AllowedModels = make(map[string]bool, len(limits))
		for name, allowed := range limits {
			authorization.AllowedModels[name] = allowed
		}
	}
	preference := common.NormalizeBillingPreference(info.UserSetting.BillingPreference)
	allowFallback := info.UserSetting.SmartSchedulingEnabled() && operation_setting.GetSmartSchedulingSetting().Enabled
	if decision, exists := c.Get("smart_scheduling_allowed"); exists {
		allowed, _ := decision.(bool)
		allowFallback = allowFallback && allowed
	}
	switch strings.ToLower(strings.TrimSpace(c.GetHeader("X-CodexPP-Smart-Scheduling"))) {
	case "0", "false", "off", "disabled":
		allowFallback = false
	}
	if exactTarget != nil {
		allowFallback = false
	}
	request := model.PoolStageRequest{RequestID: info.RequestId, OriginalDigest: original, RequestNonce: hex.EncodeToString(nonce), PlanRevision: snapshot.manifest.RuntimeRevision,
		RequestedPool: string(entry.Pool), RequestedProvider: entry.Provider, RequestedModel: entry.Model, UserID: info.UserId, TokenID: info.TokenId,
		AllowCrossPool: allowFallback && info.TimedPoolGrant == "" && !info.IsChannelTest, BillingPreference: preference, ExpiresAt: time.Now().Add(5 * time.Minute).Unix()}
	authorization.SessionKey = info.SmartSchedulingSessionID
	if key := poolSessionFallbackKey(request, authorization.SessionKey); key != "" {
		state := poolSessionFallbackState(key, nil, time.Now().Unix())
		authorization.SessionFallback = &state
	}
	raw, err := common.Marshal(authorization)
	if err != nil {
		return false, err
	}
	request.AuthorizationJSON = string(raw)
	info.Billing = &PoolStageBillingSettler{request: request, info: info, admissionManifest: snapshot}
	// Keep the original public identity available to the usage log even when
	// CPA later selects a different physical stage. Do not set
	// SmartSchedulingActive: pool fallback has its own one-shot execution
	// contract and must not enable the legacy response replay path.
	info.PoolRoutingActive = true
	info.PoolAssistantEnvelope = snapshot.manifest.AssistantEnvelope
	info.PoolRequestedPool = request.RequestedPool
	info.PoolRequestedProvider = request.RequestedProvider
	info.PoolRequestedModel = request.RequestedModel
	info.PoolPlanRevision = request.PlanRevision
	info.PoolStageIndex = -1
	info.ForcePreConsume = true
	info.SynchronousTokenBilling = true
	return true, nil
}

func IsPoolStageRelay(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	_, ok := info.Billing.(*PoolStageBillingSettler)
	return ok
}

// PreparePoolOutbound is called on the original relay goroutine, before CPA I/O.
// No untrusted client header survives. The actual wire bytes must be repeatable.
func PreparePoolOutbound(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request) error {
	req.Header.Del(poolwire.RequestHeader)
	req.Header.Del(poolwire.ReceiptHeader)
	owner, ok := info.Billing.(*PoolStageBillingSettler)
	if !ok {
		return nil
	}
	if req.GetBody == nil {
		return errors.New("pool_stage_outbound_body_not_repeatable")
	}
	body, err := req.GetBody()
	if err != nil {
		return err
	}
	defer body.Close()
	digest, err := requestbody.Inspect(req, body, requestbody.MaxPartBytes, func(part io.Reader) error {
		payload, err := io.ReadAll(part)
		if err != nil {
			return err
		}
		var authorization poolRequestAuthorization
		if owner.request.AuthorizationJSON != "" && common.DecodeJsonStrict([]byte(owner.request.AuthorizationJSON), &authorization) != nil {
			return ErrPoolStageNotReady
		}
		if d := authorization.ImageDelegation; d != nil {
			target := poolwire.ClaudeImageDelegationTarget(d.SourceModel, payload)
			if d.TargetModel == poolwire.DedicatedImageModel && isImageDelegationPath(req.URL.Path, d.SourceModel) &&
				gjson.GetBytes(payload, "model").String() == d.SourceModel {
				target = poolwire.ExplicitImageDelegationTarget(d.SourceModel, req.URL.Path, payload)
			}
			if target == "" || target != d.TargetModel || d.admissionModel() != owner.request.RequestedModel {
				return model.ErrPoolStageConflict
			}
			if d.TargetModel == poolwire.DedicatedImageModel {
				return validatePoolRequestDimensions(payload, true)
			}
		}
		return validatePoolTextRequest(payload)
	})
	if err != nil {
		return err
	}
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if hasLocalContextSummaryCompletion(owner) {
		return errPoolLocalReuseClosed
	}
	if owner.registered && owner.request.RequestDigest != digest {
		return model.ErrPoolStageConflict
	}
	owner.request.RequestDigest = digest
	if err = model.RegisterPoolStageRequest(owner.request); err != nil {
		return err
	}
	owner.registered = true
	keyID, key, configured := poolSigningConfig()
	if !configured {
		return ErrPoolStageNotReady
	}
	claims := poolwire.RequestClaims{SessionKey: info.SmartSchedulingSessionID, Version: 1, KeyID: keyID, RequestID: owner.request.RequestID, RequestDigest: digest, OriginalDigest: owner.request.OriginalDigest,
		PlanRevision: owner.request.PlanRevision, RequestedPool: poolwire.Pool(owner.request.RequestedPool), RequestedProvider: owner.request.RequestedProvider,
		RequestedModel: owner.request.RequestedModel, AllowCrossPool: owner.request.AllowCrossPool, Method: req.Method, Path: req.URL.Path, Nonce: owner.request.RequestNonce,
		IssuedAt: time.Now().Unix(), ExpiresAt: owner.request.ExpiresAt}
	var authorization poolRequestAuthorization
	if common.DecodeJsonStrict([]byte(owner.request.AuthorizationJSON), &authorization) != nil {
		return ErrPoolStageNotReady
	}
	claims.ExactTarget = authorization.ExactTarget
	claims.SessionKey = authorization.SessionKey
	claims.SessionFallback = authorization.SessionFallback
	assertion, err := poolwire.SignRequest(claims, key)
	if err != nil {
		return err
	}
	req.Header.Set(poolwire.RequestHeader, assertion)
	return nil
}

// Validate pricing dimensions in the ordinary part, but sign the full wire
// body above so neither the original history nor the converted request can be
// substituted after authorization. This is only the private assistant endpoint.
func poolOutboundRequestPayload(req *http.Request, raw []byte) ([]byte, error) {
	view := req.Clone(req.Context())
	view.ContentLength = int64(len(raw))
	var normal []byte
	_, err := requestbody.Inspect(view, bytes.NewReader(raw), requestbody.MaxPartBytes, func(part io.Reader) error {
		var err error
		normal, err = io.ReadAll(part)
		return err
	})
	return normal, err
}

func PoolOutboundBodyLimit(req *http.Request) int64 {
	return requestbody.WireLimit(req, requestbody.MaxPartBytes)
}

// ConfirmPoolResponse runs before response parsing on the relay goroutine. CPA
// may still stream; terminal success is checked separately in settlement.
func ConfirmPoolResponse(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) error {
	owner, ok := info.Billing.(*PoolStageBillingSettler)
	if !ok {
		return nil
	}
	// A rejected proposal or upstream error must retain its real HTTP status
	// and body. Only a successful managed response can change billing facts.
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	if resp.Header.Get("X-Aiopentool-Pool-Managed") != "v1" {
		return errors.New("pool_stage_managed_response_missing")
	}
	request, err := model.GetPoolStageRequest(owner.request.RequestID)
	if err != nil {
		return err
	}
	if request.CurrentStage < 0 {
		return errors.New("pool_stage_response_without_grant")
	}
	stage, err := model.GetPoolBillingStage(request.RequestID, request.CurrentStage)
	if err != nil {
		return err
	}
	if stage.State != "reserved" && stage.State != "receipt_success" && stage.State != "receipt_failure" && stage.State != "settled" {
		return model.ErrPoolStageInactive
	}
	var frozen poolStagePrice
	if common.UnmarshalJsonStr(stage.PriceSnapshotJSON, &frozen) != nil {
		return errors.New("pool_stage_invalid_price_snapshot")
	}
	owner.mu.Lock()
	owner.stage = stage.StageIndex
	owner.confirmed = true
	owner.mu.Unlock()
	applyConfirmedPoolBilling(info, stage, frozen)
	// Private rounds copy RelayInfo while retaining the original billing
	// owner. Settlement and consumption logging run on that outer instance;
	// keep its price/model facts bound to the same confirmed durable stage.
	if parent := owner.info; parent != nil && parent != info && parent.Billing == owner &&
		parent.RequestId == request.RequestID && parent.UserId == request.UserID && parent.TokenId == request.TokenID {
		applyConfirmedPoolBilling(parent, stage, frozen)
	}
	resp.Header.Del(poolwire.ReceiptHeader)
	publishPoolRouteNotice(c, info, resp, request, stage)
	return nil
}

func applyConfirmedPoolBilling(info *relaycommon.RelayInfo, stage model.PoolBillingStage, frozen poolStagePrice) {
	info.PoolActualPool = stage.ActualPool
	info.PoolActualProvider = stage.ProviderID
	info.PoolActualModel = stage.ActualModel
	info.PoolUpstreamModel = stage.UpstreamModel
	info.PoolBillingModel = stage.BillingModel
	info.PoolStageIndex = stage.StageIndex
	info.OriginModelName = stage.BillingModel
	info.PriceData = frozen.PriceData
	info.BillingReference = stage.BillingReference
	info.FinalPreConsumedQuota = stage.ReservedQuota
	info.BillingSource = stage.FundingSource
	info.WalletMemberFreeModel = ""
	info.WalletMemberNominalQuota = 0
	if frozen.MemberFree {
		info.WalletMemberFreeModel = stage.BillingModel
		info.BillingSource = "membership"
	}
	if info.TimedPoolGrant != "" {
		info.BillingSource = "timed_pool"
	}
	info.SubscriptionId = stage.SubscriptionID
	if frozen.BillingGroup != "" {
		info.UsingGroup = frozen.BillingGroup
	} else if stage.ActualPool == "virtual" {
		info.UsingGroup = model.VirtualRelayPoolGroup
	}
}

// Only dimensions backed by signed execution receipts can enter pool billing.
// A declared tool is not an execution and must not itself incur a surcharge.
func validatePoolTextRequest(raw []byte) error {
	return validatePoolRequestDimensions(raw, false)
}

func validatePoolRequestDimensions(raw []byte, forcedImage bool) error {
	var request map[string]any
	if common.Unmarshal(raw, &request) != nil {
		return errors.New("pool_stage_outbound_body_invalid")
	}
	if request["audio"] != nil {
		return errors.New("pool_stage_pricing_dimensions_unsupported")
	}
	if modalities, ok := request["modalities"].([]any); ok {
		for _, modality := range modalities {
			if modality != "text" {
				return errors.New("pool_stage_pricing_dimensions_unsupported")
			}
		}
	}
	if forcedImage {
		// The exact image tool was selected and verified against the outbound
		// body. Other declarations cannot execute or create a billable stage.
		return nil
	}
	return validatePoolTextTools(request["tools"], 0)
}

func validatePoolTextTools(raw any, depth int) error {
	if raw == nil {
		return nil
	}
	tools, ok := raw.([]any)
	if !ok || depth > 8 || len(tools) > 512 {
		return errors.New("pool_stage_tool_contract_unsupported")
	}
	for _, item := range tools {
		tool, ok := item.(map[string]any)
		if !ok {
			return errors.New("pool_stage_tool_contract_unsupported")
		}
		switch tool["type"] {
		case "function", "custom", "tool_search", "local_shell", "apply_patch":
		case "web_search", "web_search_preview", "web_search_2025_08_26", "web_search_preview_2025_03_11", "image_generation", "file_search":
		case "namespace":
			if err := validatePoolTextTools(tool["tools"], depth+1); err != nil {
				return err
			}
		default:
			return errors.New("pool_stage_pricing_dimensions_unsupported")
		}
	}
	return nil
}
