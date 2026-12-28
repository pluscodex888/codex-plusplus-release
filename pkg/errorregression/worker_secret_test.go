package errorregression

import (
	"crypto/rand"
	"encoding/hex"
	"net/http/httptest"
	"testing"
)

func TestPublicWorkerSecret(t *testing.T) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(buf[:])
	for _, c := range []struct {
		configured, sent string
		ok               bool
	}{
		{"", "", false}, {"", key, false}, {key, "", false}, {key[:12], key[:12], false},
		{key, key + "x", false}, {key, key, true},
	} {
		t.Setenv("REGRESSION_WORKER_SECRET", c.configured)
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set(workerSecretHeader, c.sent)
		if WorkerSecretValid(req) != c.ok {
			t.Fatal("unexpected worker authorization")
		}
	}
	if WorkerSecretValid(nil) {
		t.Fatal("nil request authorized")
	}
}
