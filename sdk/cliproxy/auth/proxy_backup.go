package auth

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/proxyutil"
)

const proxyBackupHold = 30 * time.Minute

// ProxyBackupStatus deliberately excludes proxy URLs and credentials.
type ProxyBackupStatus struct {
	Enabled             bool      `json:"enabled"`
	Mode                string    `json:"mode"`
	Active              string    `json:"active"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
	NextCheck           time.Time `json:"next_check,omitempty"`
}

type proxyBackupConfig struct {
	primary, backup, mode string
	enabled               bool
}
type proxyBackupState struct {
	config    proxyBackupConfig
	updatedAt time.Time
	status    ProxyBackupStatus
	timer     *time.Timer
}
type proxyBackupController struct {
	mu     sync.Mutex
	states map[string]*proxyBackupState
	now    func() time.Time
	probe  func(context.Context, string) bool
	hold   time.Duration
}

var cardProxyBackups = newProxyBackupController()

func newProxyBackupController() *proxyBackupController {
	return &proxyBackupController{states: make(map[string]*proxyBackupState), now: time.Now, probe: probeProxySocket, hold: proxyBackupHold}
}

func proxyBackupSettings(auth *Auth, global string) proxyBackupConfig {
	c := proxyBackupConfig{primary: strings.TrimSpace(global), mode: "auto"}
	if auth == nil {
		return c
	}
	if strings.TrimSpace(auth.ProxyURL) != "" {
		c.primary = strings.TrimSpace(auth.ProxyURL)
	}
	c.backup, _ = auth.Metadata["proxy_backup_url"].(string)
	c.backup = strings.TrimSpace(c.backup)
	c.enabled, _ = auth.Metadata["proxy_backup_enabled"].(bool)
	if mode, _ := auth.Metadata["proxy_backup_mode"].(string); mode == "primary" || mode == "backup" {
		c.mode = mode
	}
	p, pe := proxyutil.Parse(c.primary)
	b, be := proxyutil.Parse(c.backup)
	c.enabled = c.enabled && auth.ID != "" && pe == nil && be == nil && p.Mode == proxyutil.ModeProxy && b.Mode == proxyutil.ModeProxy && c.primary != c.backup
	return c
}

func ProxyBackupEnabled(auth *Auth, global string) bool {
	return proxyBackupSettings(auth, global).enabled
}

func (c *proxyBackupController) stateLocked(id string, config proxyBackupConfig, updatedAt time.Time) *proxyBackupState {
	state := c.states[id]
	if state != nil && updatedAt.Before(state.updatedAt) {
		return state
	}
	if state != nil && state.config == config {
		state.updatedAt = updatedAt
		return state
	}
	if state != nil && state.timer != nil {
		state.timer.Stop()
	}
	state = &proxyBackupState{config: config, updatedAt: updatedAt, status: ProxyBackupStatus{Enabled: config.enabled, Mode: config.mode, Active: "primary"}}
	if config.enabled && config.mode == "backup" {
		state.status.Active = "backup"
	}
	c.states[id] = state
	return state
}

// SyncProxyBackup applies manual edits immediately, including stopping a pending probe.
func SyncProxyBackup(auth *Auth, global string) ProxyBackupStatus {
	if auth == nil {
		return ProxyBackupStatus{Mode: "auto", Active: "primary"}
	}
	cardProxyBackups.mu.Lock()
	defer cardProxyBackups.mu.Unlock()
	return cardProxyBackups.stateLocked(auth.ID, proxyBackupSettings(auth, global), auth.UpdatedAt).status
}

func ForgetProxyBackup(id string) {
	cardProxyBackups.mu.Lock()
	defer cardProxyBackups.mu.Unlock()
	if state := cardProxyBackups.states[id]; state != nil && state.timer != nil {
		state.timer.Stop()
	}
	delete(cardProxyBackups.states, id)
}

// ProxyBackupAttempt pins one connection's route. Late results from old settings
// cannot change the new settings or undo a manual selection.
type ProxyBackupAttempt struct {
	controller *proxyBackupController
	id         string
	state      *proxyBackupState
	active     string
}

func (c *proxyBackupController) selectRoute(auth *Auth, global string) (*Auth, *ProxyBackupAttempt) {
	if auth == nil {
		return auth, nil
	}
	config := proxyBackupSettings(auth, global)
	c.mu.Lock()
	state := c.stateLocked(auth.ID, config, auth.UpdatedAt)
	config = state.config
	active := state.status.Active
	c.mu.Unlock()
	clone := auth.Clone()
	clone.ProxyURL = config.primary
	if clone.ProxyURL == "" {
		clone.ProxyURL = "direct"
	}
	if active == "backup" {
		clone.ProxyURL = config.backup
	}
	if !config.enabled {
		return clone, nil
	}
	return clone, &ProxyBackupAttempt{controller: c, id: auth.ID, state: state, active: active}
}

func SelectProxyBackup(auth *Auth, global string) (*Auth, *ProxyBackupAttempt) {
	return cardProxyBackups.selectRoute(auth, global)
}

// Observe never replays a request. HTTP errors and cancellations do not count.
// A transport failure counts only if a separate TCP connection to the configured
// primary proxy is also unavailable. Upstream/TLS/auth failures alone cannot switch.
func (a *ProxyBackupAttempt) Observe(ctx context.Context, connected bool, err error) {
	if a == nil || a.active != "primary" || a.state.config.mode != "auto" {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		return
	}
	if !connected && err == nil {
		return
	}
	available := connected
	if !connected {
		if ctx == nil {
			ctx = context.Background()
		}
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		available = a.controller.probe(probeCtx, a.state.config.primary)
		cancel()
		if ctx.Err() != nil {
			return
		}
	}
	c := a.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states[a.id] != a.state || a.state.status.Active != "primary" {
		return
	}
	if available {
		a.state.status.ConsecutiveFailures = 0
		return
	}
	a.state.status.ConsecutiveFailures++
	if a.state.status.ConsecutiveFailures >= 3 {
		a.state.status.Active = "backup"
		c.scheduleLocked(a.id, a.state)
	}
}

func (c *proxyBackupController) scheduleLocked(id string, state *proxyBackupState) {
	state.status.NextCheck = c.now().Add(c.hold)
	state.timer = time.AfterFunc(c.hold, func() { c.recheck(id, state) })
}

func (c *proxyBackupController) recheck(id string, state *proxyBackupState) {
	c.mu.Lock()
	valid := c.states[id] == state && state.status.Active == "backup" && state.config.mode == "auto"
	c.mu.Unlock()
	if !valid {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	available := c.probe(ctx, state.config.primary)
	cancel()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states[id] != state {
		return
	}
	if available {
		state.status.Active = "primary"
		state.status.ConsecutiveFailures = 0
		state.status.NextCheck = time.Time{}
		return
	}
	c.scheduleLocked(id, state)
}

func probeProxySocket(ctx context.Context, raw string) bool {
	setting, err := proxyutil.Parse(raw)
	if err != nil || setting.Mode != proxyutil.ModeProxy {
		return false
	}
	port := setting.URL.Port()
	if port == "" {
		port = "1080"
		if setting.URL.Scheme == "http" {
			port = "80"
		}
		if setting.URL.Scheme == "https" {
			port = "443"
		}
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(setting.URL.Hostname(), port))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
