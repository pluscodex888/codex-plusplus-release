package auth

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/cardeval"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/codexquota"
	internalconfig "github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/sjson"
)

const evaluationKey = "__cliproxy_evaluation"

func (m *Manager) SetEvaluationQuotaRefresh(refresh func(context.Context, string) error) {
	m.evaluationMu.Lock()
	defer m.evaluationMu.Unlock()
	m.evaluationRefresh = refresh
	if m.evaluationContext == nil {
		m.evaluationContext, m.evaluationCancel = context.WithCancel(context.Background())
	}
}

func (m *Manager) refreshEvaluationQuota(id string, force bool) {
	m.evaluationMu.Lock()
	if m.evaluationRefreshing == nil {
		m.evaluationRefreshing = map[string]bool{}
		m.evaluationRefreshPending = map[string]bool{}
		m.evaluationLastRefresh = map[string]time.Time{}
	}
	refresh := m.evaluationRefresh
	if force && m.evaluationRefreshing[id] {
		m.evaluationRefreshPending[id] = true
	}
	if m.evaluationClosed || refresh == nil || m.evaluationRefreshing[id] || (!force && time.Since(m.evaluationLastRefresh[id]) < 10*time.Second) {
		m.evaluationMu.Unlock()
		return
	}
	m.evaluationRefreshing[id] = true
	m.evaluationLastRefresh[id] = time.Now()
	ctx := m.evaluationContext
	m.evaluationWorkers.Add(1)
	m.evaluationMu.Unlock()
	go func() {
		defer m.evaluationWorkers.Done()
		defer func() {
			m.evaluationMu.Lock()
			delete(m.evaluationRefreshing, id)
			pending := m.evaluationRefreshPending[id]
			delete(m.evaluationRefreshPending, id)
			m.evaluationMu.Unlock()
			if pending {
				m.refreshEvaluationQuota(id, true)
			}
		}()
		if err := refresh(ctx, id); err != nil {
			log.WithError(err).WithField("card_id", id).Warn("card_evaluation_quota_refresh_failed")
		}
	}()
}

func EvaluationEnabled(a *Auth) bool { return a != nil && a.Metadata[evaluationKey] == true }

func (m *Manager) EvaluationStore() (*cardeval.Store, error) {
	m.evaluationMu.Lock()
	defer m.evaluationMu.Unlock()
	if m.evaluationClosed {
		return nil, errors.New("evaluation manager closed")
	}
	if m.evaluationStore != nil {
		return m.evaluationStore, nil
	}
	cfg, _ := m.runtimeConfig.Load().(*internalconfig.Config)
	if cfg == nil || cfg.AuthDir == "" {
		return nil, errors.New("persistent auth directory unavailable")
	}
	store, err := cardeval.Open(filepath.Join(cfg.AuthDir, "card-evaluations.sqlite"))
	if err != nil {
		return nil, err
	}
	m.evaluationStore = store
	return store, nil
}

func evaluationObservation(s codexquota.Snapshot) cardeval.Observation {
	return cardeval.Observation{At: s.ObservedAt, WeeklyUsed: s.WeeklyUsedPercent, ResetAt: s.WeeklyResetAt, Credits: s.CreditBalance, Source: s.Source}
}

