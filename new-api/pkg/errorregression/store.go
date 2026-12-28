// Package errorregression owns short-lived, private error replay evidence.
// Payloads never go to ordinary logs or Git. SQL stores metadata and disk paths.
package errorregression

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/pkg/upstreamerror"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const Retention = 72 * time.Hour

// This is the expanded JSONL budget, including base64 and both attempted and
// written response snapshots. A 20 MiB stream can exceed the former 128 MiB
// bound before its terminal event. Keep the independent compressed-file and
// store-wide disk reservations below unchanged.
const maxCaptureBytes = 512 << 20
const captureReservation = 130 << 20
const captureInitialReservation = 64 << 10

var errCaptureDiskBudget = errors.New("capture_disk_budget")

var validID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var Default *Store

type Store struct {
	root, service string
	db            *sql.DB
	now           func() time.Time
	slots         chan struct{}
	mu            sync.Mutex
	diskUsed      atomic.Int64
	diskLimit     int64
	// Protected by mu; advances bounded orphan discovery across cleanup runs.
	degradationOrphanCursor string
}
type Case struct {
	ID               string `json:"id"`
	Service          string `json:"service"`
	RequestID        string `json:"request_id"`
	Stage            string `json:"stage"`
	Status           string `json:"status"`
	HTTPStatus       int    `json:"http_status"`
	Code             string `json:"error_code"`
	Path             string `json:"context_path"`
	CaptureError     string `json:"capture_error,omitempty"`
	Created          int64  `json:"created_at"`
	Expires          int64  `json:"expires_at"`
	Revision         int64  `json:"revision"`
	Updated          int64  `json:"updated_at"`
	Actor            string `json:"actor"`
	Notes            string `json:"notes"`
	Model            string `json:"model"`
	Channel          string `json:"channel"`
	ClaimOwner       string `json:"claim_owner,omitempty"`
	ClaimUntil       int64  `json:"claim_until,omitempty"`
	RegisteredEmail  string `json:"registered_email"`
	RegisteredUserID string `json:"registered_user_id"`
	UserIDSource     string `json:"user_id_source"`
	AnswerUserID     string `json:"answer_user_id"`
}

const columns = `id,service,request_id,stage,status,http_status,error_code,context_path,capture_error,created_at,expires_at,revision,updated_at,actor,notes,model,channel,claim_owner,claim_until,registered_email,registered_user_id,user_id_source,answer_user_id`

