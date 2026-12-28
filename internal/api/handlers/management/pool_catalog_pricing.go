package management

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
)

type poolPriceError struct {
	Code   string
	Status int
}

func (e *poolPriceError) Error() string { return e.Code }

type poolPriceEntry struct {
	Model         string                     `json:"model"`
	BillingModel  string                     `json:"billing_model"`
	PriceKnown    bool                       `json:"price_known"`
	PriceRevision string                     `json:"price_revision"`
	Raw           map[string]json.RawMessage `json:"raw"`
}
type poolPriceSnapshot struct {
	SchemaVersion int              `json:"schema_version"`
	Scope         string           `json:"scope"`
	Revision      string           `json:"revision"`
	ObservedAt    time.Time        `json:"observed_at"`
	ExpiresAt     time.Time        `json:"expires_at"`
	Models        []poolPriceEntry `json:"models"`
}

// Price authority is configured by the server operator, never by a model or a
// management form. It confirms base-price existence, not a user-specific quote.
func fetchPoolPrices(ctx context.Context, ids []string, settings *config.PoolExecutionConfig) (poolPriceSnapshot, error) {
	endpoint, key := strings.TrimSpace(os.Getenv("POOL_ROUTING_PRICE_CATALOG_URL")), strings.TrimSpace(os.Getenv("POOL_ROUTING_CATALOG_KEY"))
	fail := func(code string, status int) (poolPriceSnapshot, error) {
		return poolPriceSnapshot{}, &poolPriceError{Code: code, Status: status}
	}
	// Operator configuration supports the existing mounted config without a
	// container recreation. Never mix credentials from two configuration sources.
	if endpoint == "" && key == "" && settings != nil {
		endpoint = strings.TrimSpace(settings.PriceCatalogURL)
		if endpoint != "" && strings.TrimSpace(settings.CatalogKeyFile) != "" {
			file, err := os.Open(settings.CatalogKeyFile)
			if err != nil {
				return fail("pool_price_authority_key_unavailable", 0)
			}
			raw, err := io.ReadAll(io.LimitReader(file, 4097))
			_ = file.Close()
			if err != nil || len(raw) > 4096 {
				return fail("pool_price_authority_key_unavailable", 0)
			}
			key = strings.TrimSpace(string(raw))
		}
	}
	if endpoint == "" || key == "" {
		return fail("pool_price_authority_not_configured", 0)
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fail("pool_price_authority_invalid", 0)
	}
	ip := net.ParseIP(parsed.Hostname())
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && ip != nil && ip.IsLoopback()) {
		return fail("pool_price_authority_requires_tls", 0)
	}
	if len(ids) > 512 {
		return fail("pool_price_batch_limit", 0)
	}
	raw, _ := json.Marshal(struct {
		Models []string `json:"models"`
	}{ids})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return fail("pool_price_request_invalid", 0)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	transport := &http.Transport{}
	if defaultTransport, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = defaultTransport.Clone()
	}
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return fail("pool_price_request_failed", 0)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fail("pool_price_http_error", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 4*1024*1024+1))
	if err != nil || len(body) > 4*1024*1024 {
		return fail("pool_price_response_invalid", response.StatusCode)
	}
	var envelope struct {
		Success bool              `json:"success"`
		Data    poolPriceSnapshot `json:"data"`
	}
	if json.Unmarshal(body, &envelope) != nil || !envelope.Success {
		return fail("pool_price_response_invalid", response.StatusCode)
	}
	s := envelope.Data
	now := time.Now()
	if s.SchemaVersion != 1 || s.Scope != "model_base" || s.Revision == "" || s.ObservedAt.IsZero() || s.ObservedAt.After(now.Add(time.Minute)) || !s.ExpiresAt.After(now) || s.ExpiresAt.Sub(s.ObservedAt) > 11*time.Minute {
		return fail("pool_price_snapshot_invalid", response.StatusCode)
	}
	requested := map[string]bool{}
	for _, id := range ids {
		requested[id] = true
	}
	seen := map[string]bool{}
	for _, entry := range s.Models {
		if !requested[entry.Model] || seen[entry.Model] || entry.BillingModel != entry.Model || entry.PriceKnown && entry.PriceRevision == "" {
			return fail("pool_price_model_mismatch", response.StatusCode)
		}
		seen[entry.Model] = true
	}
	if len(seen) != len(requested) {
		return fail("pool_price_snapshot_incomplete", response.StatusCode)
	}
	return s, nil
}