func (m *Manager) ConfigureEvaluation(ctx context.Context, id string, enabled bool, c cardeval.Config) error {
	store, err := m.EvaluationStore()
	if err != nil {
		return err
	}
	if enabled {
		if candidate, ok := m.GetByID(id); ok {
			for _, model := range c.Models {
				resolved, _, _ := m.executionModelCandidatesWithAlias(candidate, model)
				if len(resolved) != 1 {
					return fmt.Errorf("evaluation model must resolve to one upstream model: %s", model)
				}
			}
		}
	}
	m.mu.Lock()
	a := m.auths[id]
	if a == nil || IsConfigAPIKeyAuth(a) || IsPluginVirtualAuth(a) {
		m.mu.Unlock()
		return errors.New("persistent card not found")
	}
	if enabled {
		if TimedPoolMember(a) {
			m.mu.Unlock()
			return errors.New("remove card from timed pool before evaluation")
		}
		if a.Provider != "codex" {
			m.mu.Unlock()
			return errors.New("official quota collection is not available for this card provider")
		}
		c.Brand = "GPT"
		models := registry.GetGlobalRegistry().GetModelsForClient(id)
		for _, name := range c.Models {
			var info *registry.ModelInfo
			for _, model := range models {
				if model.ID == name {
					info = model
					break
				}
			}
			if info == nil || thinking.ParseSuffix(name).HasSuffix {
				m.mu.Unlock()
				return fmt.Errorf("model is not available on this card: %s", name)
			}
			for _, level := range c.Reasoning {
				if info.Thinking == nil || !slices.Contains(info.Thinking.Levels, level) {
					m.mu.Unlock()
					return fmt.Errorf("model %s does not support reasoning %s", name, level)
				}
			}
		}
		snapshot, ok := codexquota.DefaultStore().Latest(a.Index, a.ID)
		if !ok || snapshot.Source != codexquota.SourceActiveOfficial {
			m.mu.Unlock()
			return errors.New("fresh official quota observation required")
		}
		if c.Mode == "credits" && !snapshot.WeeklyExhaustedOnly {
			m.mu.Unlock()
			return errors.New("remaining credits cannot bypass another active quota limit")
		}
		if _, err = store.Start(id, c, evaluationObservation(snapshot), time.Now().UTC()); err != nil {
			m.mu.Unlock()
			return err
		}
	} else if err = store.Stop(id, time.Now().UTC()); err != nil {
		m.mu.Unlock()
		return err
	}
	copy := a.Clone()
	if copy.Metadata == nil {
		copy.Metadata = map[string]any{}
	}
	copy.Metadata[evaluationKey] = enabled
	copy.Metadata[AttributeSchedulingLock] = enabled
	if !enabled {
		restoreEvaluationQuotaStop(copy)
	}
	if enabled && c.Mode == "credits" {
		if copy.Quota.Reason == "usage_limit_reached" {
			copy.Quota = QuotaState{}
			copy.Unavailable = false
			copy.NextRetryAfter = time.Time{}
		}
	}
	ApplySchedulingAttributesFromMetadata(copy)
	if err = m.persist(ctx, copy); err != nil {
		m.mu.Unlock()
		if enabled {
			_ = store.Stop(id, time.Now().UTC())
		}
		return err
	}
	m.auths[id] = copy
	m.mu.Unlock()
	m.publishStandbyCards(id)
	return nil
}

func (m *Manager) ObserveEvaluation(ctx context.Context, id string, snapshot codexquota.Snapshot) error {
	m.mu.RLock()
	active := EvaluationEnabled(m.auths[id])
	m.mu.RUnlock()
	if !active {
		return nil
	}
	store, err := m.EvaluationStore()
	if err != nil {
		return err
	}
	r, err := store.Observe(id, evaluationObservation(snapshot))
	if err != nil {
		return err
	}
	if r == nil || r.Status != "running" {
		return m.finishEvaluation(ctx, id)
	}
	return nil
}

// EvaluationQuotaExhausted permits the explicitly selected paid-credit mode,
// while short-window limits and actual upstream quota rejections remain stops.
func (m *Manager) EvaluationQuotaExhausted(id string, snapshot codexquota.Snapshot) bool {
	if !snapshot.LimitReached || !snapshot.WeeklyExhaustedOnly || snapshot.CreditBalance == nil || *snapshot.CreditBalance <= 0 {
		return snapshot.LimitReached
	}
	m.mu.RLock()
	a := m.auths[id]
	active := EvaluationEnabled(a)
	var rejected bool
	if a != nil {
		rejected = isConfirmedQuotaError(a.LastError)
	}
	m.mu.RUnlock()
	if !active || rejected {
		return snapshot.LimitReached
	}
	store, err := m.EvaluationStore()
	if err != nil {
		return snapshot.LimitReached
	}
	r, err := store.Active(id)
	return !(err == nil && r != nil && r.Config.Mode == "credits")
}

func (m *Manager) finishEvaluation(ctx context.Context, id string) error {
	m.mu.Lock()
	a := m.auths[id]
	if a == nil {
		m.mu.Unlock()
		return nil
	}
	copy := a.Clone()
	copy.Metadata[evaluationKey] = false
	copy.Metadata[AttributeSchedulingLock] = false
	restoreEvaluationQuotaStop(copy)
	ApplySchedulingAttributesFromMetadata(copy)
	if err := m.persist(ctx, copy); err != nil {
		m.mu.Unlock()
		return err
	}
	m.auths[id] = copy
	m.mu.Unlock()
	m.publishStandbyCards(id)
	return nil
}

