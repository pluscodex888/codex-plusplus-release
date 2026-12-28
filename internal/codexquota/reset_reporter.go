package codexquota

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const resetReportDedupWindow = 15 * time.Minute

// ExternalResetReporter sends one best-effort report per detection bucket.
// The bearer token is read only from the process environment.
type ExternalResetReporter struct {
	endpoint string
	token    string
	source   string
	client   *http.Client
	now      func() time.Time

	mu         sync.Mutex
	lastBucket int64
}

func NewExternalResetReporterFromEnv() *ExternalResetReporter {
	token := strings.TrimSpace(os.Getenv("CODEX_RESET_REPORT_TOKEN"))
	if token == "" {
		if path := strings.TrimSpace(os.Getenv("CODEX_RESET_REPORT_TOKEN_FILE")); path != "" {
			if raw, err := os.ReadFile(path); err == nil {
				token = strings.TrimSpace(string(raw))
			}
		}
	}
	if token == "" {
		return nil
	}
	endpoint := strings.TrimSpace(os.Getenv("CODEX_RESET_REPORT_URL"))
	if endpoint == "" {
		return nil
	}
	source := strings.TrimSpace(os.Getenv("CODEX_RESET_REPORT_SOURCE"))
	if source == "" {
		source = "cpa-codex-quota"
	}
	return NewExternalResetReporter(endpoint, token, source, &http.Client{Timeout: 5 * time.Second})
}

func NewExternalResetReporter(endpoint, token, source string, client *http.Client) *ExternalResetReporter {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &ExternalResetReporter{
		endpoint:   strings.TrimSpace(endpoint),
		token:      strings.TrimSpace(token),
		source:     strings.TrimSpace(source),
		client:     client,
		now:        time.Now,
		lastBucket: -1,
	}
}

func (r *ExternalResetReporter) ReportReset(ctx context.Context, event ResetEvent) {
	if r == nil || r.endpoint == "" || r.token == "" {
		return
	}
	when := event.ObservedAt
	if when.IsZero() {
		when = r.now().UTC()
	} else {
		when = when.UTC()
	}
	bucket := when.Unix() / int64(resetReportDedupWindow/time.Second)
	r.mu.Lock()
	if bucket == r.lastBucket {
		r.mu.Unlock()
		return
	}
	r.lastBucket = bucket
	r.mu.Unlock()

	payload := map[string]any{
		"kind":       "reset_completed",
		"detectedAt": when.Format(time.RFC3339Nano),
		"resetType":  "global",
		"source":     r.source,
		"note":       fmt.Sprintf("Codex quota reset detected: remaining %.1f%% -> %.1f%%", event.BeforeRemainingPercent, event.AfterRemainingPercent),
		"id":         fmt.Sprintf("codex-reset-%d", bucket),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, r.endpoint, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Content-Type", "application/json")
	response, err := r.client.Do(req)
	if err != nil {
		return
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
}