func Open(root, service string) (*Store, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	for _, p := range []string{root, filepath.Join(root, "pending"), filepath.Join(root, "cases"), filepath.Join(root, "degraded")} {
		if err = os.MkdirAll(p, 0700); err != nil {
			return nil, err
		}
		st, e := os.Lstat(p)
		if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("unsafe regression directory")
		}
	}
	dbpath := filepath.Join(root, "index.sqlite3")
	if st, e := os.Lstat(dbpath); e == nil && (!st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0) {
		return nil, errors.New("unsafe regression database")
	}
	uriPath := filepath.ToSlash(dbpath)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: uriPath}).String()+"?_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)&_pragma=secure_delete(ON)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS error_regressions (
 id TEXT PRIMARY KEY, service TEXT NOT NULL, request_id TEXT NOT NULL, stage TEXT NOT NULL,
 status TEXT NOT NULL DEFAULT 'pending', http_status INTEGER NOT NULL, error_code TEXT NOT NULL,
 context_path TEXT NOT NULL, capture_error TEXT NOT NULL, created_at INTEGER NOT NULL,
 expires_at INTEGER NOT NULL, revision INTEGER NOT NULL DEFAULT 1, updated_at INTEGER NOT NULL,
 actor TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', channel TEXT NOT NULL DEFAULT '',
 claim_owner TEXT NOT NULL DEFAULT '', claim_until INTEGER NOT NULL DEFAULT 0);
 CREATE INDEX IF NOT EXISTS error_regressions_expiry ON error_regressions(expires_at);
 CREATE INDEX IF NOT EXISTS error_regressions_queue ON error_regressions(status,created_at);
 CREATE INDEX IF NOT EXISTS error_regressions_claim ON error_regressions(claim_until);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureClaimColumns(db); err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(dbpath, 0600)
	s := &Store{root: root, service: service, db: db, now: time.Now, slots: make(chan struct{}, 64), diskLimit: 2 << 30}
	if configured := os.Getenv("ERROR_REGRESSION_MAX_DISK_BYTES"); configured != "" {
		limit, e := strconv.ParseInt(configured, 10, 64)
		if e != nil || limit < captureReservation || limit > 1<<40 {
			db.Close()
			return nil, errors.New("invalid regression disk budget")
		}
		s.diskLimit = limit
	}
	for _, dir := range []string{"pending", "cases", "degraded"} {
		entries, e := os.ReadDir(filepath.Join(root, dir))
		if e != nil {
			db.Close()
			return nil, e
		}
		for _, entry := range entries {
			suffix := ".jsonl.gz"
			if dir == "degraded" {
				suffix = ".json"
			}
			if validID.MatchString(strings.TrimSuffix(entry.Name(), suffix)) || (dir == "cases" && isDegradationOutcomeName(entry.Name())) {
				if st, e := entry.Info(); e == nil && st.Mode().IsRegular() {
					s.diskUsed.Add(st.Size())
				}
			}
		}
	}
	return s, nil
}
func (s *Store) reserve() bool {
	return s.reserveBytes(captureReservation)
}
func (s *Store) reserveBytes(bytes int64) bool {
	if bytes <= 0 {
		return false
	}
	for {
		used := s.diskUsed.Load()
		if bytes > s.diskLimit-used {
			return false
		}
		if s.diskUsed.CompareAndSwap(used, used+bytes) {
			return true
		}
	}
}
func (s *Store) removeOwned(path string) error {
	st, _ := os.Lstat(path)
	err := os.Remove(path)
	if err == nil && st != nil {
		s.diskUsed.Add(-st.Size())
	}
	return err
}
func (s *Store) Close() error { return s.db.Close() }
func Initialize(root, service string) error {
	if configured := os.Getenv("ERROR_REGRESSION_DIR"); configured != "" {
		root = configured
	}
	s, err := Open(root, service)
	if err != nil {
		return err
	}
	Default = s
	go func() {
		for {
			if e := s.Cleanup(); e != nil {
				log.Printf("error_regression_cleanup_failed: %T", e)
			}
			time.Sleep(time.Minute)
		}
	}()
	return nil
}
func (s *Store) path(id string) string { return filepath.Join(s.root, "cases", id+".jsonl.gz") }

