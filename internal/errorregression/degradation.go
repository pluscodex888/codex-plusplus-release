package errorregression

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// DegradationMetadata describes an authorized lossy recovery, not a successful
// regression. Scope is the digest of the authenticated owner/session/branch.
// Fragments are short-lived private evidence; they must never enter a log.
type DegradationMetadata struct {
	RequestID      string            `json:"request_id"`
	Model          string            `json:"model,omitempty"`
	Channel        string            `json:"channel,omitempty"`
	Provider       string            `json:"provider,omitempty"`
	Stage          string            `json:"stage"`
	Reason         string            `json:"reason"`
	Scope          string            `json:"scope,omitempty"`
	SourceRevision int64             `json:"source_revision,omitempty"`
	SourceEpoch    int64             `json:"source_epoch,omitempty"`
	RemovedIndexes []int             `json:"removed_indexes,omitempty"`
	Fragments      []json.RawMessage `json:"-"`
	identity       registeredIdentity
}

type DegradationReceipt struct {
	ID      string `json:"id"`
	Path    string `json:"context_path"`
	Created int64  `json:"created_at"`
	Expires int64  `json:"expires_at"`
	Indexed bool   `json:"indexed"`
}

type degradationManifest struct {
	Version      int    `json:"version"`
	Case         Case   `json:"case"`
	ArchiveSHA   string `json:"archive_sha256"`
	ArchiveBytes int64  `json:"archive_bytes"`
	Indexed      bool   `json:"indexed"`
}

var errNotDegradationArchive = errors.New("not a degradation archive")

const (
	degradationOrphanScanLimit    = 16
	degradationOrphanScanDuration = 250 * time.Millisecond
)

// RecordDegradation closes and syncs the evidence BEFORE the caller discards
// history. An unavailable SQL index leaves a durable manifest for reconciliation
// and returns Indexed=false. Any error means the caller has no durable receipt.
// A later successful response never removes or marks this independent case passed.
func RecordDegradation(ctx context.Context, code string, original, projected []byte, metadata DegradationMetadata) (DegradationReceipt, error) {
	store := Default
	metadata.identity = registeredIdentityFromContext(ctx)
	if recorder := Get(ctx); recorder != nil {
		recorder.mu.Lock()
		store = recorder.store
		if metadata.identity.userID == "" {
			metadata.identity = identityFromCase(recorder.entry)
		}
		if metadata.RequestID == "" {
			metadata.RequestID = recorder.entry.RequestID
		}
		if metadata.Model == "" {
			metadata.Model = recorder.attemptModel
		}
		if metadata.Channel == "" {
			metadata.Channel = recorder.attemptChannel
		}
		recorder.mu.Unlock()
	}
	if store == nil {
		return DegradationReceipt{}, errors.New("degradation_archive_unavailable")
	}
	return store.recordDegradation(code, original, projected, metadata)
}

func degradationDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func (s *Store) degradationPath(id string) string {
	return filepath.Join(s.root, "degraded", id+".json")
}

