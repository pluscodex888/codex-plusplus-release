package management

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/watcher/synthesizer"
)

// Refresh work is management-only. Admission never waits for this coordinator.
type poolRefreshCoordinator struct {
	active int
	jobs   map[string]poolRefreshJob
}

type poolRefreshJob struct {
	ProviderID     string                 `json:"provider_id"`
	State          string                 `json:"state"`
	StartedAt      time.Time              `json:"started_at"`
	Deadline       time.Time              `json:"deadline"`
	FinishedAt     time.Time              `json:"finished_at,omitempty"`
	ErrorCode      string                 `json:"error_code,omitempty"`
	UpstreamStatus int                    `json:"upstream_status,omitempty"`
	ModelCount     int                    `json:"model_count"`
	Validate       bool                   `json:"validate,omitempty"`
	Fingerprint    string                 `json:"-"`
	Phase          string                 `json:"phase,omitempty"`
	Results        []poolValidationResult `json:"results,omitempty"`
	Renew          bool                   `json:"-"`
	Models         []string               `json:"models,omitempty"`
}

func (h *Handler) GetPoolCatalogRefresh(c *gin.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.poolRefresh != nil {
		if job, ok := h.poolRefresh.jobs[c.Param("provider")]; ok {
			c.JSON(http.StatusOK, job)
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "pool_catalog_refresh_not_found"})
}

func (h *Handler) RefreshPoolCatalog(c *gin.Context) {
	var body struct {
		ProviderID string `json:"provider_id"`
		Revision   string `json:"revision"`
		Validate   bool   `json:"validate"`
		Retry      bool   `json:"retry"`
	}
	if decodePoolRoutingBody(c, &body) != nil || body.ProviderID == "" {
		c.JSON(400, gin.H{"error": "invalid_pool_catalog_refresh"})
		return
	}
	h.mu.Lock()
	if h.cfg == nil || h.cfg.PoolRouting == nil {
		h.mu.Unlock()
		c.JSON(409, gin.H{"error": "pool_routing_not_initialized"})
		return
	}
	if body.Revision != poolConfigRevision(h.cfg, h.configFilePath) {
		h.mu.Unlock()
		c.JSON(409, gin.H{"error": "pool_config_revision_conflict"})
		return
	}
	cfg := h.cfg.CloneForRuntime()
	if poolcatalog.ProviderFingerprint(cfg, body.ProviderID) == "" {
		h.mu.Unlock()
		c.JSON(404, gin.H{"error": "pool_provider_missing"})
		return
	}
	h.mu.Unlock()
	now := time.Now().UTC()
	count := 0
	for _, provider := range poolcatalog.BuildConfigured(cfg, nil, now).Providers {
		if provider.ID == body.ProviderID {
			count = len(provider.Models)
		}
	}
	// Compatibility endpoint for older panels: read saved configuration only.
	// Even validate/retry requests cannot launch an upstream probe.
	c.JSON(http.StatusOK, poolRefreshJob{ProviderID: body.ProviderID, State: "completed", StartedAt: now, Deadline: now, FinishedAt: now, ModelCount: count, Phase: "configuration"})
}

// Caller holds the management mutex; the reservation performs no network I/O.
func (h *Handler) reservePoolRefreshLocked(id string, now time.Time) (poolRefreshJob, bool, string) {
	if h.poolRefresh == nil {
		h.poolRefresh = &poolRefreshCoordinator{jobs: map[string]poolRefreshJob{}}
	}
	if job, ok := h.poolRefresh.jobs[id]; ok && job.State == "running" {
		return job, false, ""
	}
	// Keep both active work and retained job state bounded. No hidden retry queue.
	if h.poolRefresh.active >= 2 {
		return poolRefreshJob{}, false, "pool_catalog_refresh_busy"
	}
	if _, ok := h.poolRefresh.jobs[id]; !ok && len(h.poolRefresh.jobs) >= 256 {
		oldestID := ""
		var oldest time.Time
		for id, previous := range h.poolRefresh.jobs {
			if previous.State != "running" && (oldestID == "" || previous.FinishedAt.Before(oldest)) {
				oldestID, oldest = id, previous.FinishedAt
			}
		}
		if oldestID == "" {
			return poolRefreshJob{}, false, "pool_catalog_refresh_capacity"
		}
		delete(h.poolRefresh.jobs, oldestID)
	}
	job := poolRefreshJob{ProviderID: id, State: "running", StartedAt: now, Deadline: now.Add(45 * time.Second)}
	h.poolRefresh.jobs[id] = job
	h.poolRefresh.active++
	return job, true, ""
}