func ensureClaimColumns(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(error_regressions)")
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return err
		}
		seen[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Finish the PRAGMA cursor before ALTER TABLE. SQLite keeps a read lock
	// while rows is open, which made existing databases fail to initialize.
	if err := rows.Close(); err != nil {
		return err
	}
	if !seen["claim_owner"] {
		if _, err := db.Exec("ALTER TABLE error_regressions ADD COLUMN claim_owner TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	if !seen["claim_until"] {
		if _, err := db.Exec("ALTER TABLE error_regressions ADD COLUMN claim_until INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	for _, name := range []string{"registered_email", "registered_user_id", "user_id_source", "answer_user_id"} {
		if !seen[name] {
			if _, err := db.Exec("ALTER TABLE error_regressions ADD COLUMN " + name + " TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
		}
	}
	_, err = db.Exec("CREATE INDEX IF NOT EXISTS error_regressions_claim ON error_regressions(claim_until)")
	return err
}

func scan(row interface{ Scan(...any) error }) (c Case, err error) {
	err = row.Scan(&c.ID, &c.Service, &c.RequestID, &c.Stage, &c.Status, &c.HTTPStatus, &c.Code, &c.Path, &c.CaptureError, &c.Created, &c.Expires, &c.Revision, &c.Updated, &c.Actor, &c.Notes, &c.Model, &c.Channel, &c.ClaimOwner, &c.ClaimUntil, &c.RegisteredEmail, &c.RegisteredUserID, &c.UserIDSource, &c.AnswerUserID)
	return
}
func (s *Store) List(status string, limit int, before int64, cursorID ...string) ([]Case, error) {
	if limit < 1 || limit > 50 {
		limit = 50
	}
	if before == 0 {
		before = s.now().Unix() + 1
	}
	id := ""
	if len(cursorID) > 0 {
		id = cursorID[0]
	}
	rows, err := s.db.Query("SELECT "+columns+" FROM error_regressions WHERE expires_at>? AND (created_at<? OR (created_at=? AND id<?)) AND (?='' OR status=?) ORDER BY created_at DESC,id DESC LIMIT ?", s.now().Unix(), before, before, id, status, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Case{}
	for rows.Next() {
		c, e := scan(rows)
		if e != nil {
			return nil, e
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

// Count returns the number of non-expired cases visible to the selected
// status filter. It deliberately uses the same expiry boundary as List so
// the UI's total does not include records that cannot be opened.
func (s *Store) Count(status string) (int, error) {
	var count int
	err := s.db.QueryRow(
		"SELECT count(*) FROM error_regressions WHERE expires_at>? AND (?='' OR status=?)",
		s.now().Unix(), status, status,
	).Scan(&count)
	return count, err
}

func (s *Store) Claim(id, owner string, lease time.Duration) (Case, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" || len(owner) > 128 {
		return Case{}, errors.New("invalid claim owner")
	}
	if lease <= 0 || lease > time.Hour {
		lease = 15 * time.Minute
	}
	now := s.now().Unix()
	until := now + int64(lease/time.Second)
	result, err := s.db.Exec("UPDATE error_regressions SET claim_owner=?,claim_until=?,updated_at=?,revision=revision+1 WHERE id=? AND expires_at>? AND status<>'closed' AND (claim_until<=? OR claim_owner=?)", owner, until, now, id, now, now, owner)
	if err != nil {
		return Case{}, err
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return Case{}, errors.New("claim conflict or expired case")
	}
	return s.Get(id)
}

func (s *Store) Get(id string) (Case, error) {
	return scan(s.db.QueryRow("SELECT "+columns+" FROM error_regressions WHERE id=? AND expires_at>?", id, s.now().Unix()))
}
func (s *Store) Update(id, status, actor, notes string, revision int64) (Case, error) {
	switch status {
	case "pending", "running", "passed", "failed", "deferred", "evidence_insufficient", "closed":
	default:
		return Case{}, errors.New("invalid status")
	}
	if len(actor) == 0 || len(actor) > 128 || len(notes) > 8192 {
		return Case{}, errors.New("invalid actor or notes")
	}
	if status == "evidence_insufficient" && strings.TrimSpace(notes) == "" {
		return Case{}, errors.New("missing evidence gap notes")
	}
	if status == "closed" && strings.TrimSpace(notes) == "" {
		return Case{}, errors.New("missing closure reason")
	}
	query := "UPDATE error_regressions SET status=?,actor=?,notes=?,updated_at=?,revision=revision+1 WHERE id=? AND revision=? AND expires_at>?"
	args := []any{status, actor, notes, s.now().Unix(), id, revision, s.now().Unix()}
	if status == "passed" || status == "failed" || status == "deferred" || status == "evidence_insufficient" || status == "closed" {
		query = "UPDATE error_regressions SET status=?,actor=?,notes=?,claim_owner='',claim_until=0,updated_at=?,revision=revision+1 WHERE id=? AND revision=? AND expires_at>?"
		args = []any{status, actor, notes, s.now().Unix(), id, revision, s.now().Unix()}
	}
	r, err := s.db.Exec(query, args...)
	if err != nil {
		return Case{}, err
	}
	n, _ := r.RowsAffected()
	if n != 1 {
		return Case{}, errors.New("revision conflict or expired case")
	}
	return s.Get(id)
}
func (s *Store) Read(id string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if !validID.MatchString(id) || c.Path != s.path(id) {
		return nil, errors.New("invalid archive path")
	}
	st, err := os.Lstat(c.Path)
	if err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("archive unavailable")
	}
	return s.readDegradationWithOutcomes(c)
}
func (s *Store) Cleanup() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	degradationErr := s.reconcileDegradations()
	rows, err := s.db.Query("SELECT id,context_path FROM error_regressions WHERE expires_at<=? LIMIT 500", s.now().Unix())
	if err != nil {
		return err
	}
	var expired [][2]string
	for rows.Next() {
		var id, p string
		if err = rows.Scan(&id, &p); err != nil {
			rows.Close()
			return err
		}
		expired = append(expired, [2]string{id, p})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, r := range expired {
		if !validID.MatchString(r[0]) || (r[1] != "" && r[1] != s.path(r[0])) {
			return errors.New("refuse cleanup outside owned archive")
		}
		if r[1] != "" {
			if e := s.removeOwned(r[1]); e != nil && !os.IsNotExist(e) {
				continue
			}
		}
		if _, err = s.db.Exec("DELETE FROM error_regressions WHERE id=? AND expires_at<=?", r[0], s.now().Unix()); err != nil {
			return err
		}
	}
	// Recover crash-orphans, never traverse directories or follow links.
	for _, dir := range []string{"pending", "cases"} {
		entries, e := os.ReadDir(filepath.Join(s.root, dir))
		if e != nil {
			return e
		}
		for _, entry := range entries {
			id := strings.TrimSuffix(entry.Name(), ".jsonl.gz")
			if entry.IsDir() || !validID.MatchString(id) || entry.Name() != id+".jsonl.gz" {
				continue
			}
			st, e := entry.Info()
			if e != nil || s.now().Sub(st.ModTime()) < Retention {
				continue
			}
			var count int
			if e = s.db.QueryRow("SELECT count(*) FROM error_regressions WHERE id=?", id).Scan(&count); e != nil {
				return e
			}
			if count == 0 {
				_ = s.removeOwned(filepath.Join(s.root, dir, entry.Name()))
			}
		}
	}
	_, err = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	if err == nil {
		err = degradationErr
	}
	return err
}

type key struct{}
type Recorder struct {
	reserved                                  bool
	reservedBytes                             int64
	mu                                        sync.Mutex
	store                                     *Store
	entry                                     Case
	attempt, failureAttempt                   int
	attemptModel, attemptChannel              string
	file                                      *os.File
	zip                                       *gzip.Writer
	bytes                                     int64
	failed, closed, slot, observed            bool
	seq                                       int
	stage                                     string
	parsers                                   map[string]*streamParser
	redactors                                 map[string]*wireRedactor
	requestContext                            context.Context
	degradations                              map[string]degradationOutcomeBinding
	downstreamAttempted, downstreamWritten    int64
	downstreamWrites, downstreamWriteFailures int
	downstreamPrefix                          degradationWritePrefix
}
type streamParser struct {
	pending   []byte
	event     string
	status    int
	inspected bool
	mode      string
	skipLine  bool
	skipJSON  bool
}

func Get(ctx context.Context) *Recorder {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(key{}).(*Recorder)
	return r
}
func Inherit(dst, src context.Context) context.Context {
	if r := Get(src); r != nil {
		return context.WithValue(dst, key{}, r)
	}
	return dst
}
func Begin(ctx context.Context, s *Store, id string) (context.Context, *Recorder) {
	if s == nil {
		return ctx, nil
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ctx, nil
	}
	now := s.now().Unix()
	r := &Recorder{store: s, stage: "ingress", parsers: map[string]*streamParser{}, redactors: map[string]*wireRedactor{}, entry: Case{ID: hex.EncodeToString(b), Service: s.service, RequestID: id, Status: "pending", Created: now, Expires: now + int64(Retention/time.Second), Revision: 1, Updated: now}}
	r.requestContext = ctx
	select {
	case s.slots <- struct{}{}:
		r.slot = true
	default:
		r.entry.CaptureError = "capture_concurrency_limit"
	}
	if r.slot {
		r.reserved = s.reserveBytes(captureInitialReservation)
		if r.reserved {
			r.reservedBytes = captureInitialReservation
		}
		if !r.reserved {
			r.entry.CaptureError = "capture_disk_budget"
		}
	}
	if r.slot && r.reserved {
		var err error
		r.file, err = os.OpenFile(filepath.Join(s.root, "pending", r.entry.ID+".jsonl.gz"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			r.entry.CaptureError = "capture_open_failed"
		} else {
			r.zip = gzip.NewWriter(&captureBudgetWriter{recorder: r})
		}
	}
	return context.WithValue(ctx, key{}, r), r
}

// gzip buffers input, so account at its physical output boundary rather than
// reserving the maximum possible archive for every concurrent small request.
// All calls (including gzip.Close) run while the Recorder mutex is held.
type captureBudgetWriter struct {
	recorder *Recorder
	written  int64
}

func (w *captureBudgetWriter) Write(p []byte) (int, error) {
	r := w.recorder
	needed := w.written + int64(len(p)) - r.reservedBytes
	if needed > 0 {
		if needed > captureReservation-r.reservedBytes {
			return 0, errCaptureDiskBudget
		}
		extra := ((needed + captureInitialReservation - 1) / captureInitialReservation) * captureInitialReservation
		if extra > captureReservation-r.reservedBytes {
			extra = needed
		}
		if !r.store.reserveBytes(extra) {
			// A small final write may fit even when a whole allocation block
			// would not. Never write bytes that have not been reserved.
			extra = needed
			if !r.store.reserveBytes(extra) {
				return 0, errCaptureDiskBudget
			}
		}
		r.reservedBytes += extra
	}
	n, err := r.file.Write(p)
	w.written += int64(n)
	return n, err
}

func (r *Recorder) write(stage string, value any) {
	r.writeWithinLimit(stage, value, maxCaptureBytes-captureFailureReserve)
}

func (r *Recorder) writeWithinLimit(stage string, value any, limit int64) {
	if r.closed || r.zip == nil {
		return
	}
	raw, err := json.Marshal(value)
	if err != nil {
		r.entry.CaptureError = "capture_encode_failed"
		return
	}
	r.seq++
	event, _ := json.Marshal(map[string]any{"sequence": r.seq, "stage": stage, "at": r.store.now().UTC(), "data": json.RawMessage(raw)})
	size := int64(len(event) + 1)
	if size > limit-r.bytes {
		r.entry.CaptureError = "capture_size_limit"
		return
	}
	r.bytes += size
	if _, err = r.zip.Write(append(event, '\n')); err != nil {
		if errors.Is(err, errCaptureDiskBudget) {
			r.entry.CaptureError = "capture_disk_budget"
		} else {
			r.entry.CaptureError = "capture_write_failed"
		}
	}
}
func Stage(ctx context.Context, stage string, metadata any) {
	if r := Get(ctx); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.stage = stage
		r.write(stage, metadata)
	}
}
func Snapshot(ctx context.Context, stage string, body []byte) {
	if r := Get(ctx); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.stage = stage
		r.writeBody(stage, body)
	}
}
func (r *Recorder) writeBody(stage string, body []byte) {
	if r.closed || r.zip == nil || r.bytes > maxCaptureBytes {
		return
	}
	redactor := r.redactors[stage]
	if redactor == nil {
		redactor = &wireRedactor{}
		r.redactors[stage] = redactor
	}
	for len(body) > 0 {
		n := len(body)
		if n > 64<<10 {
			n = 64 << 10
		}
		chunk := body[:n]
		redacted := redactor.feed(chunk)
		// Keep the existing redacted projection for older readers, and add an
		// exact short-lived copy so history/input regressions can be reproduced
		// from the bytes that actually crossed the boundary. Headers, URL
		// userinfo and query parameters are still never captured here.
		data := map[string]any{
			"raw_body_base64": base64.StdEncoding.EncodeToString(chunk),
			"source_bytes":    n,
			"raw":             true,
		}
		if len(redacted) > 0 {
			data["body_base64"] = redacted
			data["redacted"] = true
		}
		r.write(stage, data)
		body = body[n:]
	}
}
func Failure(ctx context.Context, stage string, status int, code string) {
	if r := Get(ctx); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.failure(stage, status, code)
	}
}
func FailureError(ctx context.Context, stage string, status int, code string, err error) {
	if r := Get(ctx); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.failureError(stage, status, code, err)
	}
}
func (r *Recorder) failure(stage string, status int, code string) {
	r.failureError(stage, status, code, nil)
}
func (r *Recorder) failureError(stage string, status int, code string, err error) {
	if r.closed {
		return
	}
	decision := Classify(stage, status, code, err)
	if r.observed && decision.Reason == "needs_code_review" && (stage == "downstream_response" || code == "http_error") {
		return
	}
	r.observed = true
	if !decision.Include {
		return
	}
	if !r.failed || r.entry.Code == "http_error" {
		r.entry.Stage = stage
		r.entry.HTTPStatus = status
		r.entry.Code = bounded(code, 256)
		// The index belongs to the selected failing attempt, not whichever
		// provider eventually completes the request or supplies final metadata.
		r.entry.Model = r.attemptModel
		r.entry.Channel = r.attemptChannel
		r.failureAttempt = r.attempt
	}
	r.failed = true
	r.writeFailureMetadata(stage, status, code, err)
}

// BeginAttempt closes the preceding attempt's inspection state before an
// independent provider attempt. It does not initiate or authorize any retry.
func BeginAttempt(ctx context.Context) {
	if r := Get(ctx); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.closed {
			return
		}
		if p := r.parsers["upstream_response"]; p != nil {
			r.finishInspection("upstream_response", p)
			if p.status >= 400 && !p.inspected {
				r.failure("upstream_response", p.status, "http_error")
			}
		}
		for _, stage := range []string{"upstream_request", "upstream_response"} {
			if redactor := r.redactors[stage]; redactor != nil {
				if tail := redactor.finish(); len(tail) > 0 {
					r.write(stage, map[string]any{"body_base64": tail, "redacted": true})
				}
				delete(r.redactors, stage)
			}
		}
		r.parsers["upstream_response"] = &streamParser{}
		r.observed = false
		// Flush above while the preceding identity is still current. Missing
		// metadata on the next attempt must remain unknown, not inherit it.
		r.attempt++
		r.attemptModel, r.attemptChannel = "", ""
		r.write("upstream_attempt", map[string]any{"event": "begin"})
	}
}

// HTTPStatus defers generic HTTP failures until the structured body is read,
// so an upstream 500 wrapping a proxy timeout is not archived prematurely.
func HTTPStatus(ctx context.Context, stage string, status int) {
	if r := Get(ctx); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		p := r.parsers[stage]
		if p == nil {
			p = &streamParser{}
			r.parsers[stage] = p
		}
		p.status = status
	}
}
func Chunk(ctx context.Context, stage string, data []byte) {
	if r := Get(ctx); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.closed {
			return
		}
		r.writeBody(stage, data)
		// Request bytes are evidence, never response-error declarations. In
		// particular, a large history must not poison capture completeness.
		if stage == "ingress" || strings.HasSuffix(stage, "_request") {
			return
		}
		p := r.parsers[stage]
		if p == nil {
			p = &streamParser{}
			r.parsers[stage] = p
		}
		r.inspectChunk(stage, p, data)
	}
}
func numeric(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case json.Number:
		i, _ := strconv.Atoi(string(n))
		return i
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}
func (r *Recorder) inspect(stage, raw, event string) {
	var v map[string]any
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&v) != nil {
		return
	}
	typ, _ := v["type"].(string)
	status, _ := v["status"].(string)
	hasError := v["error"] != nil
	httpStatus := 0
	p := r.parsers[stage]
	if p != nil {
		httpStatus = p.status
	}
	_, hasRootCode := v["code"]
	_, hasRootMessage := v["message"]
	// Responses part/item status describes that fragment, not the whole request.
	// Explicit error envelopes and terminal events remain failures.
	failedStatus := (status == "failed" || status == "incomplete") &&
		!strings.HasPrefix(typ, "response.") && !strings.HasPrefix(event, "response.")
	failedEvent := event == "error" || event == "response.failed" || event == "response.incomplete" ||
		typ == "error" || typ == "response.failed" || typ == "response.incomplete"
	if !hasError && !failedEvent && !failedStatus && !(httpStatus >= 400 && (hasRootCode || hasRootMessage)) {
		return
	}
	if p != nil {
		p.inspected = true
	}
	code := typ
	if code == "" {
		code = "stream_error"
	}
	message := ""
	var walk func(map[string]any)
	walk = func(m map[string]any) {
		for _, k := range []string{"status", "status_code", "http_status", "code"} {
			if n := numeric(m[k]); n >= 400 && n <= 599 && httpStatus != 429 {
				httpStatus = n
			}
		}
		if s, ok := m["type"].(string); ok && s != "error" && s != "response.failed" {
			code = s
		}
		switch value := m["code"].(type) {
		case string:
			if strings.TrimSpace(value) != "" {
				code = value
			}
		case json.Number:
			if strings.TrimSpace(string(value)) != "" {
				// Preserve numeric provider codes instead of conflating them
				// with the HTTP status or outer server_error type.
				code = string(value)
			}
		}
		// Native Responses failures may omit code and use a stable error enum.
		// Keep explicit provider/local codes authoritative and do not index
		// arbitrary native detail objects or message text as error codes.
		explicit, hasCode := m["code"]
		if !hasCode || explicit == nil || explicit == "" {
			switch code {
			case "error", "stream_error", "response.failed", "server_error", "upstream_error":
				if nativeCode, ok := m["codexErrorInfo"].(string); ok {
					switch nativeCode {
					case "usageLimitExceeded", "serverOverloaded", "unauthorized":
						code = nativeCode
					}
				}
			}
		}
		if s, ok := m["message"].(string); ok {
			message = s
		}
		for _, k := range []string{"error", "response"} {
			if sub, ok := m[k].(map[string]any); ok {
				walk(sub)
			}
		}
		if text, ok := m["error"].(string); ok && text != "" {
			message = text
		}
	}
	walk(v)
	// Retain structured admission semantics for classification only. Wire data
	// and the selected error code remain unchanged.
	if serverAssistantNetworkBoundary(stage, code) && serverAssistantNetworkPayload(raw) {
		r.failureError(stage, httpStatus, code, assistantTransportCause{message: message})
	} else if channelAdmissionStage(stage) && channelAdmissionWrapper(code) && upstreamerror.ChannelAdmission(raw) {
		r.failureError(stage, httpStatus, code, errors.New(raw))
	} else {
		r.failureError(stage, httpStatus, code, errors.New(message))
	}
}
func (r *Recorder) Finish(status int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	for stage, p := range r.parsers {
		r.finishInspection(stage, p)
		if p.status >= 400 && !p.inspected {
			r.failure(stage, p.status, "http_error")
		}
	}
	if status >= 400 && !r.observed {
		r.failure(r.stage, status, "http_error")
	}
	for stage, redactor := range r.redactors {
		if tail := redactor.finish(); len(tail) > 0 {
			r.write(stage, map[string]any{"body_base64": tail, "redacted": true})
		}
	}
	if len(r.degradations) > 0 {
		r.writeDegradationOutcomeFinish(status)
	}
	if r.zip != nil {
		if err := r.zip.Close(); err != nil {
			if errors.Is(err, errCaptureDiskBudget) {
				r.entry.CaptureError = "capture_disk_budget"
			} else {
				r.entry.CaptureError = "capture_close_failed"
			}
		}
		if len(r.degradations) > 0 {
			if err := r.file.Sync(); err != nil {
				r.entry.CaptureError = "capture_sync_failed"
			}
		}
		if err := r.file.Close(); err != nil {
			r.entry.CaptureError = "capture_close_failed"
		}
	}
	r.closed = true
	if r.slot {
		<-r.store.slots
	}
	pending := filepath.Join(r.store.root, "pending", r.entry.ID+".jsonl.gz")
	if r.reserved {
		size := int64(0)
		if st, e := os.Stat(pending); e == nil {
			size = st.Size()
		}
		r.store.diskUsed.Add(size - r.reservedBytes)
	}
	if len(r.degradations) > 0 {
		if err := r.finishDegradationOutcomes(pending, status); err != nil {
			log.Printf("error_regression_outcome_failed capture=%q type=%T", r.entry.ID, err)
		}
	}
	if !r.failed {
		if r.file != nil {
			_ = r.store.removeOwned(pending)
		}
		return
	}
	if r.file != nil {
		r.entry.Path = r.store.path(r.entry.ID)
		if err := os.Rename(pending, r.entry.Path); err != nil {
			r.entry.Path = ""
			r.entry.CaptureError = "capture_publish_failed"
		}
	}
	c := r.entry
	_, err := r.store.db.Exec(`INSERT INTO error_regressions (`+columns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, c.ID, c.Service, c.RequestID, c.Stage, c.Status, c.HTTPStatus, c.Code, c.Path, c.CaptureError, c.Created, c.Expires, c.Revision, c.Updated, c.Actor, c.Notes, c.Model, c.Channel, c.ClaimOwner, c.ClaimUntil, c.RegisteredEmail, c.RegisteredUserID, c.UserIDSource, c.AnswerUserID)
	if err != nil {
		log.Printf("error_regression_insert_failed request=%q type=%T", c.ID, err)
	}
}

