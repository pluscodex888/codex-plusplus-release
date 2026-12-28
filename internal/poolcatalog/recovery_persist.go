package poolcatalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
)

// RecoveryCheckpoint contains no request/response body, URL, authorization
// header or credential value. Digests and stable runtime credential IDs are
// internal identity material, never exposed through the public model catalog.
type RecoveryCheckpoint struct {
	SchemaVersion int                  `json:"schema_version"`
	Evidence      []ModelEvidence      `json:"evidence"`
	Accepted      []AcceptedModel      `json:"accepted"`
	Proofs        poolproof.Checkpoint `json:"proofs"`
}

type recoveryEnvelope struct {
	SHA256  string          `json:"sha256"`
	Payload json.RawMessage `json:"payload"`
}

// RecoveryJournal is control-plane-only. Save serializes writes independently
// of request, proof, scheduler, health and management locks. The caller invokes
// it from its bounded background persistence worker, never from an HTTP body.
type RecoveryJournal struct {
	mu   sync.Mutex
	path string
}

func NewRecoveryJournal(path string) *RecoveryJournal {
	return &RecoveryJournal{path: strings.TrimSpace(path)}
}

func validateRecoveryCheckpoint(snapshot RecoveryCheckpoint) error {
	invalid := errors.New("pool_recovery_checkpoint_invalid")
	if snapshot.SchemaVersion != 1 || len(snapshot.Evidence) > 32768 || len(snapshot.Accepted) > 4096 {
		return invalid
	}
	if err := poolproof.ValidateCheckpoint(snapshot.Proofs); err != nil {
		return invalid
	}
	seen := map[[2]string]bool{}
	for _, e := range snapshot.Evidence {
		key := [2]string{e.ProviderID, e.UpstreamModel}
		if e.ProviderID == "" || e.UpstreamModel == "" || e.ConfigFingerprint == "" || e.Revision == "" || e.ObservedAt.IsZero() || !e.ExpiresAt.After(e.ObservedAt) || seen[key] {
			return invalid
		}
		seen[key] = true
		switch e.Source {
		case "successful_request", "explicit_validation", "models_list", "channel_inventory":
		default:
			return invalid
		}
	}
	seen = map[[2]string]bool{}
	for _, a := range snapshot.Accepted {
		key := [2]string{a.ProviderID, a.UpstreamModel}
		if a.ProviderID == "" || a.UpstreamModel == "" || a.ConfigFingerprint == "" || a.EvidenceRevision == "" || a.CanonicalModel == "" || a.BillingModel == "" || a.Brand == "" || a.WireProtocol == "" || !hasTaskCapability(a.Capabilities) || seen[key] {
			return invalid
		}
		seen[key] = true
	}
	return nil
}

func (j *RecoveryJournal) Load() (RecoveryCheckpoint, error) {
	if j == nil || j.path == "" {
		return RecoveryCheckpoint{}, errors.New("pool_recovery_path_unconfigured")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	file, err := os.Open(j.path)
	if os.IsNotExist(err) {
		return RecoveryCheckpoint{SchemaVersion: 1, Proofs: poolproof.Checkpoint{SchemaVersion: 1}}, nil
	}
	if err != nil {
		return RecoveryCheckpoint{}, errors.New("pool_recovery_read_failed")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, (32<<20)+1))
	if err != nil || len(raw) > 32<<20 {
		return RecoveryCheckpoint{}, errors.New("pool_recovery_read_failed")
	}
	var envelope recoveryEnvelope
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&envelope) != nil || decoder.Decode(new(any)) != io.EOF {
		return RecoveryCheckpoint{}, errors.New("pool_recovery_checkpoint_invalid")
	}
	digest := sha256.Sum256(envelope.Payload)
	if hex.EncodeToString(digest[:]) != envelope.SHA256 {
		return RecoveryCheckpoint{}, errors.New("pool_recovery_digest_mismatch")
	}
	var snapshot RecoveryCheckpoint
	decoder = json.NewDecoder(bytes.NewReader(envelope.Payload))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&snapshot) != nil || decoder.Decode(new(any)) != io.EOF {
		return RecoveryCheckpoint{}, errors.New("pool_recovery_checkpoint_invalid")
	}
	if err := validateRecoveryCheckpoint(snapshot); err != nil {
		return RecoveryCheckpoint{}, err
	}
	return snapshot, nil
}

func (j *RecoveryJournal) Save(snapshot RecoveryCheckpoint) error {
	if j == nil || j.path == "" {
		return errors.New("pool_recovery_path_unconfigured")
	}
	if err := validateRecoveryCheckpoint(snapshot); err != nil {
		return err
	}
	// UnavailableReason is a diagnostic hint, not evidence. Unknown errors may
	// contain upstream body text; omit them entirely from the durable metadata.
	snapshot.Evidence = append([]ModelEvidence(nil), snapshot.Evidence...)
	for i := range snapshot.Evidence {
		snapshot.Evidence[i].UnavailableReason = ""
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return errors.New("pool_recovery_encode_failed")
	}
	digest := sha256.Sum256(payload)
	raw, err := json.Marshal(recoveryEnvelope{SHA256: hex.EncodeToString(digest[:]), Payload: payload})
	if err != nil || len(raw) > 32<<20 {
		return errors.New("pool_recovery_encode_failed")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if err = os.MkdirAll(filepath.Dir(j.path), 0700); err != nil {
		return errors.New("pool_recovery_write_failed")
	}
	file, err := os.OpenFile(j.path+".next", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return errors.New("pool_recovery_write_failed")
	}
	_, writeErr := file.Write(raw)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return errors.New("pool_recovery_write_failed")
	}
	if err = os.Rename(j.path+".next", j.path); err != nil {
		return errors.New("pool_recovery_publish_failed")
	}
	return nil
}
