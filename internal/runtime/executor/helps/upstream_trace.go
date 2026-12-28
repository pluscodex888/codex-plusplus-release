package helps

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// TraceUpstreamHTTPClient preserves the selected transport and streams each
// observed byte to a restricted local ledger. No credential headers, URL query,
// cookies or auth records enter the ledger. Bodies are lossless base64 chunks,
// except authenticated portable history requests, which log byte counts only.
func TraceUpstreamHTTPClient(client *http.Client, cfg *config.Config, auth *cliproxyauth.Auth) *http.Client {
	if client == nil || cfg == nil || !cfg.ThirdPartyRequestLog.Enabled || auth == nil || cfg.AuthDir == "" {
		return client
	}
	provider, kind := auth.Provider, auth.Provider
	for _, p := range cfg.OpenAICompatibility {
		if util.OpenAICompatibleProviderKey(p.Name) == provider {
			kind = p.ProviderType
			break
		}
	}
	if len(cfg.ThirdPartyRequestLog.Providers) > 0 {
		match := false
		for _, v := range cfg.ThirdPartyRequestLog.Providers {
			if strings.EqualFold(v, kind) || strings.EqualFold(v, provider) {
				match = true
			}
		}
		if !match {
			return client
		}
	}
	dir, err := util.ResolveAuthDir(cfg.AuthDir)
	if err != nil {
		log.Warn("upstream_trace_directory_unavailable")
		return client
	}
	copyClient := *client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	days := cfg.ThirdPartyRequestLog.RetentionDays
	if days <= 0 {
		days = 7
	}
	copyClient.Transport = &upstreamTraceTransport{base: base, dir: filepath.Join(dir, ".upstream-request-logs"), provider: provider, days: days}
	return &copyClient
}

type upstreamTraceTransport struct {
	base          http.RoundTripper
	dir, provider string
	days          int
}
type upstreamTraceFile struct {
	mu             sync.Mutex
	file           *os.File
	failed, closed bool
	requestID      string
	protected      bool
}

func (f *upstreamTraceFile) event(kind string, fields map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || f.failed {
		return
	}
	fields["event"] = kind
	fields["time"] = time.Now().UTC().Format(time.RFC3339Nano)
	fields["request_id"] = f.requestID
	if err := json.NewEncoder(f.file).Encode(fields); err != nil {
		f.failed = true
		log.WithField("request_id", f.requestID).Error("upstream_trace_write_failed")
	}
}
func (f *upstreamTraceFile) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		if err := f.file.Close(); err != nil {
			log.WithField("request_id", f.requestID).Error("upstream_trace_close_failed")
		}
	}
}

