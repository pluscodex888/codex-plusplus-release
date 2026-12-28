package auth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	log "github.com/sirupsen/logrus"
)

func (s *authScheduler) configureAdmissionDatabase(cfg *internalconfig.Config, policy AdmissionConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishBindingViewLocked()
	if s.admission != nil && s.admission.backend != nil {
		return
	}
	path := strings.TrimSpace(cfg.Routing.AdmissionDatabasePath)
	if path == "" && strings.TrimSpace(cfg.AuthDir) != "" {
		path = filepath.Join(cfg.AuthDir, ".routing", "admission.sqlite")
	}
	if path == "" {
		// An embedded SDK may intentionally use an in-memory test store. The server
		// always resolves AuthDir before installing its runtime config.
		return
	}
	store, err := NewPersistentAdmissionStore(path, policy, cfg.Routing.UserLevelMatching)
	if err != nil {
		s.admissionErr = err
		log.WithError(err).Error("admission_database_initialization_failed")
		return
	}
	s.admission = store
	s.admissionErr = nil
}

func (s *MemoryAdmissionStore) CurrentPolicy(fallback AdmissionConfig, matching bool) (AdmissionConfig, bool, error) {
	policy, enabled, _, err := s.currentPolicySnapshot(fallback, matching)
	return policy, enabled, err
}

// SetPoolPolicy persists the bounded card-pool override without changing the
// legacy/default policy or resetting assignments in other pools.
func (s *MemoryAdmissionStore) SetPoolPolicy(pool string, cfg AdmissionConfig) error {
	pool = normalizeAdmissionPool(pool)
	if pool == "default" {
		return s.SetPolicy(cfg, s.matching)
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	return s.routingTransaction(time.Now(), AdmissionConfig{}, func(state *admissionState) error {
		if state.Policies == nil {
			state.Policies = make(map[string]AdmissionConfig)
		}
		state.Policies[pool] = cfg.normalized()
		return nil
	})
}

func (s *MemoryAdmissionStore) currentPolicySnapshot(fallback AdmissionConfig, matching bool) (AdmissionConfig, bool, uint64, error) {
	return s.currentPolicySnapshotContext(context.Background(), fallback, matching)
}

func (s *MemoryAdmissionStore) currentPolicySnapshotContext(ctx context.Context, fallback AdmissionConfig, matching bool) (AdmissionConfig, bool, uint64, error) {
	if s.backend == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.routing != nil && s.routing.Managed {
			matching = s.routing.Policy.Enabled
		}
		return fallback.normalized(), matching, s.assignmentEpoch, nil
	}
	snapshot, err := s.backend.readSnapshot(ctx)
	if err != nil {
		return fallback, false, 0, err
	}
	if snapshot.data.Routing.Managed {
		return snapshot.data.Policy, snapshot.data.Routing.Policy.Enabled, snapshot.data.AssignmentEpoch, nil
	}
	return snapshot.data.Policy, snapshot.data.Matching, snapshot.data.AssignmentEpoch, nil
}

func (m *Manager) SetAdmissionPolicy(cfg AdmissionConfig, matching bool) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if m == nil || m.scheduler == nil {
		return errors.New("admission scheduler is unavailable")
	}
	m.scheduler.mu.Lock()
	defer m.scheduler.mu.Unlock()
	if m.scheduler.admissionErr != nil {
		return m.scheduler.admissionErr
	}
	if err := m.scheduler.admission.SetPolicy(cfg, matching, m.scheduler.userMatching); err != nil {
		return err
	}
	m.scheduler.admissionCfg = cfg
	m.scheduler.userMatching = matching
	if m.scheduler.affinity != nil {
		m.scheduler.affinity.setUserLevelMatching(matching)
	}
	return nil
}

func (m *Manager) AdmissionPolicy() (AdmissionConfig, bool, error) {
	if m == nil || m.scheduler == nil {
		return AdmissionConfig{}, false, errors.New("admission scheduler is unavailable")
	}
	m.scheduler.mu.Lock()
	defer m.scheduler.mu.Unlock()
	if m.scheduler.admissionErr != nil {
		return AdmissionConfig{}, false, m.scheduler.admissionErr
	}
	return m.scheduler.admission.CurrentPolicy(m.scheduler.admissionCfg, m.scheduler.userMatching)
}

// AdmissionPolicyForPool reports the same effective policy used by allocation.
// An omitted pool keeps the legacy default-pool behavior.
func (m *Manager) AdmissionPolicyForPool(pool string) (AdmissionConfig, bool, error) {
	return m.AdmissionPolicyForPoolContext(context.Background(), pool)
}

// AdmissionPolicyForPoolContext is the cancellable read-side policy lookup
// used by request-bound routing status calls. It shares the same immutable
// snapshot as allocation without waiting behind a cleanup transaction.
func (m *Manager) AdmissionPolicyForPoolContext(ctx context.Context, pool string) (AdmissionConfig, bool, error) {
	if m == nil || m.scheduler == nil {
		return AdmissionConfig{}, false, errors.New("admission scheduler is unavailable")
	}
	policy, matching, _, err := m.scheduler.admissionPolicySnapshotForPoolContext(ctx, pool)
	return policy, matching, err
}

func (s *authScheduler) admissionPolicySnapshotForPool(pool string) (AdmissionConfig, bool, uint64, error) {
	return s.admissionPolicySnapshotForPoolContext(context.Background(), pool)
}

func (s *authScheduler) admissionPolicySnapshotForPoolContext(ctx context.Context, pool string) (AdmissionConfig, bool, uint64, error) {
	pool = normalizeAdmissionPool(pool)
	s.mu.Lock()
	if s.admissionErr != nil {
		err := s.admissionErr
		s.mu.Unlock()
		return AdmissionConfig{}, false, 0, err
	}
	store, fallback, userMatching := s.admission, s.admissionCfg, s.userMatching
	override, hasOverride := s.poolAdmissionCfg[pool]
	overrideMatching := s.poolUserMatching[pool]
	s.mu.Unlock()
	if store == nil {
		return AdmissionConfig{}, false, 0, errors.New("admission scheduler is unavailable")
	}
	policy, matching, epoch, err := store.currentPolicySnapshotContext(ctx, fallback, userMatching)
	if err != nil {
		return policy, matching, epoch, err
	}
	if hasOverride {
		policy, matching = override, overrideMatching
	}
	return policy, matching, epoch, nil
}

// ConsumeRoutingNonce shares replay rejection with every process using the pool.
func (m *Manager) ConsumeRoutingNonce(nonce string, expiry int64) bool {
	if m == nil || m.scheduler == nil {
		return false
	}
	m.scheduler.mu.Lock()
	store := m.scheduler.admission
	m.scheduler.mu.Unlock()
	if store == nil || store.backend == nil {
		return false
	}
	db := store.backend.db
	if _, err := db.Exec("DELETE FROM routing_level_nonces WHERE expires_at < ?", time.Now().Unix()); err != nil {
		return false
	}
	result, err := db.Exec("INSERT OR IGNORE INTO routing_level_nonces (nonce,expires_at) VALUES (?,?)", nonce, expiry)
	if err != nil {
		return false
	}
	count, err := result.RowsAffected()
	return err == nil && count == 1
}