// Manifest polling is the control-plane heartbeat. Refresh only configured
// routes before inventory/price expiry, sharing the bounded manual coordinator.
// Admission never calls this method and a failed refresh retains its old expiry.
func (h *Handler) schedulePoolCatalogRefresh(cfg *config.Config, catalog poolcatalog.Snapshot, now time.Time) {
	// Active capability probing has been retired by explicit user instruction.

}

func (h *Handler) runPoolCatalogRefresh(cfg *config.Config, job poolRefreshJob) {
	ctx, cancel := context.WithDeadline(context.Background(), job.Deadline)
	defer cancel()
	targets, err := poolDiscoveryTargets(cfg, job.ProviderID)
	var observations []poolcatalog.DiscoveryResult
	if err == nil {
		for _, target := range targets {
			result, discoverErr := poolcatalog.Discover(ctx, target)
			if transport, ok := target.Client.Transport.(interface{ CloseIdleConnections() }); ok {
				transport.CloseIdleConnections()
			}
			if discoverErr != nil {
				err = discoverErr
				break
			}
			observations = append(observations, result)
		}
	}
	var evidence []poolcatalog.ModelEvidence
	if err == nil {
		evidence, err = poolJoinDiscovery(ctx, cfg, job.ProviderID, observations)
	}
	if err == nil && job.Validate {
		inventory := append([]poolcatalog.ModelEvidence(nil), evidence...)
		if previous := h.poolEvidence.Load(); previous != nil {
			evidence = preservePoolCompletionEvidence(previous.models, evidence, time.Now())
		}
		evidence = poolCompletionEvidence(cfg, evidence, time.Now())
		if job.Renew {
			// A near-expiry completion cannot renew itself via inventory reads.
			// Revalidate against the fresh inventory bound; only real successful
			// completion may publish a new lease. Still-fresh traffic proof is reused.
			for i := range evidence {
				if !evidence[i].ExpiresAt.After(time.Now().Add(2 * time.Minute)) {
					evidence[i] = inventory[i]
				}
			}
		}
		evidence, job.Results = h.validatePoolCatalog(ctx, cfg, job, targets, evidence)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.poolRefresh.active--
	job.FinishedAt = time.Now().UTC()
	job.State = "failed"
	if err != nil {
		job.ErrorCode = "pool_catalog_refresh_failed"
		var discoveryErr *poolcatalog.DiscoveryError
		if errors.As(err, &discoveryErr) {
			job.ErrorCode, job.UpstreamStatus = discoveryErr.Code, discoveryErr.StatusCode
		}
		var pricingErr *poolPriceError
		if errors.As(err, &pricingErr) {
			job.ErrorCode, job.UpstreamStatus = pricingErr.Code, pricingErr.Status
		}
	} else if ctx.Err() != nil && !job.Validate {
		job.ErrorCode = "pool_catalog_refresh_deadline"
	} else if poolcatalog.ProviderFingerprint(h.cfg, job.ProviderID) != poolcatalog.ProviderFingerprint(cfg, job.ProviderID) {
		job.ErrorCode = "pool_provider_changed_during_refresh"
	} else {
		next := []poolcatalog.ModelEvidence{}
		if current := h.poolEvidence.Load(); current != nil {
			evidence = preservePoolCompletionEvidence(current.models, evidence, time.Now())
			for _, model := range current.models {
				if model.ProviderID != job.ProviderID {
					next = append(next, model)
				}
			}
		}
		next = append(next, evidence...)
		h.SetPoolCatalogEvidence(next)
		job.State, job.ModelCount = "completed", len(evidence)
	}
	job.Phase = "finished"
	// Failure retains previous evidence and its original expiry. It cannot
	// extend freshness, erase saved routing, or declare unavailable models live.
	h.poolRefresh.jobs[job.ProviderID] = job
}

// Inventory refresh does not renew completion proof or replace it with a weaker
// template. Any negative observation, identity/config change or expiry wins.
func preservePoolCompletionEvidence(previous, updates []poolcatalog.ModelEvidence, now time.Time) []poolcatalog.ModelEvidence {
	old := map[string]poolcatalog.ModelEvidence{}
	for _, e := range previous {
		if e.Source == "successful_request" || e.Source == "explicit_validation" {
			old[e.ProviderID+"\x00"+e.UpstreamModel] = e
		}
	}
	for i := range updates {
		fresh := &updates[i]
		e, ok := old[fresh.ProviderID+"\x00"+fresh.UpstreamModel]
		if !ok || !e.Available || !fresh.Available || !fresh.Complete || !e.ExpiresAt.After(now) || e.ConfigFingerprint != fresh.ConfigFingerprint || e.CanonicalModel != fresh.CanonicalModel || e.Brand != fresh.Brand || e.WireProtocol != fresh.WireProtocol {
			continue
		}
		if fresh.Source == "explicit_validation" || fresh.Source == "successful_request" {
			continue
		}
		fresh.Source, fresh.Revision, fresh.ObservedAt = e.Source, e.Revision, e.ObservedAt
		fresh.VerifiedMapping = e.VerifiedMapping
		fresh.Capabilities = append([]string(nil), e.Capabilities...)
		if e.ExpiresAt.Before(fresh.ExpiresAt) {
			fresh.ExpiresAt = e.ExpiresAt
		}
	}
	return updates
}

func poolDiscoveryTargets(cfg *config.Config, id string) ([]poolcatalog.DiscoveryTarget, error) {
	snapshot := poolcatalog.Build(cfg, nil, nil, time.Now())
	var provider *poolcatalog.Provider
	for i := range snapshot.Providers {
		if snapshot.Providers[i].ID == id {
			provider = &snapshot.Providers[i]
			break
		}
	}
	fail := func(code string) ([]poolcatalog.DiscoveryTarget, error) {
		return nil, &poolcatalog.DiscoveryError{Code: code}
	}
	if provider == nil || provider.Disabled {
		return fail("pool_provider_unavailable")
	}
	if provider.WireProtocol == "vertex" || provider.WireProtocol == "unsupported" {
		return fail("discovery_protocol_unsupported")
	}
	auths, err := synthesizer.NewConfigSynthesizer().Synthesize(&synthesizer.SynthesisContext{Config: cfg, Now: time.Now(), IDGenerator: synthesizer.NewStableIDGenerator()})
	if err != nil {
		return fail("pool_provider_unavailable")
	}
	targets := []poolcatalog.DiscoveryTarget{}
	// An isolated handler uses the immutable snapshot for proxy resolution.
	// No discovery I/O or credential lookup takes the live management mutex.
	transportOwner := &Handler{cfg: cfg}
	for _, auth := range auths {
		if auth.Attributes["pool_provider_id"] != id {
			continue
		}
		key := strings.TrimSpace(auth.Attributes["api_key"])
		if key == "" {
			return fail("discovery_credential_missing")
		}
		base := strings.TrimRight(strings.TrimSpace(auth.Attributes["base_url"]), "/")
		if base == "" {
			switch provider.WireProtocol {
			case "gemini":
				base = "https://generativelanguage.googleapis.com/v1beta"
			case "anthropic":
				base = "https://api.anthropic.com/v1"
			default:
				return fail("discovery_endpoint_not_configured")
			}
		}
		parsed, parseErr := url.Parse(base)
		if parseErr != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Scheme != "https" && parsed.Scheme != "http" {
			return fail("discovery_endpoint_invalid")
		}
		if strings.EqualFold(parsed.Hostname(), "chatgpt.com") {
			return fail("discovery_protocol_unsupported")
		}
		if provider.WireProtocol == "gemini" && !strings.HasSuffix(parsed.Path, "/v1beta") && !strings.HasSuffix(parsed.Path, "/v1") {
			parsed.Path = strings.TrimRight(parsed.Path, "/") + "/v1beta"
		}
		if provider.WireProtocol == "anthropic" && parsed.Path == "" {
			parsed.Path = "/v1"
		}
		parsed.Path = strings.TrimRight(parsed.Path, "/") + "/models"
		headers := http.Header{}
		switch provider.WireProtocol {
		case "gemini":
			headers.Set("x-goog-api-key", key)
		case "anthropic":
			headers.Set("x-api-key", key)
			headers.Set("anthropic-version", "2023-06-01")
		default:
			headers.Set("Authorization", "Bearer "+key)
		}
		for name, value := range auth.Attributes {
			if strings.HasPrefix(name, "header:") {
				headers.Set(strings.TrimPrefix(name, "header:"), value)
			}
		}
		targets = append(targets, poolcatalog.DiscoveryTarget{ProviderID: id, CredentialID: auth.ID, Fingerprint: poolcatalog.ProviderFingerprint(cfg, id), WireProtocol: provider.WireProtocol, Endpoint: parsed.String(), Headers: headers, Client: transportOwner.NewCredentialHTTPClient(auth, 30*time.Second)})
	}
	if len(targets) == 0 {
		return fail("discovery_credential_missing")
	}
	if len(targets) > 16 {
		return fail("discovery_credential_limit")
	}
	return targets, nil
}
