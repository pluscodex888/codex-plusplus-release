package serverweb

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ReceiptStore persists opaque history when Redis is unavailable by configuration.
// Root belongs on the application's existing persistent data volume. Keys include
// the caller's tenant/token/thread scope; filenames never contain caller input.
type ReceiptStore struct {
	Root      string
	Now       func() time.Time
	mu        sync.Mutex
	lastSweep time.Time
}

type diskReceipt struct {
	Version int       `json:"version"`
	Expires time.Time `json:"expires"`
	Value   string    `json:"value"`
}

func (s *ReceiptStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
func (s *ReceiptStore) path(key string) string {
	h := sha256.Sum256([]byte(key))
	return filepath.Join(s.Root, hex.EncodeToString(h[:])+".json")
}
func (s *ReceiptStore) Get(key string) (string, bool, error) {
	p := s.path(key)
	st, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !st.Mode().IsRegular() {
		return "", false, errors.New("web receipt is not a regular file")
	}
	f, err := os.Open(p)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	var r diskReceipt
	d := json.NewDecoder(f)
	if err = d.Decode(&r); err != nil {
		return "", false, err
	}
	var extra any
	if err = d.Decode(&extra); err != io.EOF {
		return "", false, errors.New("invalid web receipt trailing data")
	}
	if r.Version != 1 {
		return "", false, errors.New("unsupported web receipt version")
	}
	if !s.now().Before(r.Expires) {
		return "", false, nil
	}
	return r.Value, true, nil
}
func (s *ReceiptStore) SetWithTTL(key, value string, ttl time.Duration) error {
	if ttl <= 0 {
		return errors.New("web receipt lifetime must be positive")
	}
	if err := os.MkdirAll(s.Root, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Root, ".receipt-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	err = json.NewEncoder(f).Encode(diskReceipt{Version: 1, Expires: s.now().Add(ttl), Value: value})
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(name, s.path(key)); err != nil {
		return err
	}
	s.sweep()
	return nil
}

// Remove only expired owned receipt files; never follow links or evict live
// history to make room. An hourly sweep bounds stale data without a scan per call.
func (s *ReceiptStore) sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if !s.lastSweep.IsZero() && now.Sub(s.lastSweep) < time.Hour {
		return
	}
	s.lastSweep = now
	dir, err := os.Open(s.Root)
	if err != nil {
		return
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(64)
		for _, e := range entries {
			name := e.Name()
			if len(name) != 69 || filepath.Ext(name) != ".json" || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			if _, err := hex.DecodeString(name[:64]); err != nil {
				continue
			}
			p := filepath.Join(s.Root, name)
			f, err := os.Open(p)
			if err != nil {
				continue
			}
			expires, valid := receiptExpiry(f)
			f.Close()
			if valid && !now.Before(expires) {
				_ = os.Remove(p)
			}
		}
		if err != nil {
			return
		}
	}
}

// The writer puts version/expiry before value. Cleanup reads only that small
// header, never all retained conversation bodies.
func receiptExpiry(r io.Reader) (time.Time, bool) {
	d := json.NewDecoder(io.LimitReader(r, 512))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return time.Time{}, false
	}
	version := 0
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return time.Time{}, false
		}
		switch key {
		case "version":
			if d.Decode(&version) != nil {
				return time.Time{}, false
			}
		case "expires":
			var expires time.Time
			err = d.Decode(&expires)
			return expires, err == nil && version == 1
		default:
			return time.Time{}, false
		}
	}
	return time.Time{}, false
}
