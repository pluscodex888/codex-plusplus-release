package auth

// Runtime pool recovery is deliberately kept off the model request path. A
// successful native completion is useful evidence for the next process, but a
// slow or failed filesystem write must never hold an admission or scheduler
// lock and must never turn a completed response into a failed response.

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
)

type poolRecoverySink struct {
	journal *poolcatalog.RecoveryJournal
	queue   chan poolcatalog.ModelEvidence
	stop    chan struct{}
	done    chan struct{}

	mu       sync.RWMutex
	writeMu  sync.Mutex // Control-plane/worker only; never acquired by a request.
	save     func(poolcatalog.RecoveryCheckpoint) error
	stopOnce sync.Once
	cfg      *config.Config
	catalog  poolcatalog.Snapshot
	evidence map[[2]string]poolcatalog.ModelEvidence
	lastErr  error
	dropped  atomic.Uint64
	writing  atomic.Bool
}

func newPoolRecoverySink(path string, cfg *config.Config, catalog poolcatalog.Snapshot) *poolRecoverySink {
	s := &poolRecoverySink{
		journal:  poolcatalog.NewRecoveryJournal(path),
		queue:    make(chan poolcatalog.ModelEvidence, 64),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
		cfg:      cfg.CloneForRuntime(),
		catalog:  catalog,
		evidence: make(map[[2]string]poolcatalog.ModelEvidence),
	}
	s.save = s.journal.Save
	if saved, err := s.journal.Load(); err == nil {
		for _, e := range saved.Evidence {
			s.evidence[[2]string{e.ProviderID, e.UpstreamModel}] = e
		}
	}
	go s.run()
	return s
}

func (s *poolRecoverySink) run() {
	defer close(s.done)
	for {
		select {
		case e := <-s.queue:
			s.persist(e)
		case <-s.stop:
			// Drain evidence already accepted before shutdown. New requests are
			// stopped by the runtime before this sink is closed, and enqueue is
			// bounded, so this cannot turn shutdown into an unbounded wait.
			for {
				select {
				case e := <-s.queue:
					s.persist(e)
				default:
					return
				}
			}
		}
	}
}

func (s *poolRecoverySink) update(cfg *config.Config, catalog poolcatalog.Snapshot) {
	if s == nil || cfg == nil {
		return
	}
	copyConfig := cfg.CloneForRuntime()
	s.mu.Lock()
	s.cfg = copyConfig
	s.catalog = catalog
	s.mu.Unlock()
}

func (s *poolRecoverySink) enqueue(e poolcatalog.ModelEvidence) {
	if s == nil || e.ProviderID == "" || e.UpstreamModel == "" {
		return
	}
	s.enqueueEvent(e)
}

func (s *poolRecoverySink) enqueueEvent(e poolcatalog.ModelEvidence) {
	select {
	case s.queue <- e:
	default:
		// A full queue is a visible deferred persistence failure, never a reason
		// to block or fail the model response.
		s.dropped.Add(1)
		s.mu.Lock()
		s.lastErr = errPoolRecoveryQueueFull
		s.mu.Unlock()
	}
}

func (s *poolRecoverySink) enqueueSuccess(stage poolrouting.Stage, completion poolproof.Completion) {
	if s == nil {
		return
	}
	s.mu.RLock()
	cfg, catalog := s.cfg, s.catalog
	s.mu.RUnlock()
	evidence, ok := poolLeafRecoveryEvidence(cfg, catalog, stage, completion, time.Now().UTC())
	if ok {
		s.enqueue(evidence)
	}
}

func (s *poolRecoverySink) persist(e poolcatalog.ModelEvidence) {
	if e.ProviderID == "" {
		s.persistBatch(nil, poolcatalog.Snapshot{}, nil)
		return
	}
	s.persistBatch(nil, poolcatalog.Snapshot{}, []poolcatalog.ModelEvidence{e})
}