// Join only complete observations bound to the same provider snapshot. A model
// must exist for every credential the provider may choose. Official metadata
// supplies identity/task metadata, never channel availability or a price.
func poolJoinDiscovery(ctx context.Context, cfg *config.Config, id string, observations []poolcatalog.DiscoveryResult) ([]poolcatalog.ModelEvidence, error) {
	if len(observations) == 0 {
		return nil, &poolcatalog.DiscoveryError{Code: "discovery_observations_missing"}
	}
	fingerprint := poolcatalog.ProviderFingerprint(cfg, id)
	canonical := map[string][]poolcatalog.OfficialModel{}
	for _, m := range poolcatalog.Build(cfg, nil, nil, time.Now()).OfficialModels {
		canonical[m.ID] = append(canonical[m.ID], m)
		for _, alias := range m.OfficialAliases {
			canonical[alias] = append(canonical[alias], m)
		}
	}
	byCredential := make([]map[string]poolcatalog.DiscoveredModel, 0, len(observations))
	upstreamIDs := map[string]bool{}
	expires := observations[0].ExpiresAt
	for _, observation := range observations {
		if !observation.Complete || observation.ProviderID != id || observation.Fingerprint != fingerprint || !observation.ExpiresAt.After(time.Now()) {
			return nil, &poolcatalog.DiscoveryError{Code: "discovery_observation_mismatch"}
		}
		if observation.ExpiresAt.Before(expires) {
			expires = observation.ExpiresAt
		}
		index := map[string]poolcatalog.DiscoveredModel{}
		for _, m := range observation.Models {
			index[m.ID] = m
			upstreamIDs[m.ID] = true
		}
		byCredential = append(byCredential, index)
	}
	models := []poolcatalog.ModelEvidence{}
	priceIDs := map[string]bool{}
	listProvesEntitlement := poolListProvesEntitlement(cfg, id)
	for upstreamID := range upstreamIDs {
		e := poolcatalog.ModelEvidence{ProviderID: id, UpstreamModel: upstreamID, ConfigFingerprint: fingerprint, WireProtocol: observations[0].WireProtocol, Source: "channel_inventory", ObservedAt: time.Now().UTC(), ExpiresAt: expires, Complete: true, Available: true}
		if listProvesEntitlement {
			e.Source = "models_list"
		}
		metadata := canonical[upstreamID]
		if len(metadata) == 1 {
			m := metadata[0]
			e.CanonicalModel, e.Brand, e.VerifiedMapping = m.ID, m.Brand, upstreamID != m.ID
			task := m.TaskClass
			if task == "text_generation" {
				task = "text"
			}
			if task == "text" || task == "image_generation" || task == "video_generation" || task == "audio_generation" {
				e.Capabilities = []string{task}
			}
			priceIDs[m.ID] = true
		}
		var observedCaps map[string]bool
		for _, index := range byCredential {
			m, exists := index[upstreamID]
			if !exists {
				e.Available = false
				e.UnavailableReason = "not_available_for_all_credentials"
				break
			}
			next := map[string]bool{}
			for _, cap := range m.Capabilities {
				next[cap] = true
			}
			if observedCaps == nil {
				observedCaps = next
			} else {
				for cap := range observedCaps {
					if !next[cap] {
						delete(observedCaps, cap)
					}
				}
			}
		}
		for cap := range observedCaps {
			if !poolHasString(e.Capabilities, cap) {
				e.Capabilities = append(e.Capabilities, cap)
			}
		}
		sort.Strings(e.Capabilities)
		models = append(models, e)
	}
	ids := make([]string, 0, len(priceIDs))
	for id := range priceIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	prices := map[string]poolPriceEntry{}
	for offset := 0; offset < len(ids); offset += 512 {
		end := offset + 512
		if end > len(ids) {
			end = len(ids)
		}
		snapshot, err := fetchPoolPrices(ctx, ids[offset:end], cfg.PoolExecution)
		if err != nil {
			if priceErr, ok := err.(*poolPriceError); ok && priceErr.Code == "pool_price_authority_not_configured" {
				break
			}
			return nil, err
		}
		if snapshot.ExpiresAt.Before(expires) {
			expires = snapshot.ExpiresAt
		}
		for _, p := range snapshot.Models {
			prices[p.Model] = p
		}
	}
	for i := range models {
		m := &models[i]
		p := prices[m.CanonicalModel]
		m.ExpiresAt = expires
		m.PriceKnown = poolPriceSupportsCapabilities(p, m.Capabilities)
		m.BillingModel, m.PriceRevision = p.BillingModel, p.PriceRevision
		encoded, _ := json.Marshal(m)
		hash := sha256.Sum256(encoded)
		m.Revision = hex.EncodeToString(hash[:])
	}
	sort.Slice(models, func(i, j int) bool { return models[i].UpstreamModel < models[j].UpstreamModel })
	return models, nil
}

func poolHasString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func poolRawPricePresent(raw json.RawMessage) bool {
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return false
	}
	var value float64
	return json.Unmarshal(raw, &value) == nil && !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

func poolPriceSupportsCapabilities(p poolPriceEntry, capabilities []string) bool {
	if !p.PriceKnown {
		return false
	}
	if poolRawPricePresent(p.Raw["model_price"]) {
		return true
	}
	for _, cap := range capabilities {
		var fields []string
		switch cap {
		case "image_generation":
			fields = []string{"image_ratio"}
		case "audio_generation":
			fields = []string{"audio_ratio", "audio_completion_ratio"}
		case "video_generation":
			fields = []string{"video_ratio"}
		}
		for _, field := range fields {
			if !poolRawPricePresent(p.Raw[field]) {
				return false
			}
		}
	}
	return true
}

// Only reviewed account-scoped inventory APIs establish entitlement. Generic
// compatibility gateways and publisher/global catalogs can return templates;
// their discovery is retained but needs a verified completion/explicit probe.
// This is an evidence-source policy, not a supported-brand whitelist.
func poolListProvesEntitlement(cfg *config.Config, id string) bool {
	targets, err := poolDiscoveryTargets(cfg, id)
	if err != nil || len(targets) == 0 {
		return false
	}
	for _, target := range targets {
		parsed, err := url.Parse(target.Endpoint)
		if err != nil || parsed.Scheme != "https" {
			return false
		}
		switch strings.ToLower(parsed.Hostname()) {
		case "api.openai.com", "api.anthropic.com", "api.x.ai", "api.deepseek.com":
		default:
			return false
		}
	}
	return true
}