type teeBody struct {
	io.ReadCloser
	ctx      context.Context
	stage    string
	response bool
	closed   atomic.Bool
}

func (b *teeBody) Close() error {
	b.closed.Store(true)
	return b.ReadCloser.Close()
}

func (b *teeBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		if b.response {
			Chunk(b.ctx, b.stage, p[:n])
		} else {
			Snapshot(b.ctx, b.stage, p[:n])
		}
	}
	if err != nil && err != io.EOF {
		// Terminal cleanup closes the response before a concurrent scanner's
		// next read. net/http's response-body sentinel is not exported, so its
		// exact text is trusted only after this wrapper initiated the close.
		// Keep unknown errors, request-body errors, and unclosed lookalikes.
		localClose := b.response && b.closed.Load() && (errors.Is(err, http.ErrBodyReadAfterClose) ||
			errors.Is(err, io.ErrClosedPipe) || err.Error() == "http: read on closed response body")
		if !localClose {
			FailureError(b.ctx, b.stage, 0, "body_read_error", err)
		}
	}
	return n, err
}
func Body(ctx context.Context, body io.ReadCloser, stage string, response bool) io.ReadCloser {
	if body == nil || Get(ctx) == nil {
		return body
	}
	return &teeBody{ReadCloser: body, ctx: ctx, stage: stage, response: response}
}
func Do(client *http.Client, req *http.Request) (*http.Response, error) {
	if Get(req.Context()) == nil {
		return client.Do(req)
	}
	ctx := req.Context()
	BeginAttempt(ctx)
	Stage(ctx, "upstream_send", map[string]any{"method": req.Method, "host": req.URL.Host, "path": req.URL.Path})
	req.Body = Body(ctx, req.Body, "upstream_request", false)
	resp, err := client.Do(req)
	if err != nil {
		FailureError(ctx, "upstream_send", 0, "upstream_send_error", err)
		return resp, err
	}
	Stage(ctx, "upstream_receive", map[string]any{"status": resp.StatusCode})
	HTTPStatus(ctx, "upstream_response", resp.StatusCode)
	resp.Body = Body(ctx, resp.Body, "upstream_response", true)
	return resp, nil
}

// Keep errors concise: no request body, bearer token, URL userinfo or query in logs.
func (s *Store) String() string { return fmt.Sprintf("error-regression(%s)", s.service) }