// Both successful-request and control-plane publications use this writer.
// The request-visible mutex protects only memory, never filesystem latency.
func (s *poolRecoverySink) persistBatch(cfg *config.Config, catalog poolcatalog.Snapshot, incoming []poolcatalog.ModelEvidence) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.writing.Store(true)
	defer s.writing.Store(false)
	if cfg != nil {
		s.update(cfg, catalog)
	}
	s.mu.RLock()
	currentConfig, currentCatalog := s.cfg, s.catalog
	next := make(map[[2]string]poolcatalog.ModelEvidence, len(s.evidence)+len(incoming))
	for key, item := range s.evidence {
		next[key] = item
	}
	s.mu.RUnlock()
	for _, item := range incoming {
		key := [2]string{item.ProviderID, item.UpstreamModel}
		if old, exists := next[key]; !exists || !item.ObservedAt.Before(old.ObservedAt) {
			item.Capabilities = append([]string(nil), item.Capabilities...)
			next[key] = item
		}
	}
	evidence := make([]poolcatalog.ModelEvidence, 0, len(next))
	for _, item := range next {
		evidence = append(evidence, item)
	}
	accepted := poolcatalog.AcceptedModels(currentConfig, currentCatalog, evidence)
	err := s.save(poolcatalog.RecoveryCheckpoint{
		SchemaVersion: 1,
		Evidence:      evidence,
		Accepted:      accepted,
		Proofs:        poolproof.Default.Checkpoint(),
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastErr = err
	if err == nil {
		s.evidence = next
	}
}

// PoolRecoveryState exposes bounded diagnostics without private paths, payloads
// or credentials. Dropped events remain visible after later writes succeed.
type PoolRecoveryState struct {
	Pending int    `json:"pending"`
	Writing bool   `json:"writing"`
	Dropped uint64 `json:"dropped"`
	Error   string `json:"error,omitempty"`
}

func (m *Manager) PoolRecoveryStatus() PoolRecoveryState {
	state := PoolRecoveryState{}
	if m == nil {
		return state
	}
	services := m.poolServices.Load()
	if services == nil || services.recoverySink == nil {
		return state
	}
	sink := services.recoverySink
	state.Pending, state.Writing, state.Dropped = len(sink.queue), sink.writing.Load(), sink.dropped.Load()
	if err := sink.status(); err != nil {
		state.Error = "pool_recovery_persistence_failed"
		if err == errPoolRecoveryQueueFull {
			state.Error = "pool_recovery_queue_full"
		}
	}
	return state
}

func (s *poolRecoverySink) status() error {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastErr
}

func (s *poolRecoverySink) evidenceSnapshot() []poolcatalog.ModelEvidence {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]poolcatalog.ModelEvidence, 0, len(s.evidence))
	for _, e := range s.evidence {
		e.Capabilities = append([]string(nil), e.Capabilities...)
		result = append(result, e)
	}
	return result
}

func (s *poolRecoverySink) close() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() { close(s.stop) })
	<-s.done
}