func (t *upstreamTraceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	id := logging.GetRequestID(req.Context())
	if id == "" {
		if c := ginContextFrom(req.Context()); c != nil {
			id = logging.GetGinRequestID(c)
		}
	}
	if id == "" {
		id = logging.GenerateRequestID()
	}
	dir := filepath.Join(t.dir, time.Now().UTC().Format("2006-01-02"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		log.WithField("request_id", id).Error("upstream_trace_create_failed")
		return t.base.RoundTrip(req)
	}
	file, err := os.CreateTemp(dir, "exchange-*.jsonl")
	if err != nil {
		log.WithField("request_id", id).Error("upstream_trace_create_failed")
		return t.base.RoundTrip(req)
	}
	f := &upstreamTraceFile{file: file, requestID: id, protected: nativehistory.ProtectedLogging(req.Context())}
	u := *req.URL
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	if f.protected {
		f.event("request", map[string]any{"provider": t.provider, "method": req.Method, "encoding": "metadata-only", "schema": 1, "protected_history": true})
	} else {
		f.event("request", map[string]any{"provider": t.provider, "method": req.Method, "url": u.String(), "content_type": req.Header.Get("Content-Type"), "encoding": "base64", "schema": 1})
	}
	if c := ginContextFrom(req.Context()); c != nil {
		if body, exists := c.Get(logging.RequestBodyContextKey); exists {
			switch b := body.(type) {
			case []byte:
				f.bodyEvent("client_input", b)
			case string:
				f.bodyEvent("client_input", []byte(b))
			}
		}
	}
	copyReq := req.Clone(req.Context())
	if req.Body != nil {
		copyReq.Body = &upstreamTraceBody{ReadCloser: req.Body, trace: f, side: "request"}
	} else {
		f.event("request_end", map[string]any{"bytes": 0, "eof": true})
	}
	response, err := t.base.RoundTrip(copyReq)
	if err != nil {
		f.event("transport_error", map[string]any{"class": traceErrorClass(req.Context(), err)})
		f.close()
		return response, err
	}
	if f.protected {
		f.event("response", map[string]any{"status": response.StatusCode, "protected_history": true})
	} else {
		f.event("response", map[string]any{"status": response.StatusCode, "content_type": response.Header.Get("Content-Type"), "content_encoding": response.Header.Get("Content-Encoding"), "upstream_request_id": response.Header.Get("X-Request-ID")})
	}
	response.Body = &upstreamTraceBody{ReadCloser: response.Body, trace: f, side: "response", finish: true}
	// Retention only visits this dedicated schema's completed date directories;
	// it never touches ordinary logs, auth cards, or release evidence.
	pruneUpstreamTraces(t.dir, t.days)
	return response, nil
}

func (f *upstreamTraceFile) bodyEvent(kind string, body []byte) {
	if f.protected {
		f.event(kind, map[string]any{"bytes": len(body), "redacted": true})
		return
	}
	f.event(kind, map[string]any{"body_base64": body})
}

type upstreamTraceBody struct {
	io.ReadCloser
	mu                 sync.Mutex
	trace              *upstreamTraceFile
	side               string
	bytes              int64
	eof, ended, finish bool
}

func (b *upstreamTraceBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	if n > 0 {
		b.bytes += int64(n)
		b.trace.bodyEvent(b.side+"_body", p[:n])
	}
	if err != nil {
		b.eof = err == io.EOF
		b.end(err)
	}
	return n, err
}
func (b *upstreamTraceBody) end(err error) {
	if b.ended {
		return
	}
	b.ended = true
	fields := map[string]any{"bytes": b.bytes, "eof": b.eof}
	if err != nil && err != io.EOF {
		fields["read_error"] = true
	}
	b.trace.event(b.side+"_end", fields)
	if b.finish {
		b.trace.close()
	}
}
func (b *upstreamTraceBody) Close() error {
	err := b.ReadCloser.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.end(err)
	return err
}
func traceErrorClass(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		return ctx.Err().Error()
	}
	if e, ok := err.(interface{ Timeout() bool }); ok && e.Timeout() {
		return "timeout"
	}
	return "transport_error"
}

var upstreamTracePrune struct {
	sync.Mutex
	last map[string]time.Time
}

func pruneUpstreamTraces(root string, days int) {
	upstreamTracePrune.Lock()
	defer upstreamTracePrune.Unlock()
	if upstreamTracePrune.last == nil {
		upstreamTracePrune.last = map[string]time.Time{}
	}
	now := time.Now().UTC()
	if now.Sub(upstreamTracePrune.last[root]) < time.Hour {
		return
	}
	upstreamTracePrune.last[root] = now
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	cutoff := now.AddDate(0, 0, -days)
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		date, err := time.Parse("2006-01-02", entry.Name())
		if err != nil || date.After(cutoff) {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, file := range files {
			if file.Type().IsRegular() && strings.HasPrefix(file.Name(), "exchange-") && strings.HasSuffix(file.Name(), ".jsonl") {
				info, err := file.Info()
				if err != nil || !info.ModTime().Before(cutoff) {
					continue
				}
				if err := os.Remove(filepath.Join(dir, file.Name())); err != nil {
					log.Warn("upstream_trace_retention_failed")
				}
			}
		}
	}
}
