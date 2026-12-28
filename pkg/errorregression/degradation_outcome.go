package errorregression

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxDegradationOutcomes = 16

// An outcome is evidence attached to an existing regression, never another
// queue item. "sealed" describes the capture, not model success or client ACK.
type degradationOutcome struct {
	CaptureID    string `json:"capture_id"`
	Path         string `json:"context_path"`
	State        string `json:"capture_state"`
	Expires      int64  `json:"expires_at"`
	Finished     int64  `json:"finished_at,omitempty"`
	HTTPStatus   int    `json:"final_http_status,omitempty"`
	ArchiveSHA   string `json:"archive_sha256,omitempty"`
	ArchiveBytes int64  `json:"archive_bytes,omitempty"`
	CaptureError string `json:"capture_error,omitempty"`
}

type degradationOutcomeBinding struct {
	receipt DegradationReceipt
	owner   Case
}

func (s *Store) outcomePath(caseID, captureID string) string {
	return filepath.Join(s.root, "cases", caseID+"-"+captureID+".jsonl.gz")
}

func isDegradationOutcomeName(name string) bool {
	parts := strings.Split(strings.TrimSuffix(name, ".jsonl.gz"), "-")
	return len(parts) == 2 && validID.MatchString(parts[0]) && validID.MatchString(parts[1]) &&
		name == parts[0]+"-"+parts[1]+".jsonl.gz"
}

func (s *Store) validateDegradationOutcomes(m degradationManifest) error {
	if len(m.Outcomes) > maxDegradationOutcomes {
		return errors.New("degradation_outcome_limit")
	}
	seen := map[string]bool{}
	for _, o := range m.Outcomes {
		if !validID.MatchString(o.CaptureID) || seen[o.CaptureID] ||
			o.Path != s.outcomePath(m.Case.ID, o.CaptureID) || o.Expires <= 0 || o.Expires > m.Case.Expires ||
			(o.State != "capturing" && o.State != "sealed" && o.State != "capture_failed") ||
			o.ArchiveBytes < 0 || o.ArchiveBytes > captureReservation ||
			(o.ArchiveSHA != "" && len(o.ArchiveSHA) != 64) ||
			(o.State == "sealed" && (o.ArchiveSHA == "" || o.ArchiveBytes == 0 || o.Finished <= 0 || o.CaptureError != "")) {
			return errors.New("degradation_outcome_invalid")
		}
		seen[o.CaptureID] = true
	}
	return nil
}

func sameDegradationOwner(a, b Case) bool {
	return a.Service == b.Service && a.RequestID == b.RequestID &&
		a.RegisteredUserID == b.RegisteredUserID && a.UserIDSource == b.UserIDSource &&
		a.AnswerUserID == b.AnswerUserID
}

// Caller holds Recorder.mu from before the original archive was committed.
// Store.mu serializes manifest changes without resetting claims/status/revision.
func (r *Recorder) bindDegradationOutcome(receipt DegradationReceipt) error {
	s := r.store
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := readDegradationManifest(s.degradationPath(receipt.ID))
	if err != nil {
		return err
	}
	if err = s.validateDegradationManifest(receipt.ID, m); err != nil {
		return err
	}
	if r.closed || !sameDegradationOwner(m.Case, r.entry) ||
		receipt.Path != m.Case.Path || receipt.Created != m.Case.Created || receipt.Expires != m.Case.Expires ||
		m.Case.Expires <= s.now().Unix() || r.entry.Expires <= s.now().Unix() {
		return errors.New("degradation_outcome_binding_invalid")
	}
	if _, bound := r.degradations[receipt.ID]; bound {
		return nil
	}
	for _, o := range m.Outcomes {
		if o.CaptureID == r.entry.ID {
			// A directory-sync error may have returned after the intent rename.
			// Recover that same intent, rather than appending a duplicate.
			if r.degradations == nil {
				r.degradations = map[string]degradationOutcomeBinding{}
			}
			r.degradations[receipt.ID] = degradationOutcomeBinding{receipt: receipt, owner: m.Case}
			r.writeDegradationPrefixReceipt()
			return nil
		}
	}
	if len(r.degradations) >= maxDegradationOutcomes || len(m.Outcomes) >= maxDegradationOutcomes {
		return errors.New("degradation_outcome_limit")
	}
	// The durable parent receipt exists before this intent. A process exit
	// before Finish leaves an explicit capturing gap instead of fake success.
	m.Outcomes = append(m.Outcomes, degradationOutcome{
		CaptureID: r.entry.ID, Path: s.outcomePath(receipt.ID, r.entry.ID),
		State: "capturing", Expires: min(receipt.Expires, r.entry.Expires),
	})
	if err = s.writeDegradationManifest(m); err != nil {
		return err
	}
	if r.degradations == nil {
		r.degradations = map[string]degradationOutcomeBinding{}
	}
	r.degradations[receipt.ID] = degradationOutcomeBinding{receipt: receipt, owner: m.Case}
	r.writeDegradationPrefixReceipt()
	r.write("degradation_outcome_binding", map[string]any{
		"case_id": receipt.ID, "capture_id": r.entry.ID, "request_id": r.entry.RequestID,
		"expires_at": min(receipt.Expires, r.entry.Expires),
	})
	return nil
}

