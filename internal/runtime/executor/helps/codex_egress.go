package helps

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/egress"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/egress/nativewss"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// The shared pool is bounded across all configuration snapshots. Route keys
// include authority, account scope, profile and proxy credentials.
var codexHTTPPool = egress.NewPool(32, time.Minute)

// NewCodexHTTPClient adapts provider configuration without exposing provider
// structs to the final-hop transport module. Established streams have no timeout.
func NewCodexHTTPClient(ctx context.Context, cfg *config.Config, auth *cliproxyauth.Auth) *http.Client {
	if client := ProxyBackupHTTPClient(ctx, cfg, auth, func(next context.Context, selected *cliproxyauth.Auth) *http.Client {
		return NewCodexHTTPClient(next, cfg, selected)
	}); client != nil {
		return client
	}
	opts := egress.Options{ProxySource: "direct"}
	engine := ""
	mode := ""
	if cfg != nil {
		opts.ProxyURL = strings.TrimSpace(cfg.ProxyURL)
		if opts.ProxyURL != "" {
			opts.ProxySource = "global"
		}
		engine = cfg.CodexEgress.Engine
		mode = cfg.CodexEgress.ConnectionMode
		opts.Profile = cfg.CodexEgress.Profile
		opts.NativeLibrary = strings.TrimSpace(cfg.CodexEgress.NativeLibrary)
	}
	if auth != nil {
		opts.Scope = auth.ID
		if p := strings.TrimSpace(auth.ProxyURL); p != "" {
			opts.ProxyURL = p
			opts.ProxySource = "auth"
		}
	}
	globalNative := cfg != nil && cfg.NativeWSSDefault
	if auth != nil && nativewss.NativeWSSRouteEnabled(globalNative, auth.Attributes, auth.Metadata) {
		// HTTP/SSE must honor the same effective policy as WSS. A context
		// transport or a failed native load must never bypass this selection.
		engine, mode, opts.Profile = "cronet", "dedicated", egress.Cronet150
		if opts.NativeLibrary == "" {
			opts.NativeLibrary = egress.ReleaseCronetLibrary()
		}
	}
	userAgent := egress.Chrome133BrowserUserAgent
	if engine == "cronet" {
		userAgent = egress.NormalizeCronetUserAgent("")
	} else if strings.EqualFold(engine, "go") || opts.Profile == egress.GoTLS {
		userAgent = egress.CodexRelayUserAgent
	}
	opts.Observer = func(e egress.Event) {
		if engine == "cronet" {
			// This route is meant to be exclusive, so every event on it — including
			// a refusal to build the native transport — must stay visible with its
			// real attribution. Logging the same text for a healthy native request
			// and for a native failure would make "the fingerprint route broke"
			// indistinguishable from "the fingerprint route worked".
			//
			// The production LogFormatter renders only allowlisted Data keys, so
			// structured fields alone would be dropped and the line would lose the
			// engine attribution entirely. The attribution therefore goes into the
			// message, which is always rendered; the same values stay as fields for
			// allowlisted consumers.
			fields := nativeEgressLogFields(e)
			entry := log.WithField("request_id", logging.GetRequestID(ctx))
			for name, value := range fields {
				entry = entry.WithField(name, value)
			}
			entry.Info(nativeEgressLogMessage(fields))
			return
		}
		log.WithFields(log.Fields{"phase": e.Phase, "authority": e.Authority, "engine": e.Engine, "profile": e.Profile, "proxy_source": e.ProxySource, "route_id": e.RouteID, "protocol": e.Protocol, "reused": e.Reused, "resumed": e.Resumed, "status": e.Status, "error_class": e.ErrorClass, "ua_source": e.UserAgentSource}).Debug("codex egress")
	}
	var rt http.RoundTripper
	if ctx != nil {
		rt, _ = ctx.Value("cliproxy.roundtripper").(http.RoundTripper)
	}
	return ObservePoolHTTPClient(ctx, &http.Client{Transport: &egress.Selector{Options: opts, ContextTransport: rt, UserAgent: userAgent, Engine: engine, ConnectionMode: mode, Pool: codexHTTPPool, NativeRequired: globalNative}, CheckRedirect: egress.RedirectPolicy}, auth)
}

// nativeEgressLogFields renders one native-egress observation for the audit log.
//
// transport names the engine the event was actually observed on, so a selection
// refusal is never reported as a healthy native request. error_class carries the
// refusal stage (egress.Classify already maps a selector stage error to its
// stage name, for example cronet_build_required or cronet_library_required), and
// stays empty only on a genuinely successful native event.
func nativeEgressLogFields(e egress.Event) log.Fields {
	transport := "native_cronet"
	if e.Engine != "" && e.Engine != "cronet" {
		transport = "native_cronet_" + e.Engine
	}
	return log.Fields{
		"transport":       transport,
		"phase":           e.Phase,
		"engine":          e.Engine,
		"profile":         e.Profile,
		"protocol":        e.Protocol,
		"status":          e.Status,
		"error_class":     e.ErrorClass,
		"failure_class":   e.FailureClass,
		"failure_detail":  e.FailureDetail,
		"failure_message": e.FailureMessage,
	}
}

// nativeEgressLogMessage renders the same observation as flat text.
//
// The production LogFormatter keeps only allowlisted Data keys, so an event
// logged with fields alone would render as a bare message and lose the engine,
// phase and refusal stage. The message is always rendered, so the load-bearing
// attribution is repeated here.
func nativeEgressLogMessage(fields log.Fields) string {
	message := "codex egress: transport=" + fmt.Sprint(fields["transport"])
	for _, name := range []string{"phase", "protocol", "status", "error_class", "failure_class", "failure_detail", "failure_message"} {
		value, ok := fields[name]
		if !ok {
			continue
		}
		// A refused event carries no HTTP status; printing status=0 would read as
		// a real zero response.
		if status, isInt := value.(int); isInt && status <= 0 {
			continue
		}
		if fmt.Sprint(value) == "" {
			continue
		}
		message += " " + name + "=" + fmt.Sprint(value)
	}
	return message
}
