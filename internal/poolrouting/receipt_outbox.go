package poolrouting

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// ReceiptOutbox retains exact original assertions before their first POST.
// It never stores signing keys, prompts, output text or tool arguments. Failed
// receipts are not evicted to make room; only acknowledged rows are removed.
type ReceiptOutbox struct {
	db    *sql.DB
	aead  cipher.AEAD
	scope string
	mu    sync.Mutex
}

const receiptOutboxLimit = 4096
const receiptRecoveryAge = 72 * time.Hour

var errReceiptOutbox = errors.New("pool billing receipt outbox unavailable")
var errReceiptOutboxFull = errors.New("pool billing receipt outbox full")

func OpenReceiptOutbox(path, origin, keyID string, key []byte) (*ReceiptOutbox, error) {
	if !filepath.IsAbs(path) || len(key) < 32 || keyID == "" || origin == "" {
		return nil, errReceiptOutbox
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, errReceiptOutbox
	}
	// Pre-create with private permissions before SQLite opens it. A symlink is
	// never an acceptable configured outbox file.
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errReceiptOutbox
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, errReceiptOutbox
	}
	_ = f.Close()
	if err = os.Chmod(path, 0600); err != nil {
		return nil, errReceiptOutbox
	}
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	u := (&url.URL{Scheme: "file", Path: uriPath}).String()
	db, err := sql.Open("sqlite", u+"?_pragma=busy_timeout(1000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=secure_delete(ON)")
	if err != nil {
		return nil, errReceiptOutbox
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS receipt_outbox_v1 (
	 scope TEXT NOT NULL, id TEXT NOT NULL, stage_key TEXT NOT NULL,
	 ciphertext BLOB NOT NULL, issued_at INTEGER NOT NULL, next_at INTEGER NOT NULL,
	 attempts INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL DEFAULT 'pending', kind TEXT NOT NULL DEFAULT 'receipt',
	 PRIMARY KEY(scope,id), UNIQUE(scope,stage_key));`)
	if err != nil {
		_ = db.Close()
		return nil, errReceiptOutbox
	}
	// Existing outboxes predate distinct correction assertions.
	if _, migrateErr := db.Exec(`ALTER TABLE receipt_outbox_v1 ADD COLUMN kind TEXT NOT NULL DEFAULT 'receipt'`); migrateErr != nil && !strings.Contains(strings.ToLower(migrateErr.Error()), "duplicate column") {
		_ = db.Close()
		return nil, errReceiptOutbox
	}
	derived := sha256.Sum256(append([]byte("aiopentool/receipt-outbox/encryption/v1\x00"), key...))
	block, err := aes.NewCipher(derived[:])
	if err != nil {
		_ = db.Close()
		return nil, errReceiptOutbox
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		_ = db.Close()
		return nil, errReceiptOutbox
	}
	scope := sha256.Sum256(append([]byte(strings.TrimRight(origin, "/")+"\x00"+keyID+"\x00"), derived[:]...))
	return &ReceiptOutbox{db: db, aead: aead, scope: hex.EncodeToString(scope[:])}, nil
}

func (o *ReceiptOutbox) Close() error {
	if o == nil {
		return nil
	}
	return o.db.Close()
}

func (o *ReceiptOutbox) CheckCapacity(ctx context.Context) error {
	var n int
	if o == nil {
		return nil
	}
	if o.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM receipt_outbox_v1").Scan(&n) != nil {
		return errReceiptOutbox
	}
	if n >= receiptOutboxLimit {
		return errReceiptOutboxFull
	}
	return nil
}

func (o *ReceiptOutbox) put(ctx context.Context, receipt Claims, assertion string) (string, error) {
	if len(assertion) == 0 || len(assertion) > 16<<10 {
		return "", errReceiptOutbox
	}
	digest := sha256.Sum256([]byte(assertion))
	id := hex.EncodeToString(digest[:])
	kind := receipt.Kind
	if kind != "receipt" && kind != "receipt_correction" {
		return "", errReceiptOutbox
	}
	stageIdentity := receipt.BillingReference + "\x00" + receipt.Nonce
	// Preserve the original receipt key across the schema upgrade. Corrections
	// get a separate identity so they cannot replace the pending original.
	if kind == "receipt_correction" {
		stageIdentity += "\x00" + kind
	}
	stage := sha256.Sum256([]byte(stageIdentity))
	stageKey := hex.EncodeToString(stage[:])
	nonce := make([]byte, o.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", errReceiptOutbox
	}
	sealed := o.aead.Seal(nonce, nonce, []byte(assertion), []byte(o.scope+"\x00"+id))
	o.mu.Lock()
	defer o.mu.Unlock()
	tx, err := o.db.BeginTx(ctx, nil)
	if err != nil {
		return "", errReceiptOutbox
	}
	defer tx.Rollback()
	var existing string
	err = tx.QueryRowContext(ctx, "SELECT id FROM receipt_outbox_v1 WHERE scope=? AND stage_key=?", o.scope, stageKey).Scan(&existing)
	if err == nil {
		if existing != id {
			return "", errors.New("pool billing receipt outbox identity conflict")
		}
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", errReceiptOutbox
	}
	var count int
	if tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM receipt_outbox_v1").Scan(&count) != nil {
		return "", errReceiptOutbox
	}
	if count >= receiptOutboxLimit {
		return "", errReceiptOutboxFull
	}
	state := "pending"
	if kind == "receipt_correction" {
		state = "correction_pending"
	}
	// Older deployed clients select only pending originals. A separately run
	// correction must not be picked up by their ordinary-receipt endpoint.
	_, err = tx.ExecContext(ctx, "INSERT INTO receipt_outbox_v1(scope,id,stage_key,ciphertext,issued_at,next_at,kind,state) VALUES(?,?,?,?,?,?,?,?)", o.scope, id, stageKey, sealed, receipt.IssuedAt, time.Now().Add(30*time.Second).Unix(), kind, state)
	if err != nil {
		return "", errReceiptOutbox
	}
	if tx.Commit() != nil {
		return "", errReceiptOutbox
	}
	return id, nil
}

func verifyHistoricalStageAssertion(token, keyID string, key []byte) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return Claims{}, errors.New("invalid stored receipt")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, errors.New("invalid stored receipt")
	}
	var untrusted Claims
	if json.Unmarshal(raw, &untrusted) != nil || untrusted.KeyID != keyID || untrusted.IssuedAt <= 0 {
		return Claims{}, errors.New("invalid stored receipt")
	}
	return VerifyClaims(token, map[string][]byte{keyID: key}, time.Unix(untrusted.IssuedAt, 0))
}

func (o *ReceiptOutbox) acknowledge(ctx context.Context, id string) error {
	// Keep the bounded encrypted correction as the durable retry identity;
	// deleting it would let a later invocation re-sign the same money action.
	_, err := o.db.ExecContext(ctx, "UPDATE receipt_outbox_v1 SET state='acknowledged' WHERE scope=? AND id=? AND kind='receipt_correction'", o.scope, id)
	if err != nil {
		return errReceiptOutbox
	}
	_, err = o.db.ExecContext(ctx, "DELETE FROM receipt_outbox_v1 WHERE scope=? AND id=? AND kind='receipt'", o.scope, id)
	if err != nil {
		return errReceiptOutbox
	}
	return nil
}

type pendingReceipt struct {
	id, assertion string
	kind          string
	issuedAt      int64
	attempts      int
}

func (o *ReceiptOutbox) pending(ctx context.Context, now time.Time) ([]pendingReceipt, error) {
	rows, err := o.db.QueryContext(ctx, "SELECT id,ciphertext,issued_at,attempts,kind FROM receipt_outbox_v1 WHERE scope=? AND state IN ('pending','correction_pending') AND next_at<=? ORDER BY next_at,id LIMIT 16", o.scope, now.Unix())
	if err != nil {
		return nil, errReceiptOutbox
	}
	defer rows.Close()
	var result []pendingReceipt
	for rows.Next() {
		var p pendingReceipt
		var encrypted []byte
		if rows.Scan(&p.id, &encrypted, &p.issuedAt, &p.attempts, &p.kind) != nil {
			return nil, errReceiptOutbox
		}
		if len(encrypted) < o.aead.NonceSize() {
			return nil, errReceiptOutbox
		}
		n := o.aead.NonceSize()
		plain, err := o.aead.Open(nil, encrypted[:n], encrypted[n:], []byte(o.scope+"\x00"+p.id))
		if err != nil {
			return nil, errReceiptOutbox
		}
		digest := sha256.Sum256(plain)
		if hex.EncodeToString(digest[:]) != p.id {
			return nil, errReceiptOutbox
		}
		p.assertion = string(plain)
		result = append(result, p)
	}
	if rows.Err() != nil {
		return nil, errReceiptOutbox
	}
	return result, nil
}

func (o *ReceiptOutbox) deferReceipt(ctx context.Context, p pendingReceipt, now time.Time, terminal bool) error {
	state := "pending"
	if p.kind == "receipt_correction" {
		state = "correction_pending"
	}
	if terminal {
		state = "blocked"
	}
	// The original timestamp never changes. Exponential retry is bounded at an
	// hour; expiry/rejection retains evidence and stops automatic delivery.
	n := p.attempts
	if n > 7 {
		n = 7
	}
	delay := 30 * time.Second * time.Duration(1<<n)
	if delay > time.Hour {
		delay = time.Hour
	}
	_, err := o.db.ExecContext(ctx, "UPDATE receipt_outbox_v1 SET attempts=attempts+1,next_at=?,state=? WHERE scope=? AND id=?", now.Add(delay).Unix(), state, o.scope, p.id)
	if err != nil {
		return errReceiptOutbox
	}
	return nil
}
