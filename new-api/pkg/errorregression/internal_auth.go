package errorregression

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const internalPrefix = "/v0/internal/error-regressions"

// Worker access is disabled unless a separate shared secret is provisioned.

const workerSecretHeader = "X-Regression-Secret"

func WorkerSecretValid(req *http.Request) bool {
	if req == nil {
		return false
	}
	want := []byte(strings.TrimSpace(os.Getenv("REGRESSION_WORKER_SECRET")))
	got := []byte(strings.TrimSpace(req.Header.Get(workerSecretHeader)))
	return len(want) >= 32 && len(got) == len(want) && hmac.Equal(got, want)
}

func WorkerActor(req *http.Request) string {
	if req == nil || !WorkerSecretValid(req) {
		return ""
	}
	actor := strings.TrimSpace(req.Header.Get("X-Regression-Worker"))
	if actor == "" {
		return "curl-worker"
	}
	if len(actor) > 128 || strings.ContainsAny(actor, "\r\n") {
		return "curl-worker"
	}
	return actor
}

// Use a domain-separated subkey of the existing shared service authority.
// This signature cannot authenticate billing, user-level, or management APIs.
func internalKey() ([]byte, error) {
	path := os.Getenv("USER_LEVEL_SIGNING_KEY_FILE")
	if path == "" {
		return nil, errors.New("regression service authority unavailable")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	key, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil || len(bytes.TrimSpace(key)) < 32 || len(key) > 8192 {
		return nil, errors.New("invalid regression service authority")
	}
	mac := hmac.New(sha256.New, bytes.TrimSpace(key))
	mac.Write([]byte("aiot.error-regression.internal.v1"))
	return mac.Sum(nil), nil
}
func internalSignature(key []byte, req *http.Request, body []byte, at, actor string) string {
	digest := sha256.Sum256(body)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(strings.Join([]string{"aiot.error-regression.internal.v1", req.Method, req.URL.EscapedPath(), req.URL.RawQuery, at, actor, hex.EncodeToString(digest[:])}, "\n")))
	return hex.EncodeToString(mac.Sum(nil))
}
func SignInternal(req *http.Request, body []byte, actor string) error {
	if req.URL.Path != internalPrefix && !strings.HasPrefix(req.URL.Path, internalPrefix+"/") {
		return errors.New("invalid regression scope")
	}
	key, err := internalKey()
	if err != nil {
		return err
	}
	at := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("X-Regression-Time", at)
	req.Header.Set("X-Regression-Actor", actor)
	req.Header.Set("X-Regression-Signature", internalSignature(key, req, body, at, actor))
	return nil
}
func InternalAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if WorkerSecretValid(c.Request) {
			c.Set("regression_actor", WorkerActor(c.Request))
			c.Next()
			return
		}
		key, err := internalKey()
		if err != nil {
			c.AbortWithStatusJSON(503, gin.H{"error": "regression_service_authority_unavailable"})
			return
		}
		at, actor := c.GetHeader("X-Regression-Time"), c.GetHeader("X-Regression-Actor")
		stamp, e := strconv.ParseInt(at, 10, 64)
		now := time.Now().Unix()
		if e != nil || stamp < now-60 || stamp > now+10 || len(actor) == 0 || len(actor) > 128 || strings.ContainsAny(actor, "\r\n") {
			c.AbortWithStatus(401)
			return
		}
		if c.Request.Body == nil {
			c.Request.Body = http.NoBody
		}
		body, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 12<<10))
		if e != nil {
			c.AbortWithStatus(413)
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		want := internalSignature(key, c.Request, body, at, actor)
		if !hmac.Equal([]byte(want), []byte(c.GetHeader("X-Regression-Signature"))) {
			c.AbortWithStatus(401)
			return
		}
		c.Set("regression_actor", actor)
		c.Next()
	}
}