func (s *Store) recordDegradation(code string, original, projected []byte, metadata DegradationMetadata) (DegradationReceipt, error) {
	// Native projections can precede executor metadata. Their explicit physical
	// provider is known even when no caller channel has been selected yet.
	if metadata.Channel == "" {
		metadata.Channel = metadata.Provider
	}
	if metadata.RequestID == "" || len(metadata.RequestID) > 128 || code == "" || len(code) > 256 ||
		len(metadata.Stage) > 128 || len(metadata.Reason) > 256 || len(metadata.Scope) > 128 ||
		len(metadata.Model) > 256 || len(metadata.Channel) > 256 || len(metadata.Provider) > 256 || len(metadata.RemovedIndexes) > 10000 ||
		len(metadata.Fragments) > 10000 || len(original) == 0 || len(projected) == 0 {
		return DegradationReceipt{}, errors.New("degradation_evidence_invalid")
	}
	if metadata.Stage == "" {
		metadata.Stage = "history_degradation"
	}
	bytes := int64(len(original)) + int64(len(projected))
	for _, fragment := range metadata.Fragments {
		bytes += int64(len(fragment))
	}
	// Base64 expands raw evidence by 4/3; reserve event/manifest overhead too.
	if bytes > (maxCaptureBytes-(1<<20))*3/4 {
		return DegradationReceipt{}, errors.New("degradation_evidence_too_large")
	}
	identity, _ := json.Marshal([]string{s.service, metadata.RequestID, metadata.Scope, code, degradationDigest(original), degradationDigest(projected)})
	id := degradationDigest(identity)[:32]
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := s.degradationTargetID(id, metadata)
	if err != nil {
		return DegradationReceipt{}, err
	}
	manifestPath := s.degradationPath(id)
	var manifest degradationManifest
	if raw, err := readDegradationManifest(manifestPath); err == nil {
		manifest = raw
		if err = s.validateDegradationManifest(id, manifest); err != nil {
			return DegradationReceipt{}, err
		}
		if manifest.Case.Expires <= s.now().Unix() {
			return DegradationReceipt{}, errors.New("degradation_evidence_expired")
		}
		if err = verifyDegradationArchive(manifest.Case.Path, manifest.ArchiveSHA); err != nil {
			return DegradationReceipt{}, err
		}
	} else if !os.IsNotExist(err) {
		return DegradationReceipt{}, err
	} else {
		// Crash between publishing the sealed file and its manifest: the first
		// event contains the original metadata/time, so recovery does not renew TTL.
		if existing, readErr := s.recoverDegradationArchive(id); readErr == nil {
			manifest = existing
			if manifest.Case.Expires <= s.now().Unix() {
				return DegradationReceipt{}, errors.New("degradation_evidence_expired")
			}
		} else if !os.IsNotExist(readErr) {
			return DegradationReceipt{}, readErr
		} else {
			manifest, err = s.writeDegradationArchive(id, code, original, projected, metadata)
			if err != nil {
				return DegradationReceipt{}, err
			}
		}
		if err = s.writeDegradationManifest(manifest); err != nil {
			return DegradationReceipt{}, err
		}
	}
	indexed := s.indexDegradation(manifest.Case) == nil
	if manifest.Indexed != indexed {
		manifest.Indexed = indexed
		if err := s.writeDegradationManifest(manifest); err != nil {
			// The already-synced false manifest remains sufficient for replaying
			// a SQL insert. Do not lose a valid spool receipt after index success.
			if !indexed {
				return DegradationReceipt{}, err
			}
		}
	}
	if !indexed {
		log.Printf("error_regression_degradation_index_pending id=%q", id)
	}
	return DegradationReceipt{ID: id, Path: manifest.Case.Path, Created: manifest.Case.Created, Expires: manifest.Case.Expires, Indexed: indexed}, nil
}