func restoreEvaluationQuotaStop(a *Auth) {
	if snapshot, ok := codexquota.DefaultStore().Latest(a.Index, a.ID); ok && snapshot.LimitReached {
		until := snapshot.LimitResetAt
		if !until.After(time.Now()) {
			until = time.Now().Add(2 * time.Hour)
		}
		a.Quota = QuotaState{Exceeded: true, Reason: "usage_limit_reached", NextRecoverAt: until}
		a.Unavailable = true
		a.NextRetryAfter = until
	}
}

// prepareEvaluation runs after plugins and immediately before executor translation.
// Both the original payload and translated request receive the same forced model.
func (m *Manager) prepareEvaluation(ctx context.Context, a *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (context.Context, cliproxyexecutor.Request, cliproxyexecutor.Options, func(), error) {
	done := func() {}
	if !EvaluationEnabled(a) {
		return ctx, req, opts, done, nil
	}
	store, err := m.EvaluationStore()
	if err != nil {
		return ctx, req, opts, done, err
	}
	r, err := store.BeginContext(ctx, a.ID)
	if err != nil {
		return ctx, req, opts, done, err
	}
	if r == nil {
		if err = m.finishEvaluation(ctx, a.ID); err != nil {
			return ctx, req, opts, done, err
		}
		return ctx, req, opts, done, nil
	}
	var end sync.Once
	done = func() {
		end.Do(func() {
			if err := store.End(a.ID); err != nil {
				log.WithError(err).WithField("card_id", a.ID).Error("card_evaluation_request_end_failed")
			}
			m.refreshEvaluationQuota(a.ID, store.PendingBoundary(a.ID))
		})
	}
	model, level := r.Current.Model, r.Current.Reasoning
	resolved, _, _ := m.preparedExecutionModelsWithAlias(a, model)
	if len(resolved) != 1 {
		done()
		return ctx, req, opts, func() {}, errors.New("evaluation model mapping changed")
	}
	model = thinking.ParseSuffix(resolved[0]).ModelName
	force := func(body []byte) ([]byte, error) {
		if len(body) == 0 {
			return body, nil
		}
		var e error
		for _, pair := range [][2]string{{"model", model}, {"reasoning.effort", level}} {
			body, e = sjson.SetBytes(body, pair[0], pair[1])
			if e != nil {
				return nil, e
			}
		}
		return body, nil
	}
	req.Payload, err = force(req.Payload)
	if err != nil {
		done()
		return ctx, req, opts, func() {}, err
	}
	opts.OriginalRequest, err = force(opts.OriginalRequest)
	if err != nil {
		done()
		return ctx, req, opts, func() {}, err
	}
	req.Model = model + "(" + level + ")"
	metadata := make(map[string]any, len(opts.Metadata)+2)
	for k, v := range opts.Metadata {
		metadata[k] = v
	}
	metadata[cliproxyexecutor.RequestedModelMetadataKey] = req.Model
	metadata[cliproxyexecutor.ReasoningEffortMetadataKey] = level
	opts.Metadata = metadata
	ctx = usage.WithReasoningEffort(ctx, level)
	ctx = usage.WithEvaluationParameters(ctx, model, level)
	ctx = usage.WithSynchronousObserver(ctx, func(record usage.Record) {
		if record.AuthID != "" && record.AuthID != a.ID {
			return
		}
		tokens := cardeval.Tokens{Input: record.Detail.InputTokens, Output: record.Detail.OutputTokens, Cached: record.Detail.CachedTokens}
		if err := store.Record(a.ID, r.ID, r.Current.Number, tokens, record.Failed, time.Now().UTC()); err != nil {
			log.WithError(err).WithField("card_id", a.ID).Error("card_evaluation_usage_persist_failed")
		}
	})
	return ctx, req, opts, done, nil
}

func trackEvaluationStream(ctx context.Context, result *cliproxyexecutor.StreamResult, done func()) *cliproxyexecutor.StreamResult {
	if result == nil {
		done()
		return result
	}
	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		defer done()
		for chunk := range result.Chunks {
			select {
			case out <- chunk:
			case <-ctx.Done():
				for range result.Chunks {
				}
				return
			}
		}
	}()
	return &cliproxyexecutor.StreamResult{Headers: result.Headers, Chunks: out}
}
