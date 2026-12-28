package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	log "github.com/sirupsen/logrus"
)

type gatewayBucket struct {
	Minute   int64            `json:"minute"`
	Provider string           `json:"provider"`
	Model    string           `json:"model"`
	Counts   map[string]int64 `json:"counts"`
}
type gatewayStatistics struct {
	mu               sync.Mutex
	path             string
	loaded           bool
	StartedAt        int64                      `json:"started_at"`
	Buckets          []gatewayBucket            `json:"buckets"`
	Circuits         map[string]*gatewayCircuit `json:"circuits,omitempty"`
	persistenceError string
}

func (m *Manager) loadGatewayStatisticsLocked() {
	s := &m.gatewayStats
	if s.loaded {
		return
	}
	s.loaded = true
	s.StartedAt = time.Now().Unix()
	cfg, _ := m.runtimeConfig.Load().(*config.Config)
	if cfg == nil || cfg.AuthDir == "" {
		return
	}
	dir, err := util.ResolveAuthDir(cfg.AuthDir)
	if err != nil {
		s.persistenceError = "statistics_directory_unavailable"
		return
	}
	s.path = filepath.Join(dir, ".glm-gateway-statistics", "counters.state")
	raw, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		s.persistenceError = "statistics_read_failed"
		return
	}
	var saved struct {
		StartedAt int64                      `json:"started_at"`
		Buckets   []gatewayBucket            `json:"buckets"`
		Circuits  map[string]*gatewayCircuit `json:"circuits,omitempty"`
	}
	if json.Unmarshal(raw, &saved) != nil {
		s.persistenceError = "statistics_invalid"
		return
	}
	s.StartedAt = saved.StartedAt
	s.Buckets = saved.Buckets
	s.Circuits = saved.Circuits
}

func (m *Manager) recordGLMGateway(provider, model, kind string) {
	s := &m.gatewayStats
	s.mu.Lock()
	defer s.mu.Unlock()
	m.loadGatewayStatisticsLocked()
	minute := time.Now().Unix() / 60
	kept := s.Buckets[:0]
	for _, bucket := range s.Buckets {
		if bucket.Minute >= minute-1440 {
			kept = append(kept, bucket)
		}
	}
	s.Buckets = kept
	index := -1
	for i := range s.Buckets {
		b := &s.Buckets[i]
		if b.Minute == minute && b.Provider == provider && b.Model == model {
			index = i
			break
		}
	}
	if index < 0 {
		s.Buckets = append(s.Buckets, gatewayBucket{minute, provider, model, map[string]int64{}})
		index = len(s.Buckets) - 1
	}
	if s.Buckets[index].Counts == nil {
		s.Buckets[index].Counts = map[string]int64{}
	}
	s.Buckets[index].Counts[kind]++
	m.saveGatewayStatisticsLocked()
}

func (m *Manager) saveGatewayStatisticsLocked() {
	s := &m.gatewayStats
	if s.path == "" {
		return
	}
	// A corrupt or unreadable previous ledger must not be overwritten silently.
	if s.persistenceError != "" {
		return
	}
	raw, err := json.Marshal(s)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(s.path), 0700)
	}
	if err == nil {
		err = os.WriteFile(s.path+".next", raw, 0600)
	}
	if err == nil {
		err = os.Rename(s.path+".next", s.path)
	}
	if err != nil {
		s.persistenceError = "statistics_write_failed"
		log.WithError(err).Warn("glm_gateway_statistics_write_failed")
	}
}

func (m *Manager) GLMGatewayStatistics(window time.Duration) map[string]any {
	s := &m.gatewayStats
	s.mu.Lock()
	defer s.mu.Unlock()
	m.loadGatewayStatisticsLocked()
	now := time.Now()
	cutoff := (now.Unix()/60 - int64(window/time.Minute)) * 60
	totals := map[string]map[string]int64{}
	modelTotals := map[string]map[string]map[string]int64{}
	for _, b := range s.Buckets {
		if b.Minute*60 < cutoff || b.Minute > now.Unix()/60 {
			continue
		}
		if totals[b.Provider] == nil {
			totals[b.Provider] = map[string]int64{}
		}
		for k, v := range b.Counts {
			totals[b.Provider][k] += v
		}
		if modelTotals[b.Provider] == nil {
			modelTotals[b.Provider] = map[string]map[string]int64{}
		}
		if modelTotals[b.Provider][b.Model] == nil {
			modelTotals[b.Provider][b.Model] = map[string]int64{}
		}
		for k, v := range b.Counts {
			modelTotals[b.Provider][b.Model][k] += v
		}
	}
	cfg, _ := m.runtimeConfig.Load().(*config.Config)
	rows := []map[string]any{}
	directRows, directEvents, directStarted := m.directStats.view(window)
	tracePolicy := map[string]any{"enabled": false, "retention_days": 7}
	if cfg != nil {
		days := cfg.ThirdPartyRequestLog.RetentionDays
		if days <= 0 {
			days = 7
		}
		tracePolicy = map[string]any{"enabled": cfg.ThirdPartyRequestLog.Enabled, "retention_days": days, "providers": cfg.ThirdPartyRequestLog.Providers}
		for i := range cfg.OpenAICompatibility {
			p := &cfg.OpenAICompatibility[i]
			if !p.IsGLMGateway() {
				continue
			}
			models := []string{}
			fallbackModels := []string{}
			for _, model := range p.Models {
				name := model.Alias
				if name == "" {
					name = model.Name
				}
				models = append(models, name)
				for j := range cfg.OpenAICompatibility {
					o := &cfg.OpenAICompatibility[j]
					if !o.Disabled && !o.IsGLMGateway() && o.ProviderType == "glm" && o.Name == p.GatewayFallbackProvider && glmConfiguredModel(o, name) == model.Name {
						fallbackModels = append(fallbackModels, name)
					}
				}
			}
			sort.Strings(models)
			sort.Strings(fallbackModels)
			counts := totals[p.Name]
			if counts == nil {
				counts = map[string]int64{}
			}
			perModel := modelTotals[p.Name]
			if perModel == nil {
				perModel = map[string]map[string]int64{}
			}
			rows = append(rows, map[string]any{"name": p.Name, "enabled": !p.Disabled, "fallback_provider": p.GatewayFallbackProvider, "models": models, "fallback_models": fallbackModels, "counts": counts, "model_counts": perModel})
		}
	}
	return map[string]any{"window_seconds": int64(window / time.Second), "window_start": cutoff, "window_end": now.Unix(), "bucket_seconds": 60, "coverage_start": s.StartedAt, "persistence_error": s.persistenceError, "providers": rows, "request_logs": tracePolicy, "direct_providers": directRows, "direct_events": directEvents, "direct_coverage_start": directStarted, "endpoints": []string{"/v1/glm-gateway/chat/completions", "/v1/glm-gateway/responses"}}
}