// recoverPoolEvidence validates persisted successful completions against the
// current exact catalog and the credentials still present in this process. It
// never extends an expiry, invents a model, or turns a stale record into an
// ordinary catalog observation.
func (m *Manager) recoverPoolEvidence(cfg *config.Config, catalog poolcatalog.Snapshot, saved poolcatalog.RecoveryCheckpoint, now time.Time) []poolcatalog.ModelEvidence {
	if m == nil || cfg == nil || len(saved.Accepted) == 0 || len(saved.Evidence) == 0 {
		return nil
	}
	byEvidence := make(map[[2]string]poolcatalog.ModelEvidence, len(saved.Evidence))
	for _, e := range saved.Evidence {
		byEvidence[[2]string{e.ProviderID, e.UpstreamModel}] = e
	}
	currentBindings := make(map[string][]poolproof.Binding)
	for _, auth := range m.List() {
		if auth != nil && IsConfigAPIKeyAuth(auth) && !auth.Disabled {
			id := auth.Attributes["pool_provider_id"]
			currentBindings[id] = append(currentBindings[id], poolproof.Binding{ProviderID: id, Fingerprint: auth.Attributes["pool_provider_fingerprint"], CredentialID: auth.ID, Protocol: auth.Attributes["pool_wire_protocol"]})
		}
	}
	var recovered []poolcatalog.ModelEvidence
	for _, accepted := range saved.Accepted {
		old, ok := byEvidence[[2]string{accepted.ProviderID, accepted.UpstreamModel}]
		if !ok {
			continue
		}
		var provider *poolcatalog.Provider
		var model *poolcatalog.Model
		for i := range catalog.Providers {
			if catalog.Providers[i].ID != accepted.ProviderID {
				continue
			}
			provider = &catalog.Providers[i]
			for j := range provider.Models {
				if provider.Models[j].UpstreamModel == accepted.UpstreamModel {
					model = &provider.Models[j]
					break
				}
			}
			break
		}
		if provider == nil || model == nil || !model.Selectable || model.ExpiresAt.IsZero() || !model.ExpiresAt.After(now) {
			continue
		}
		current := old
		current.CanonicalModel = model.CanonicalModel
		current.Brand = model.Brand
		current.WireProtocol = provider.WireProtocol
		current.BillingModel = model.BillingModel
		current.ConfigFingerprint = poolcatalog.ProviderFingerprint(cfg, provider.ID)
		current.Revision = catalog.Revision
		current.PriceRevision = model.PriceRevision
		current.PriceKnown = model.PriceRevision != "" && model.BillingModel != ""
		current.ExpiresAt = model.ExpiresAt
		if old.ExpiresAt.Before(current.ExpiresAt) {
			current.ExpiresAt = old.ExpiresAt
		}
		current.Available = true
		current.Complete = true
		current.UnavailableReason = ""
		current.Source = "successful_request"
		bindings := currentBindings[accepted.ProviderID]
		check := poolcatalog.CheckRecovery(accepted, current, bindings, poolproof.Default, now)
		if !check.Eligible {
			continue
		}
		current.Capabilities = append([]string(nil), check.Capabilities...)
		recovered = append(recovered, current)
	}
	return recovered
}

var errPoolRecoveryQueueFull = poolRecoveryError("pool_recovery_queue_full")

type poolRecoveryError string

func (e poolRecoveryError) Error() string { return string(e) }

func poolLeafRecoveryEvidence(cfg *config.Config, catalog poolcatalog.Snapshot, stage poolrouting.Stage, completion poolproof.Completion, now time.Time) (poolcatalog.ModelEvidence, bool) {
	if cfg == nil || stage.Pool != poolrouting.Virtual || !completion.Complete || completion.Failed || completion.RequestSequence == 0 || completion.ProviderID == "" || completion.CredentialID == "" || completion.UpstreamModel == "" {
		return poolcatalog.ModelEvidence{}, false
	}
	if completion.ProviderID != stage.ProviderID || completion.UpstreamModel != stage.UpstreamModel {
		return poolcatalog.ModelEvidence{}, false
	}
	for _, provider := range catalog.Providers {
		if provider.ID != stage.ProviderID {
			continue
		}
		for _, model := range provider.Models {
			if model.UpstreamModel != stage.UpstreamModel || !model.Selectable || model.CanonicalModel == "" || model.BillingModel == "" || model.PriceRevision == "" || model.ExpiresAt.IsZero() || !model.ExpiresAt.After(now) {
				continue
			}
			if completion.Fingerprint != poolcatalog.ProviderFingerprint(cfg, provider.ID) {
				return poolcatalog.ModelEvidence{}, false
			}
			if len(completion.Capabilities) == 0 {
				return poolcatalog.ModelEvidence{}, false
			}
			expires := model.ExpiresAt
			if stage.ExpiresAt.Before(expires) && stage.ExpiresAt.After(now) {
				expires = stage.ExpiresAt
			}
			return poolcatalog.ModelEvidence{
				ProviderID: provider.ID, UpstreamModel: model.UpstreamModel,
				CanonicalModel: model.CanonicalModel, Brand: model.Brand,
				WireProtocol:      provider.WireProtocol,
				ConfigFingerprint: poolcatalog.ProviderFingerprint(cfg, provider.ID),
				Source:            "successful_request", Revision: catalog.Revision,
				ObservedAt: now, ExpiresAt: expires, Available: true,
				Capabilities: append([]string(nil), completion.Capabilities...),
				PriceKnown:   true, BillingModel: model.BillingModel,
				PriceRevision: model.PriceRevision, Complete: true,
				VerifiedMapping: true,
			}, true
		}
	}
	return poolcatalog.ModelEvidence{}, false
}