// Keep an existing target's legacy ID, bytes, claim and retention. Only another
// target with the same original/projected bodies gets a separate namespace.
// The header chooses a namespace; normal archive/manifest validation below
// remains responsible for accepting the selected receipt.
func (s *Store) degradationTargetID(legacyID string, metadata DegradationMetadata) (string, error) {
	st, err := os.Lstat(s.path(legacyID))
	if os.IsNotExist(err) {
		return legacyID, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > captureReservation {
		return "", errors.New("degradation_archive_changed")
	}
	f, err := os.Open(s.path(legacyID))
	if os.IsNotExist(err) {
		return legacyID, nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	zip, err := gzip.NewReader(f)
	if err != nil {
		return "", errors.New("degradation_archive_changed")
	}
	defer zip.Close()
	header, err := bufio.NewReaderSize(zip, 256<<10).ReadSlice('\n')
	if err != nil {
		return "", errors.New("degradation_archive_changed")
	}
	var first struct {
		Stage string `json:"stage"`
		Data  struct {
			Schema       string              `json:"schema"`
			Case         Case                `json:"case"`
			Metadata     DegradationMetadata `json:"metadata"`
			OriginalSHA  string              `json:"original_sha256"`
			ProjectedSHA string              `json:"projected_sha256"`
		} `json:"data"`
	}
	if json.Unmarshal(header, &first) != nil || first.Stage != "degradation" || first.Data.Schema != "error-regression.degradation.v1" || first.Data.Case.ID != legacyID {
		return "", errors.New("degradation_archive_changed")
	}
	old := first.Data.Metadata
	identity, _ := json.Marshal([]string{s.service, old.RequestID, old.Scope, first.Data.Case.Code, first.Data.OriginalSHA, first.Data.ProjectedSHA})
	if degradationDigest(identity)[:32] != legacyID {
		return "", errors.New("degradation_archive_changed")
	}
	target := func(m DegradationMetadata) [4]string {
		channel := m.Channel
		if channel == "" {
			channel = m.Provider
		}
		return [4]string{m.Model, channel, m.Provider, m.Stage}
	}
	if target(old) == target(metadata) {
		return legacyID, nil
	}
	// A different target must not turn a damaged legacy archive into a new
	// namespace. Reuse its sealed manifest, or the existing crash recovery.
	manifest, err := readDegradationManifest(s.degradationPath(legacyID))
	if os.IsNotExist(err) {
		_, err = s.recoverDegradationArchive(legacyID)
	} else if err == nil {
		err = s.validateDegradationManifest(legacyID, manifest)
		if err == nil {
			err = verifyDegradationArchive(manifest.Case.Path, manifest.ArchiveSHA)
		}
	}
	if err != nil {
		return "", err
	}
	identity, _ = json.Marshal(struct {
		Namespace string    `json:"namespace"`
		LegacyID  string    `json:"legacy_id"`
		Target    [4]string `json:"target"`
	}{"degradation-target.v1", legacyID, target(metadata)})
	return degradationDigest(identity)[:32], nil
}

// Degradation archives share the same physical output budget as normal capture.
// Their enclosing writer settles all retained owned files before returning.
type degradationBudgetWriter struct {
	store    *Store
	file     *os.File
	reserved int64
	written  int64
}

func (w *degradationBudgetWriter) Write(p []byte) (int, error) {
	needed := w.written + int64(len(p)) - w.reserved
	if needed > 0 {
		if needed > captureReservation-w.reserved {
			return 0, errCaptureDiskBudget
		}
		extra := ((needed + captureInitialReservation - 1) / captureInitialReservation) * captureInitialReservation
		if extra > captureReservation-w.reserved {
			extra = needed
		}
		if !w.store.reserveBytes(extra) {
			extra = needed
			if !w.store.reserveBytes(extra) {
				return 0, errCaptureDiskBudget
			}
		}
		w.reserved += extra
	}
	n, err := w.file.Write(p)
	w.written += int64(n)
	return n, err
}

func (s *Store) writeDegradationArchive(id, code string, original, projected []byte, metadata DegradationMetadata) (degradationManifest, error) {
	now := s.now().Unix()
	c := Case{ID: id, Service: s.service, RequestID: metadata.RequestID, Stage: metadata.Stage, Status: "pending", Code: code,
		Path: s.path(id), Created: now, Expires: now + int64(Retention.Seconds()), Revision: 1, Updated: now,
		Model: metadata.Model, Channel: metadata.Channel, Notes: "degraded: original history archived before incompatible fragments were removed; regression pending"}
	if code == "tool_capability_degraded" {
		c.Notes = "degraded: original request and unsupported tool declarations archived; continued with compatible tools; capability regression pending"
	}
	metadata.identity.apply(&c)
	pending := filepath.Join(s.root, "pending", id+".jsonl.gz")
	f, err := os.OpenFile(pending, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return degradationManifest{}, err
	}
	budget := &degradationBudgetWriter{store: s, file: f}
	published := false
	defer func() {
		retained := int64(0)
		paths := []string{pending}
		if published {
			paths = append(paths, c.Path)
		}
		for _, path := range paths {
			if st, statErr := os.Lstat(path); statErr == nil && st.Mode().IsRegular() {
				retained += st.Size()
			}
		}
		s.diskUsed.Add(retained - budget.reserved)
	}()
	zip := gzip.NewWriter(budget)
	seq := 0
	encoder := json.NewEncoder(zip)
	event := func(stage string, data any) error {
		seq++
		return encoder.Encode(map[string]any{"sequence": seq, "stage": stage, "at": s.now().UTC(), "data": data})
	}
	err = event("degradation", map[string]any{"schema": "error-regression.degradation.v1", "disposition": "degraded", "case": c, "metadata": metadata,
		"original_sha256": degradationDigest(original), "projected_sha256": degradationDigest(projected), "fragments": len(metadata.Fragments), "delivery_state": "not_sent"})
	writeBody := func(stage string, body []byte) error {
		for len(body) > 0 {
			n := min(len(body), 64<<10)
			if e := event(stage, map[string]any{"raw_body_base64": base64.StdEncoding.EncodeToString(body[:n]), "source_bytes": n, "raw": true}); e != nil {
				return e
			}
			body = body[n:]
		}
		return nil
	}
	if err == nil {
		err = writeBody("degradation_original", original)
	}
	for index, fragment := range metadata.Fragments {
		if err != nil {
			break
		}
		err = event("degradation_fragment", map[string]any{"index": index, "sha256": degradationDigest(fragment), "bytes": len(fragment)})
		if err == nil {
			err = writeBody("degradation_fragment_body", fragment)
		}
	}
	if err == nil {
		err = writeBody("degradation_projected", projected)
	}
	if closeErr := zip.Close(); err == nil {
		err = closeErr
	}
	if syncErr := f.Sync(); err == nil {
		err = syncErr
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(pending)
		if errors.Is(err, errCaptureDiskBudget) {
			return degradationManifest{}, errors.New("degradation_archive_disk_budget")
		}
		return degradationManifest{}, errors.New("degradation_archive_write_failed")
	}
	// Hard-link publication is atomic and refuses to overwrite a second writer.
	if err = os.Link(pending, c.Path); err != nil {
		_ = os.Remove(pending)
		return degradationManifest{}, errors.New("degradation_archive_publish_failed")
	}
	published = true
	_ = os.Remove(pending)
	if err = syncDegradationDirectory(filepath.Dir(c.Path)); err != nil {
		return degradationManifest{}, err
	}
	return s.recoverDegradationArchive(id)
}

func readDegradationManifest(path string) (degradationManifest, error) {
	var value degradationManifest
	st, err := os.Lstat(path)
	if err != nil {
		return value, err
	}
	if !st.Mode().IsRegular() || st.Size() > 64<<10 {
		return value, errors.New("invalid degradation manifest")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return value, err
	}
	err = json.Unmarshal(raw, &value)
	return value, err
}

func (s *Store) validateDegradationManifest(id string, manifest degradationManifest) error {
	c := manifest.Case
	if manifest.Version != 1 || !validID.MatchString(id) || c.ID != id || c.Path != s.path(id) || c.Service != s.service || c.Created <= 0 ||
		c.Expires != c.Created+int64(Retention.Seconds()) || len(manifest.ArchiveSHA) != 64 || manifest.ArchiveBytes <= 0 || manifest.ArchiveBytes > captureReservation {
		return errors.New("invalid degradation manifest")
	}
	return nil
}

func (s *Store) recoverDegradationArchive(id string) (degradationManifest, error) {
	var manifest degradationManifest
	path := s.path(id)
	st, err := os.Lstat(path)
	if err != nil {
		return manifest, err
	}
	if !st.Mode().IsRegular() || st.Size() > captureReservation {
		return manifest, errors.New("invalid degradation archive")
	}
	f, err := os.Open(path)
	if err != nil {
		return manifest, err
	}
	defer f.Close()
	hasher := sha256.New()
	zip, err := gzip.NewReader(io.TeeReader(f, hasher))
	if err != nil {
		return manifest, err
	}
	defer zip.Close()
	reader := bufio.NewReaderSize(zip, 256<<10)
	header, err := reader.ReadSlice('\n')
	if err != nil {
		return manifest, errors.New("invalid degradation header")
	}
	var first struct {
		Stage string `json:"stage"`
		Data  struct {
			Schema string `json:"schema"`
			Case   Case   `json:"case"`
		} `json:"data"`
	}
	if json.Unmarshal(header, &first) != nil {
		return manifest, errors.New("invalid degradation header")
	}
	if first.Stage != "degradation" || first.Data.Schema != "error-regression.degradation.v1" {
		return manifest, errNotDegradationArchive
	}
	// Reading through EOF verifies the complete gzip trailer, not only a prefix.
	n, err := io.Copy(io.Discard, io.LimitReader(reader, maxCaptureBytes+1))
	if err != nil || n+int64(len(header)) > maxCaptureBytes {
		return manifest, errors.New("incomplete degradation archive")
	}
	manifest = degradationManifest{Version: 1, Case: first.Data.Case, ArchiveSHA: hex.EncodeToString(hasher.Sum(nil)), ArchiveBytes: st.Size()}
	return manifest, s.validateDegradationManifest(id, manifest)
}

func verifyDegradationArchive(path, digest string) error {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > captureReservation {
		return errors.New("degradation_archive_unavailable")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	hasher := sha256.New()
	if _, err = io.Copy(hasher, f); err != nil || hex.EncodeToString(hasher.Sum(nil)) != digest {
		return errors.New("degradation_archive_changed")
	}
	return nil
}

func (s *Store) writeDegradationManifest(manifest degradationManifest) error {
	path := s.degradationPath(manifest.Case.ID)
	raw, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	oldSize := int64(0)
	if st, e := os.Lstat(path); e == nil {
		if !st.Mode().IsRegular() {
			return errors.New("invalid degradation manifest")
		}
		oldSize = st.Size()
	} else if !os.IsNotExist(e) {
		return e
	}
	// Both old and temporary files exist until the atomic replacement succeeds.
	reserved := int64(len(raw))
	if !s.reserveBytes(reserved) {
		return errors.New("degradation_manifest_disk_budget")
	}
	f, err := os.CreateTemp(filepath.Dir(path), manifest.Case.ID+"-*.tmp")
	if err != nil {
		s.diskUsed.Add(-reserved)
		return err
	}
	temporary := f.Name()
	published := false
	defer func() {
		_ = os.Remove(temporary)
		if !published {
			retained := int64(0)
			if st, statErr := os.Lstat(temporary); statErr == nil && st.Mode().IsRegular() {
				retained = st.Size()
			}
			s.diskUsed.Add(retained - reserved)
		}
	}()
	_, err = f.Write(raw)
	if syncErr := f.Sync(); err == nil {
		err = syncErr
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.New("degradation_manifest_write_failed")
	}
	if err = os.Rename(temporary, path); err != nil {
		return err
	}
	published = true
	s.diskUsed.Add(-oldSize)
	return syncDegradationDirectory(filepath.Dir(path))
}

func syncDegradationDirectory(path string) error {
	// Windows rejects FlushFileBuffers on directory handles. All payload and
	// manifest handles are individually flushed; production Linux also fsyncs
	// the directory containing the atomic publication.
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func (s *Store) indexDegradation(c Case) error {
	if s.db == nil {
		return errors.New("degradation_index_unavailable")
	}
	if c.Expires <= s.now().Unix() {
		return errors.New("degradation_evidence_expired")
	}
	// Do not revive completed cases or reset claims/revisions during replay.
	_, err := s.db.Exec(`INSERT INTO error_regressions (`+columns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
		c.ID, c.Service, c.RequestID, c.Stage, c.Status, c.HTTPStatus, c.Code, c.Path, c.CaptureError, c.Created, c.Expires, c.Revision, c.Updated, c.Actor, c.Notes, c.Model, c.Channel, c.ClaimOwner, c.ClaimUntil,
		c.RegisteredEmail, c.RegisteredUserID, c.UserIDSource, c.AnswerUserID)
	if err != nil {
		return err
	}
	// A successful INSERT (including DO NOTHING) is not proof that this
	// archive is the row currently associated with the ID. Read back through
	// the normal expiry-aware lookup, without resetting review state or leases.
	stored, err := s.Get(c.ID)
	if err != nil {
		return fmt.Errorf("degradation_index_readback_failed: %w", err)
	}
	if stored.ID != c.ID || stored.Service != c.Service || stored.RequestID != c.RequestID ||
		stored.Stage != c.Stage || stored.HTTPStatus != c.HTTPStatus || stored.Code != c.Code ||
		stored.Path != c.Path || stored.CaptureError != c.CaptureError ||
		stored.Created != c.Created || stored.Expires != c.Expires ||
		stored.Model != c.Model || stored.Channel != c.Channel ||
		stored.RegisteredEmail != c.RegisteredEmail || stored.RegisteredUserID != c.RegisteredUserID ||
		stored.UserIDSource != c.UserIDSource || stored.AnswerUserID != c.AnswerUserID {
		return errors.New("degradation_index_association_mismatch")
	}
	return nil
}

// A crash after atomic archive publication but before manifest publication
// leaves no outbox entry. Discover only exact owned archive names and recover
// the original self-describing header; ordinary request archives are not
// degradation intents. Probe at most 16 headers, and fully verify at most one
// orphan, per cleanup. The time budget is checked between files; an individual
// archive may finish within the existing size bound so large files cannot starve.
// A cursor advances across cleanups without starving later IDs.
// The caller holds Store.mu, just like the normal manifest reconciliation.
func (s *Store) recoverDegradationOrphans() error {
	entries, err := os.ReadDir(filepath.Join(s.root, "cases"))
	if err != nil {
		return err
	}
	start := sort.Search(len(entries), func(i int) bool {
		return entries[i].Name() > s.degradationOrphanCursor
	})
	var firstError error
	probed := 0
	started := time.Now()
	for visited := 0; visited < len(entries) && probed < degradationOrphanScanLimit; visited++ {
		if visited > 0 && time.Since(started) >= degradationOrphanScanDuration {
			break
		}
		entry := entries[(start+visited)%len(entries)]
		s.degradationOrphanCursor = entry.Name()
		id := strings.TrimSuffix(entry.Name(), ".jsonl.gz")
		if entry.IsDir() || !validID.MatchString(id) || entry.Name() != id+".jsonl.gz" {
			continue
		}
		if _, e := os.Lstat(s.degradationPath(id)); e == nil {
			continue
		} else if !os.IsNotExist(e) {
			if firstError == nil {
				firstError = errors.New("degradation_orphan_manifest_lookup_failed")
			}
			continue
		}
		probed++
		manifest, e := s.recoverDegradationArchive(id)
		if errors.Is(e, errNotDegradationArchive) || os.IsNotExist(e) {
			continue
		}
		if e == nil {
			if manifest.Case.Expires <= s.now().Unix() {
				// Never recreate an index row or renew TTL from file mtime.
				e = s.removeOwned(manifest.Case.Path)
				if os.IsNotExist(e) {
					e = nil
				}
			} else {
				// Persist the recovered outbox before any SQL attempt. The
				// normal reconciliation below performs verified indexing.
				e = s.writeDegradationManifest(manifest)
			}
		}
		if e != nil && firstError == nil {
			firstError = fmt.Errorf("degradation_orphan_recovery_failed: %T", e)
		}
		// Any non-ordinary archive consumes this run's full verification slot,
		// including invalid/corrupt inputs. Keep their evidence for diagnosis.
		break
	}
	return firstError
}

// Called under Store.mu before SQL cleanup, so an unavailable database cannot
// prevent 72-hour removal of these self-describing durable evidence bundles.
func (s *Store) reconcileDegradations() error {
	firstError := s.recoverDegradationOrphans()
	entries, err := os.ReadDir(filepath.Join(s.root, "degraded"))
	if err != nil {
		return err
	}
	replayed := 0
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".json")
		if entry.IsDir() || !validID.MatchString(id) || entry.Name() != id+".json" {
			continue
		}
		path := s.degradationPath(id)
		manifest, e := readDegradationManifest(path)
		if e == nil {
			e = s.validateDegradationManifest(id, manifest)
		}
		if e != nil {
			if firstError == nil {
				firstError = errors.New("degradation_reconciliation_invalid_manifest")
			}
			continue
		}
		if manifest.Case.Expires <= s.now().Unix() {
			if e = s.removeOwned(manifest.Case.Path); e == nil || os.IsNotExist(e) {
				e = s.removeOwned(path)
			}
		} else if !manifest.Indexed && replayed < 100 {
			replayed++
			if e = verifyDegradationArchive(manifest.Case.Path, manifest.ArchiveSHA); e == nil {
				e = s.indexDegradation(manifest.Case)
			}
			if e == nil {
				manifest.Indexed = true
				e = s.writeDegradationManifest(manifest)
			}
		}
		if e != nil && firstError == nil {
			firstError = fmt.Errorf("degradation_reconciliation_failed: %T", e)
		}
	}
	return firstError
}
