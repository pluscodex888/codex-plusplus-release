package egress

import (
	"errors"
	"net/http"
	"strings"
)

// Selector resolves configured routing per request. An explicitly configured
// route wins over a context transport; otherwise the default route is direct.
type Selector struct {
	Options          Options
	ContextTransport http.RoundTripper
	// UserAgent is the final-hop identity for the selected provider profile.
	// It is applied only to chatgpt.com so custom non-GPT endpoints keep their
	// provider-specific headers and transport policy.
	UserAgent      string
	Engine         string
	ConnectionMode string
	Pool           *Pool
	// NativeRequired is set by the global Codex native-egress policy. When it
	// is enabled, chatgpt.com must be dispatched through Cronet; accepting a
	// context transport or another engine here would silently reintroduce the
	// Go TLS path.
	NativeRequired bool
}

func (s *Selector) RoundTrip(req *http.Request) (response *http.Response, err error) {
	opts := s.Options
	engine := strings.ToLower(strings.TrimSpace(s.Engine))
	dispatched := false
	defer func() {
		if err != nil && !dispatched {
			closeRequestBody(req)
			if opts.Observer != nil {
				authority := ""
				if req != nil && req.URL != nil {
					authority = req.URL.Host
				}
				event := Event{Phase: "config", Authority: authority, Engine: engine, Profile: opts.Profile, ProxySource: opts.ProxySource}
				observeFailure(&event, err)
				opts.Observer(event)
			}
		}
	}()
	if req == nil || req.URL == nil {
		return nil, errors.New("egress: request URL required")
	}
	if strings.EqualFold(req.URL.Hostname(), "chatgpt.com") && strings.TrimSpace(s.UserAgent) != "" {
		if req.Header == nil {
			req.Header = make(http.Header)
		}
		req.Header.Set("User-Agent", s.UserAgent)
	}
	if s.NativeRequired && strings.EqualFold(req.URL.Hostname(), "chatgpt.com") && engine != "cronet" {
		return nil, &stageError{stage: "native_required"}
	}
	if engine != "" && engine != "utls" && engine != "go" && engine != "cronet" {
		return nil, &stageError{stage: "engine_unavailable"}
	}
	if s.ConnectionMode != "" && s.ConnectionMode != "dedicated" && s.ConnectionMode != "pooled" {
		return nil, &stageError{stage: "connection_mode"}
	}
	if s.Options.Profile != "" && s.Options.Profile != Chrome133 && s.Options.Profile != GoTLS && s.Options.Profile != Cronet150 {
		return nil, &stageError{stage: "profile"}
	}
	if engine != "cronet" && s.Options.Profile == Cronet150 {
		return nil, &stageError{stage: "profile"}
	}
	if engine == "cronet" {
		if s.Options.Profile != "" && s.Options.Profile != Cronet150 {
			return nil, &stageError{stage: "cronet_profile"}
		}
		if s.ConnectionMode == "pooled" {
			return nil, &stageError{stage: "cronet_connection_mode"}
		}
		if !strings.EqualFold(req.URL.Hostname(), "chatgpt.com") || req.URL.Scheme != "https" {
			return nil, &stageError{stage: "cronet_origin"}
		}
		if opts.Profile == "" {
			opts.Profile = Cronet150
		}
		if err := s.resolveProxy(req, &opts); err != nil {
			return nil, err
		}
		t, err := newCronetTransport(opts)
		if err != nil {
			return nil, err
		}
		dispatched = true
		return t.RoundTrip(req)
	}
	if opts.ProxyURL == "" && s.ContextTransport != nil {
		e := Event{Phase: "headers", Authority: req.URL.Host, Engine: "context", Profile: "unknown", ProxySource: "context", UserAgentSource: userAgentSource(req)}
		dispatched = true
		resp, err := s.ContextTransport.RoundTrip(req)
		if resp != nil {
			e.Status = resp.StatusCode
			e.Protocol = resp.Proto
		}
		observeFailure(&e, err)
		if opts.Observer != nil {
			opts.Observer(e)
		}
		return resp, err
	}
	if err := s.resolveProxy(req, &opts); err != nil {
		return nil, err
	}
	// The default is deliberately restricted to the existing Codex TLS boundary.
	if opts.Profile == "" {
		opts.Profile = Chrome133
	}
	if !strings.EqualFold(req.URL.Hostname(), "chatgpt.com") || req.URL.Scheme != "https" || engine == "go" {
		opts.Profile = GoTLS
	}
	if s.ConnectionMode == "pooled" {
		if s.Pool == nil {
			return nil, &stageError{stage: "pool_unavailable"}
		}
		if opts.Scope == "" {
			return nil, &stageError{stage: "pool_scope_required"}
		}
		dispatched = true
		return s.Pool.RoundTrip(opts, req)
	}
	t, err := New(opts)
	if err != nil {
		return nil, err
	}
	dispatched = true
	return t.RoundTrip(req)
}

func (s *Selector) resolveProxy(_ *http.Request, opts *Options) error {
	if strings.TrimSpace(opts.ProxyURL) == "" {
		opts.ProxyURL = "direct"
		opts.ProxySource = "direct"
	}
	return nil
}

func (s *Selector) CloseIdleConnections() {
	if s.Pool != nil && s.ConnectionMode == "pooled" {
		s.Pool.CloseIdleConnections()
	}
}