// A bound degradation can appear after streaming control metadata was written.
// Keep only constant-size accepted-byte evidence until then; the existing
// attempted snapshots already contain the payload. Never duplicate a prefix
// body or infer acceptance from the attempted bytes.
type degradationWritePrefix struct {
	writes, failures   int
	attempted, written int64
	writtenHash        hash.Hash
	emitted            bool
}

func (p *degradationWritePrefix) digest() string {
	if p.writtenHash == nil {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:])
	}
	return hex.EncodeToString(p.writtenHash.Sum(nil))
}

// Caller holds Recorder.mu. A second degradation shares this same capture;
// append only one receipt, after its owner has passed the existing checks.
func (r *Recorder) writeDegradationPrefixReceipt() {
	p := &r.downstreamPrefix
	if p.emitted {
		return
	}
	p.emitted = true
	r.write("downstream_prefix_write_receipt", map[string]any{
		"capture_id": r.entry.ID, "write_evidence_version": 2,
		"write_calls": p.writes, "attempted_bytes": p.attempted,
		"written_bytes": p.written, "write_failures": p.failures,
		"written_sha256":          p.digest(),
		"all_calls_fully_written": p.failures == 0 && p.attempted == p.written,
		"payload_capture":         "existing_attempted_snapshots", "client_consumed": "unknown",
	})
}

func recordDegradationDownstreamWrite(ctx context.Context, body []byte, n int, writeErr error) {
	r := Get(ctx)
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	invalidCount := n < 0 || n > len(body)
	if invalidCount {
		r.entry.CaptureError = "downstream_write_count_invalid"
		n = 0
	}
	failed := writeErr != nil || invalidCount || n < len(body)
	r.downstreamWrites++
	r.downstreamAttempted += int64(len(body))
	r.downstreamWritten += int64(n)
	if failed {
		r.downstreamWriteFailures++
	}
	if len(r.degradations) == 0 {
		p := &r.downstreamPrefix
		p.writes++
		p.attempted += int64(len(body))
		p.written += int64(n)
		if failed {
			p.failures++
		}
		if p.writtenHash == nil {
			p.writtenHash = sha256.New()
		}
		_, _ = p.writtenHash.Write(body[:n])
		return
	}
	digest := sha256.Sum256(body[:n])
	r.write("downstream_write_result", map[string]any{
		"capture_id": r.entry.ID, "attempted_bytes": len(body), "written_bytes": n,
		"write_error": writeErr != nil, "written_sha256": hex.EncodeToString(digest[:]),
		"client_consumed": "unknown",
	})
	r.writeBody("downstream_written", body[:n])
}

func (r *Recorder) writeDegradationOutcomeFinish(status int) {
	var cause error
	if r.requestContext != nil {
		cause = r.requestContext.Err()
	}
	r.writeFinalMetadata("degradation_request_finished", map[string]any{
		"capture_id": r.entry.ID, "request_id": r.entry.RequestID, "final_http_status": status,
		"finish_observed": true, "request_cancelled": errors.Is(cause, context.Canceled),
		"request_deadline_exceeded":  errors.Is(cause, context.DeadlineExceeded),
		"downstream_writes_observed": r.downstreamWrites,
		"downstream_attempted_bytes": r.downstreamAttempted, "downstream_written_bytes": r.downstreamWritten,
		"downstream_write_failures": r.downstreamWriteFailures, "client_consumed": "unknown",
		"capture_error":                     r.entry.CaptureError,
		"downstream_write_evidence_version": 2,
		"pre_binding_write_calls":           r.downstreamPrefix.writes,
		"pre_binding_attempted_bytes":       r.downstreamPrefix.attempted,
		"pre_binding_written_bytes":         r.downstreamPrefix.written,
		"pre_binding_write_failures":        r.downstreamPrefix.failures,
		"pre_binding_written_sha256":        r.downstreamPrefix.digest(),
	})
}

func completeOutcomeArchive(path string) (string, int64, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > captureReservation {
		return "", 0, errors.New("degradation_outcome_archive_unavailable")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	hash := sha256.New()
	z, err := gzip.NewReader(io.TeeReader(f, hash))
	if err != nil {
		return "", 0, errors.New("degradation_outcome_gzip_invalid")
	}
	n, readErr := io.Copy(io.Discard, io.LimitReader(z, maxCaptureBytes+1))
	closeErr := z.Close()
	if readErr != nil || closeErr != nil || n > maxCaptureBytes {
		return "", 0, errors.New("degradation_outcome_gzip_incomplete")
	}
	return hex.EncodeToString(hash.Sum(nil)), st.Size(), nil
}

// Original pending capture remains until the ordinary Finish cleanup/rename.
// Each parent gets a hard-link under its own TTL; no success row is inserted.
func (r *Recorder) finishDegradationOutcomes(pending string, status int) error {
	s := r.store
	digest, size, archiveErr := completeOutcomeArchive(pending)
	s.mu.Lock()
	defer s.mu.Unlock()
	var firstErr error
	for id, binding := range r.degradations {
		receipt := binding.receipt
		m, err := readDegradationManifest(s.degradationPath(id))
		if err == nil {
			err = s.validateDegradationManifest(id, m)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = errors.New("degradation_outcome_manifest_unavailable")
			}
			continue
		}
		if !sameDegradationOwner(m.Case, binding.owner) || m.Case.RequestID != r.entry.RequestID || m.Case.Service != s.service ||
			m.Case.Expires != receipt.Expires || m.Case.Expires <= s.now().Unix() {
			if firstErr == nil {
				firstErr = errors.New("degradation_outcome_parent_expired_or_changed")
			}
			continue
		}
		for i := range m.Outcomes {
			o := &m.Outcomes[i]
			if o.CaptureID != r.entry.ID || o.State != "capturing" {
				continue
			}
			o.State, o.Finished, o.HTTPStatus = "capture_failed", s.now().Unix(), status
			o.CaptureError = r.entry.CaptureError
			switch {
			case o.Expires <= s.now().Unix():
				o.CaptureError = "degradation_outcome_expired"
			case archiveErr != nil:
				o.CaptureError = "degradation_outcome_archive_incomplete"
			case !s.reserveBytes(size):
				o.CaptureError = "degradation_outcome_disk_budget"
			default:
				if err = os.Link(pending, o.Path); err != nil {
					s.diskUsed.Add(-size)
					o.CaptureError = "degradation_outcome_publish_failed"
				} else {
					o.ArchiveSHA, o.ArchiveBytes = digest, size
					if err = syncDegradationDirectory(filepath.Dir(o.Path)); err != nil {
						o.CaptureError = "degradation_outcome_sync_failed"
					}
					if o.CaptureError == "" {
						o.State = "sealed"
					}
				}
			}
			if o.CaptureError != "" && firstErr == nil {
				firstErr = errors.New(o.CaptureError)
			}
		}
		if err = s.writeDegradationManifest(m); err != nil && firstErr == nil {
			firstErr = errors.New("degradation_outcome_manifest_write_failed")
		}
	}
	if firstErr != nil && r.entry.CaptureError == "" {
		r.entry.CaptureError = "degradation_outcome_incomplete"
	}
	return firstErr
}

func (s *Store) cleanupDegradationOutcomes(m degradationManifest, all bool) error {
	for _, o := range m.Outcomes {
		if all || o.Expires <= s.now().Unix() {
			if err := s.removeOwned(o.Path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// Return one gzip member containing ordinary event JSONL. This deliberately
// avoids relying on consumers supporting concatenated gzip members. On disk
// the original preflight gzip and all linked captures remain immutable.
func (s *Store) readDegradationWithOutcomes(c Case) (io.ReadCloser, error) {
	m, err := readDegradationManifest(s.degradationPath(c.ID))
	if os.IsNotExist(err) {
		return os.Open(c.Path)
	}
	if err != nil {
		return nil, err
	}
	if err = s.validateDegradationManifest(c.ID, m); err != nil {
		return nil, err
	}
	if !sameDegradationOwner(c, m.Case) {
		return nil, errors.New("degradation_outcome_read_binding_invalid")
	}
	if len(m.Outcomes) == 0 {
		return os.Open(c.Path)
	}
	if err = verifyDegradationArchive(c.Path, m.ArchiveSHA); err != nil {
		return nil, err
	}
	first, err := os.Open(c.Path)
	if err != nil {
		return nil, err
	}
	files := []*os.File{first}
	type source struct {
		link degradationOutcome
		file *os.File
	}
	sources := make([]source, 0, len(m.Outcomes))
	for _, o := range m.Outcomes {
		item := source{link: o}
		if o.Expires <= s.now().Unix() {
			item.link.State, item.link.CaptureError = "expired", "degradation_outcome_expired"
		} else if o.ArchiveSHA != "" {
			if err = verifyDegradationArchive(o.Path, o.ArchiveSHA); err == nil {
				item.file, err = os.Open(o.Path)
			}
			if err != nil {
				item.link.State, item.link.CaptureError = "capture_failed", "degradation_outcome_archive_unavailable"
			} else {
				files = append(files, item.file)
			}
		}
		sources = append(sources, item)
	}
	reader, writer := io.Pipe()
	readAt := s.now().UTC()
	go func() {
		defer func() {
			for _, f := range files {
				_ = f.Close()
			}
		}()
		out := gzip.NewWriter(writer)
		sequence := 0
		writeEvent := func(event map[string]json.RawMessage, archiveID string) error {
			if event == nil {
				return errors.New("degradation_outcome_event_invalid")
			}
			sequence++
			if original, exists := event["sequence"]; exists {
				event["archive_sequence"] = original
			}
			event["sequence"], _ = json.Marshal(sequence)
			event["archive_id"], _ = json.Marshal(archiveID)
			raw, e := json.Marshal(event)
			if e == nil {
				_, e = out.Write(append(raw, '\n'))
			}
			return e
		}
		copyArchive := func(f *os.File, archiveID string) error {
			z, e := gzip.NewReader(f)
			if e != nil {
				return e
			}
			defer z.Close()
			bounded := &io.LimitedReader{R: z, N: maxCaptureBytes + 1}
			decoder := json.NewDecoder(bounded)
			for {
				var event map[string]json.RawMessage
				e = decoder.Decode(&event)
				if bounded.N <= 0 {
					return errors.New("degradation_outcome_read_budget")
				}
				if errors.Is(e, io.EOF) {
					return nil
				}
				if e != nil {
					return e
				}
				if e = writeEvent(event, archiveID); e != nil {
					return e
				}
			}
		}
		copyErr := copyArchive(first, c.ID)
		for _, item := range sources {
			if copyErr != nil {
				break
			}
			raw, e := json.Marshal(map[string]any{
				"stage": "degradation_outcome_link", "at": readAt, "data": map[string]any{
					"case_id": c.ID, "request_id": c.RequestID, "outcome": item.link,
					"original_archive_sha256": m.ArchiveSHA, "original_delivery_state": "not_sent",
				},
			})
			if e == nil {
				var event map[string]json.RawMessage
				e = json.Unmarshal(raw, &event)
				if e == nil {
					e = writeEvent(event, c.ID)
				}
			}
			if e == nil && item.file != nil {
				e = copyArchive(item.file, item.link.CaptureID)
			}
			copyErr = e
		}
		if closeErr := out.Close(); copyErr == nil {
			copyErr = closeErr
		}
		_ = writer.CloseWithError(copyErr)
	}()
	return reader, nil
}
