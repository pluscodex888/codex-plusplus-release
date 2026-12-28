// Package management provides the management API handlers and middleware
// for configuring the server and managing auth files.
package management

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/answeridentity"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/auth/codex"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/buildinfo"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/pluginhost"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/pluginstore"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	sdkAuth "github.com/router-for-me/CLIProxyAPI/v7/sdk/auth"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
	"golang.org/x/crypto/bcrypt"
)

type attemptInfo struct {
	count        int
	blockedUntil time.Time
	lastActivity time.Time // track last activity for cleanup
}

// attemptCleanupInterval controls how often stale IP entries are purged
const attemptCleanupInterval = 1 * time.Hour

// attemptMaxIdleTime controls how long an IP can be idle before cleanup
const attemptMaxIdleTime = 2 * time.Hour

// Handler aggregates config reference, persistence path and helpers.
type Handler struct {
	cfg                     *config.Config
	configFilePath          string
	mu                      sync.Mutex
	reloadMu                sync.Mutex
	reloadGeneration        uint64
	appliedReloadGeneration uint64
	attemptsMu              sync.Mutex
	failedAttempts          map[string]*attemptInfo // keyed by client IP
	authManager             *coreauth.Manager
	tokenStore              coreauth.Store
	localPassword           string
	allowRemoteOverride     bool
	envSecret               string
	logDir                  string
	postAuthHook            coreauth.PostAuthHook
	postAuthPersistHook     coreauth.PostAuthHook
	pluginHost              *pluginhost.Host
	configReloadHook        func(context.Context, *config.Config)
	pluginStoreRegistryURL  string
	pluginStoreHTTPClient   pluginstore.HTTPDoer
	pluginReleaseCacheMu    sync.Mutex
	pluginReleaseCache      map[string]pluginReleaseCacheEntry
	answerAuth              *answeridentity.ManagementAuthenticator
	answerAuthErr           error
	answerKeyFallback       bool
	usageQueueKey           string
	proxyDiscoveryKey       string
	cpaManagementServiceKey string
	codexTokenRefresher     func(context.Context, string, int) (*codex.CodexTokenData, error)
	poolEvidence            atomic.Pointer[poolEvidenceSnapshot]
	poolRefresh             *poolRefreshCoordinator
}

type poolEvidenceSnapshot struct {
	models []poolcatalog.ModelEvidence
}

const proxyDiscoveryContextKey = "cliproxy.proxy_discovery"

type configReloadSnapshot struct {
	cfg        *config.Config
	generation uint64
}

// NewHandler creates a new management handler instance.
func NewHandler(cfg *config.Config, configFilePath string, manager *coreauth.Manager) *Handler {
	envSecret, _ := os.LookupEnv("MANAGEMENT_PASSWORD")
	envSecret = strings.TrimSpace(envSecret)
	answerAuth, answerAuthErr := answeridentity.NewManagementAuthenticatorFromEnv()
	if answerAuthErr != nil {
		log.WithError(answerAuthErr).Error("management: failed to initialize Answer identity auth")
	} else if answerAuth != nil {
		log.Info("management: Answer identity auth enabled")
	}

	h := &Handler{
		cfg:                 cfg,
		configFilePath:      configFilePath,
		failedAttempts:      make(map[string]*attemptInfo),
		authManager:         manager,
		tokenStore:          sdkAuth.GetTokenStore(),
		allowRemoteOverride: envSecret != "",
		envSecret:           envSecret,
		answerAuth:          answerAuth,
		answerAuthErr:       answerAuthErr,
		answerKeyFallback:   answeridentity.ManagementKeyFallbackEnabledFromEnv(),
		usageQueueKey:       loadUsageQueueKey(),
		proxyDiscoveryKey:   loadProxyDiscoveryKey(),
		cpaManagementServiceKey: loadFileBackedServiceKey(
			"CPA_MANAGEMENT_SERVICE_KEY_FILE",
			"CPA management service",
		),
	}
	h.codexTokenRefresher = func(ctx context.Context, refreshToken string, maxRetries int) (*codex.CodexTokenData, error) {
		return codex.NewCodexAuth(h.cfg).RefreshTokensWithRetry(ctx, refreshToken, maxRetries)
	}
	h.startAttemptCleanup()
	return h
}

// startAttemptCleanup launches a background goroutine that periodically
// removes stale IP entries from failedAttempts to prevent memory leaks.
func (h *Handler) startAttemptCleanup() {
	go func() {
		ticker := time.NewTicker(attemptCleanupInterval)
		defer ticker.Stop()
		for range ticker.C {
			h.purgeStaleAttempts()
		}
	}()
}

// purgeStaleAttempts removes IP entries that have been idle beyond attemptMaxIdleTime
// and whose ban (if any) has expired.
func (h *Handler) purgeStaleAttempts() {
	now := time.Now()
	h.attemptsMu.Lock()
	defer h.attemptsMu.Unlock()
	for ip, ai := range h.failedAttempts {
		// Skip if still banned
		if !ai.blockedUntil.IsZero() && now.Before(ai.blockedUntil) {
			continue
		}
		// Remove if idle too long
		if now.Sub(ai.lastActivity) > attemptMaxIdleTime {
			delete(h.failedAttempts, ip)
		}
	}
}

// NewHandler creates a new management handler instance.
func NewHandlerWithoutConfigFilePath(cfg *config.Config, manager *coreauth.Manager) *Handler {
	return NewHandler(cfg, "", manager)
}

// SetConfig updates the in-memory config reference when the server hot-reloads.
func (h *Handler) SetConfig(cfg *config.Config) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.cfg = cfg
	h.mu.Unlock()
}

// SetAuthManager updates the auth manager reference used by management endpoints.
func (h *Handler) SetAuthManager(manager *coreauth.Manager) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.authManager = manager
	h.mu.Unlock()
}

// SetPluginHost updates the plugin host used by plugin-backed management endpoints.
func (h *Handler) SetPluginHost(host *pluginhost.Host) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.pluginHost = host
	h.mu.Unlock()
}

// SetConfigReloadHook updates the callback used after management saves config changes.
func (h *Handler) SetConfigReloadHook(hook func(context.Context, *config.Config)) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.configReloadHook = hook
	h.mu.Unlock()
}

// reloadSnapshotConfigLocked clones the runtime config and assigns a reload generation.
// Callers must hold h.mu.
func (h *Handler) reloadSnapshotConfigLocked() configReloadSnapshot {
	if h == nil || h.cfg == nil {
		return configReloadSnapshot{}
	}
	h.reloadGeneration++
	return configReloadSnapshot{
		cfg:        h.cfg.CloneForRuntime(),
		generation: h.reloadGeneration,
	}
}

// saveConfigAndSnapshotLocked saves h.cfg and returns a full runtime config snapshot.
// Callers must hold h.mu.
func (h *Handler) saveConfigAndSnapshotLocked(c *gin.Context) (configReloadSnapshot, bool) {
	if !h.protectPoolConfigurationLocked(c) {
		return configReloadSnapshot{}, false
	}
	if errSave := config.SaveConfigPreserveComments(h.configFilePath, h.cfg); errSave != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to save config: %v", errSave)})
		return configReloadSnapshot{}, false
	}
	return h.reloadSnapshotConfigLocked(), true
}

// reloadConfigAfterManagementSave reloads from an independent config snapshot.
// Callers must pass a full Config clone captured immediately after a successful save.
func (h *Handler) reloadConfigAfterManagementSave(ctx context.Context, snapshot configReloadSnapshot) {
	if h == nil || snapshot.cfg == nil || snapshot.generation == 0 {
		return
	}
	h.reloadMu.Lock()
	defer h.reloadMu.Unlock()

	h.mu.Lock()
	if snapshot.generation < h.appliedReloadGeneration {
		h.mu.Unlock()
		return
	}
	hook := h.configReloadHook
	host := h.pluginHost
	h.mu.Unlock()
	if hook != nil {
		hook(ctx, snapshot.cfg)
	} else if host != nil {
		host.ApplyConfig(ctx, snapshot.cfg)
	}

	h.mu.Lock()
	if snapshot.generation > h.appliedReloadGeneration {
		h.appliedReloadGeneration = snapshot.generation
	}
	h.mu.Unlock()
}

// reloadConfigAfterManagementSaveAsync reloads from an independent config snapshot.
// Callers must pass a full Config clone captured immediately after a successful save.
func (h *Handler) reloadConfigAfterManagementSaveAsync(ctx context.Context, snapshot configReloadSnapshot) {
	if h == nil || snapshot.cfg == nil || snapshot.generation == 0 {
		return
	}
	reloadCtx := context.Background()
	if ctx != nil {
		reloadCtx = context.WithoutCancel(ctx)
	}
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.WithField("panic", recovered).Error("management: async config reload panicked")
			}
		}()
		h.reloadConfigAfterManagementSave(reloadCtx, snapshot)
	}()
}

// SetLocalPassword configures the runtime-local password accepted for localhost requests.
func (h *Handler) SetLocalPassword(password string) { h.localPassword = password }

func (h *Handler) AnswerManagementEnabled() bool {
	return h != nil && (h.answerAuth != nil || h.answerAuthErr != nil)
}

func (h *Handler) ProxyDiscoveryEnabled() bool {
	return h != nil && h.proxyDiscoveryKey != ""
}

func (h *Handler) CPAManagementServiceEnabled() bool {
	return h != nil && h.cpaManagementServiceKey != ""
}

func (h *Handler) RequireAnswerManagement(c *gin.Context) bool {
	if !h.AnswerManagementEnabled() {
		return true
	}
	allowed, statusCode, errMsg := h.AuthenticateAnswerManagementRequest(c)
	if !allowed {
		h.abortAnswerManagementAuth(c, statusCode, errMsg)
		return false
	}
	return true
}

// SetLogDirectory updates the directory where main.log should be looked up.
func (h *Handler) SetLogDirectory(dir string) {
	if dir == "" {
		return
	}
	if !filepath.IsAbs(dir) {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	h.logDir = dir
}

// SetPostAuthHook registers a hook to be called after auth record creation but before persistence.
func (h *Handler) SetPostAuthHook(hook coreauth.PostAuthHook) {
	h.postAuthHook = hook
}

// SetPostAuthPersistHook registers a hook to be called after auth persistence.
func (h *Handler) SetPostAuthPersistHook(hook coreauth.PostAuthHook) {
	h.postAuthPersistHook = hook
}

// Middleware enforces access control for management endpoints.
// All requests (local and remote) require a valid management key.
// Additionally, remote access requires allow-remote-management=true.
func (h *Handler) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-CPA-VERSION", buildinfo.Version)
		c.Header("X-CPA-COMMIT", buildinfo.Commit)
		c.Header("X-CPA-BUILD-DATE", buildinfo.BuildDate)
		c.Header("X-CPA-SUPPORT-PLUGIN", pluginhost.SupportPluginHeaderValue())

		// The usage collector is a service-to-service consumer, not an Answer
		// administrator. Authenticate only this narrow endpoint with its own
		// secret before the interactive Answer management middleware runs.
		if h.authenticateUsageQueueRequest(c) {
			c.Header("Cache-Control", "no-store")
			c.Next()
			return
		}

		// CPA Manager Plus needs complete management responses for auth-file
		// identity, quota and inspection. This machine identity remains separate
		// from both interactive Answer auth and proxy discovery.
		if h.authenticateCPAManagementServiceRequest(c) {
			c.Header("Cache-Control", "no-store")
			c.Next()
			return
		}

		// Proxy sampling needs only the configured proxy endpoints, never the
		// interactive management surface. Authorize exactly two read-only paths
		// with a dedicated file-backed key before Answer administrator auth.
		if h.authenticateProxyDiscoveryRequest(c) {
			c.Set(proxyDiscoveryContextKey, true)
			c.Header("Cache-Control", "no-store")
			c.Next()
			return
		}

		if h.AnswerManagementEnabled() {
			allowed, statusCode, errMsg := h.AuthenticateAnswerManagementRequest(c)
			if allowed {
				c.Next()
				return
			}
			if !h.answerKeyFallback {
				h.abortAnswerManagementAuth(c, statusCode, errMsg)
				return
			}
		}

		clientIP := c.ClientIP()
		localClient := clientIP == "127.0.0.1" || clientIP == "::1"

		// Accept either Authorization: Bearer <key> or X-Management-Key
		var provided string
		if ah := c.GetHeader("Authorization"); ah != "" {
			parts := strings.SplitN(ah, " ", 2)
			if len(parts) == 2 && strings.ToLower(parts[0]) == "bearer" {
				provided = parts[1]
			} else {
				provided = ah
			}
		}
		if provided == "" {
			provided = c.GetHeader("X-Management-Key")
		}

		allowed, statusCode, errMsg := h.AuthenticateManagementKey(clientIP, localClient, provided)
		if !allowed {
			c.AbortWithStatusJSON(statusCode, gin.H{"error": errMsg})
			return
		}
		c.Next()
	}
}

func loadUsageQueueKey() string {
	if value := strings.TrimSpace(os.Getenv("USAGE_QUEUE_KEY")); value != "" {
		return value
	}
	path := strings.TrimSpace(os.Getenv("USAGE_QUEUE_KEY_FILE"))
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		log.WithError(err).Error("management: failed to read usage queue key file")
		return ""
	}
	return strings.TrimSpace(string(data))
}

func loadProxyDiscoveryKey() string {
	return loadFileBackedServiceKey("PROXY_DISCOVERY_KEY_FILE", "proxy discovery")
}

func loadFileBackedServiceKey(environmentName string, label string) string {
	path := strings.TrimSpace(os.Getenv(environmentName))
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		log.WithError(err).Error("management: failed to read " + label + " key file")
		return ""
	}
	if len(data) > 4096 {
		log.Error("management: " + label + " key file exceeds 4096 bytes")
		return ""
	}
	key := strings.TrimSpace(string(data))
	if len(key) < 32 || strings.ContainsAny(key, " \t\r\n") {
		log.Error("management: " + label + " key file has an invalid format")
		return ""
	}
	return key
}

func (h *Handler) authenticateCPAManagementServiceRequest(c *gin.Context) bool {
	if h == nil || c == nil || c.Request == nil || h.cpaManagementServiceKey == "" ||
		!strings.HasPrefix(c.Request.URL.Path, "/v0/management/") {
		return false
	}
	authorization := strings.TrimSpace(c.GetHeader("Authorization"))
	parts := strings.SplitN(authorization, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return false
	}
	provided := strings.TrimSpace(parts[1])
	if provided == "" || len(provided) > 4096 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(h.cpaManagementServiceKey)) == 1
}

func (h *Handler) authenticateUsageQueueRequest(c *gin.Context) bool {
	if h == nil || c == nil || c.Request == nil || h.usageQueueKey == "" {
		return false
	}
	if c.Request.Method != http.MethodGet || c.Request.URL.Path != "/v0/management/usage-queue" {
		return false
	}
	provided := strings.TrimSpace(c.GetHeader("X-Usage-Queue-Key"))
	if provided == "" || len(provided) > 4096 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(h.usageQueueKey)) == 1
}

func (h *Handler) authenticateProxyDiscoveryRequest(c *gin.Context) bool {
	if h == nil || c == nil || c.Request == nil || h.proxyDiscoveryKey == "" ||
		c.Request.Method != http.MethodGet || c.Request.URL.RawQuery != "" ||
		c.Request.ContentLength != 0 || len(c.Request.TransferEncoding) != 0 {
		return false
	}
	switch c.Request.URL.Path {
	case "/v0/management/config", "/v0/management/auth-files":
	default:
		return false
	}
	authorization := strings.TrimSpace(c.GetHeader("Authorization"))
	parts := strings.SplitN(authorization, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return false
	}
	provided := strings.TrimSpace(parts[1])
	if provided == "" || len(provided) > 4096 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(h.proxyDiscoveryKey)) == 1
}

func isProxyDiscoveryRequest(c *gin.Context) bool {
	return c != nil && c.GetBool(proxyDiscoveryContextKey)
}

// AnswerTokenLogin exchanges an Answer administrator bearer for a host-only
// management session. The bearer is accepted only in a POST body and never
// placed in a redirect URL.
func (h *Handler) AnswerTokenLogin(c *gin.Context) {
	if h == nil || c == nil || c.Request == nil {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if !trustedAnswerLoginOrigin(c.GetHeader("Origin")) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "untrusted login origin"})
		return
	}
	redirect := strings.TrimSpace(c.PostForm("redirect"))
	if redirect == "" {
		redirect = "/management.html"
	}
	if redirect != "/management.html" {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid redirect"})
		return
	}
	token := strings.TrimSpace(c.PostForm("answer_token"))
	if token == "" || h.answerAuth == nil || h.answerAuthErr != nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid answer credentials"})
		return
	}
	principal, err := h.answerAuth.AuthenticateAccessToken(c.Request.Context(), token)
	if err != nil || principal == nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid answer credentials"})
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     "answer_token",
		Value:    token,
		Path:     "/",
		MaxAge:   8 * 60 * 60,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusSeeOther, redirect+"?answer_session=1")
}

func trustedAnswerLoginOrigin(origin string) bool {
	origin = strings.TrimSpace(strings.ToLower(origin))
	trusted := strings.TrimSpace(strings.ToLower(os.Getenv("PANEL_TRUSTED_ORIGIN")))
	return trusted != "" && strings.HasPrefix(trusted, "https://") && origin == trusted
}

func (h *Handler) AuthenticateAnswerManagementRequest(c *gin.Context) (bool, int, string) {
	if h == nil {
		return false, http.StatusForbidden, "answer identity auth disabled"
	}
	if h.answerAuthErr != nil {
		return false, http.StatusInternalServerError, "answer identity auth unavailable"
	}
	if h.answerAuth == nil {
		return false, http.StatusForbidden, "answer identity auth disabled"
	}
	if principal, handled, statusCode, errMsg := h.authenticateAnswerTokenRequest(c); handled {
		if principal == nil {
			return false, statusCode, errMsg
		}
		setAnswerPrincipal(c, principal)
		return true, 0, ""
	}
	account, password, ok := answerCredentialsFromRequest(c)
	if !ok {
		return false, http.StatusUnauthorized, "missing answer credentials"
	}
	principal, err := h.answerAuth.Authenticate(c.Request.Context(), account, password)
	if err != nil {
		switch {
		case errors.Is(err, answeridentity.ErrInvalidCredentials):
			return false, http.StatusUnauthorized, "invalid answer credentials"
		case errors.Is(err, answeridentity.ErrUserUnavailable):
			return false, http.StatusForbidden, "answer account unavailable"
		case errors.Is(err, answeridentity.ErrInsufficientRole):
			return false, http.StatusForbidden, "answer account is not allowed to manage this service"
		default:
			log.WithError(err).Error("management: Answer identity authentication failed")
			return false, http.StatusInternalServerError, "answer identity auth unavailable"
		}
	}
	setAnswerPrincipal(c, principal)
	return true, 0, ""
}

func (h *Handler) abortAnswerManagementAuth(c *gin.Context, statusCode int, errMsg string) {
	c.AbortWithStatusJSON(statusCode, gin.H{"error": errMsg})
}

func (h *Handler) authenticateAnswerTokenRequest(c *gin.Context) (*answeridentity.Principal, bool, int, string) {
	tokens := answerAccessTokensFromRequest(c)
	if len(tokens) == 0 {
		return nil, false, 0, ""
	}
	for _, token := range tokens {
		principal, err := h.answerAuth.AuthenticateAccessToken(c.Request.Context(), token)
		if err == nil {
			return principal, true, 0, ""
		}
		switch {
		case errors.Is(err, answeridentity.ErrInvalidCredentials),
			errors.Is(err, answeridentity.ErrUserUnavailable),
			errors.Is(err, answeridentity.ErrInsufficientRole):
			continue
		default:
			log.WithError(err).Error("management: Answer token authentication failed")
			return nil, true, http.StatusInternalServerError, "answer identity auth unavailable"
		}
	}
	return nil, true, http.StatusUnauthorized, "invalid answer credentials"
}

func setAnswerPrincipal(c *gin.Context, principal *answeridentity.Principal) {
	if c == nil || principal == nil {
		return
	}
	c.Set("answer_user_id", principal.ID)
	c.Set("answer_username", principal.Username)
	c.Set("answer_email", principal.Email)
}

func answerAccessTokensFromRequest(c *gin.Context) []string {
	if c == nil {
		return nil
	}
	candidates := []string{
		c.GetHeader("X-Answer-Token"),
		c.Query("answer_token"),
		c.Query("access_token"),
		c.Query("token"),
	}
	for _, name := range []string{"answer_access_token", "answer_token", "access_token"} {
		if cookie, err := c.Cookie(name); err == nil {
			candidates = append(candidates, cookie)
		}
	}

	out := make([]string, 0, len(candidates))
	seen := map[string]struct{}{}
	for _, candidate := range candidates {
		token := strings.TrimSpace(candidate)
		if token == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(token), "bearer ") {
			token = strings.TrimSpace(token[len("bearer "):])
		}
		if token == "" {
			continue
		}
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		out = append(out, token)
	}
	return out
}

func answerCredentialsFromRequest(c *gin.Context) (string, string, bool) {
	if c == nil {
		return "", "", false
	}
	if account, password, ok := answerCredentialsFromHeaderPair(c, "X-Answer-Username", "X-Answer-Password"); ok {
		return account, password, true
	}
	if account, password, ok := answerCredentialsFromHeaderPair(c, "X-Management-Username", "X-Management-Password"); ok {
		return account, password, true
	}

	authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
	if authHeader != "" {
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) == 2 {
			switch strings.ToLower(strings.TrimSpace(parts[0])) {
			case "basic":
				if account, password, ok := answerCredentialsFromBasic(parts[1]); ok {
					return account, password, true
				}
			case "bearer":
				if account, password, ok := answerCredentialsFromToken(parts[1]); ok {
					return account, password, true
				}
			default:
				if account, password, ok := answerCredentialsFromToken(authHeader); ok {
					return account, password, true
				}
			}
		} else if account, password, ok := answerCredentialsFromToken(authHeader); ok {
			return account, password, true
		}
	}

	return answerCredentialsFromToken(c.GetHeader("X-Management-Key"))
}

func answerCredentialsFromHeaderPair(c *gin.Context, accountHeader string, passwordHeader string) (string, string, bool) {
	account := strings.TrimSpace(c.GetHeader(accountHeader))
	password := c.GetHeader(passwordHeader)
	if account == "" || password == "" {
		return "", "", false
	}
	return account, password, true
}

func answerCredentialsFromBasic(raw string) (string, string, bool) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return "", "", false
	}
	return splitAnswerCredential(string(decoded))
}

func answerCredentialsFromToken(raw string) (string, string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", false
	}
	if strings.HasPrefix(strings.ToLower(raw), "answer:") {
		raw = strings.TrimSpace(raw[len("answer:"):])
	}
	if account, password, ok := splitAnswerCredential(raw); ok {
		return account, password, true
	}
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil {
		return splitAnswerCredential(string(decoded))
	}
	return "", "", false
}

func splitAnswerCredential(raw string) (string, string, bool) {
	account, password, ok := strings.Cut(raw, ":")
	account = strings.TrimSpace(account)
	if !ok || account == "" || password == "" {
		return "", "", false
	}
	return account, password, true
}

// AuthenticateManagementKey verifies the provided management key for the given client.
// It mirrors the behaviour of Middleware() so non-HTTP callers can reuse the same logic.
func (h *Handler) AuthenticateManagementKey(clientIP string, localClient bool, provided string) (bool, int, string) {
	const maxFailures = 5
	const banDuration = 30 * time.Minute

	if h == nil {
		return false, http.StatusForbidden, "remote management disabled"
	}

	cfg := h.cfg
	var (
		allowRemote bool
		secretHash  string
	)
	if cfg != nil {
		allowRemote = cfg.RemoteManagement.AllowRemote
		secretHash = cfg.RemoteManagement.SecretKey
	}
	if h.allowRemoteOverride {
		allowRemote = true
	}
	envSecret := h.envSecret

	now := time.Now()
	h.attemptsMu.Lock()
	ai := h.failedAttempts[clientIP]
	if ai != nil && !ai.blockedUntil.IsZero() {
		if now.Before(ai.blockedUntil) {
			remaining := ai.blockedUntil.Sub(now).Round(time.Second)
			h.attemptsMu.Unlock()
			return false, http.StatusForbidden, fmt.Sprintf("IP banned due to too many failed attempts. Try again in %s", remaining)
		}
		// Ban expired, reset state
		ai.blockedUntil = time.Time{}
		ai.count = 0
	}
	h.attemptsMu.Unlock()

	if !localClient && !allowRemote {
		return false, http.StatusForbidden, "remote management disabled"
	}

	fail := func() {
		h.attemptsMu.Lock()
		aip := h.failedAttempts[clientIP]
		if aip == nil {
			aip = &attemptInfo{}
			h.failedAttempts[clientIP] = aip
		}
		aip.count++
		aip.lastActivity = time.Now()
		if aip.count >= maxFailures {
			aip.blockedUntil = time.Now().Add(banDuration)
			aip.count = 0
		}
		h.attemptsMu.Unlock()
	}

	reset := func() {
		h.attemptsMu.Lock()
		if ai := h.failedAttempts[clientIP]; ai != nil {
			ai.count = 0
			ai.blockedUntil = time.Time{}
		}
		h.attemptsMu.Unlock()
	}

	if secretHash == "" && envSecret == "" {
		return false, http.StatusForbidden, "remote management key not set"
	}

	if provided == "" {
		fail()
		return false, http.StatusUnauthorized, "missing management key"
	}

	if localClient {
		if lp := h.localPassword; lp != "" {
			if subtle.ConstantTimeCompare([]byte(provided), []byte(lp)) == 1 {
				reset()
				return true, 0, ""
			}
		}
	}

	if envSecret != "" && subtle.ConstantTimeCompare([]byte(provided), []byte(envSecret)) == 1 {
		reset()
		return true, 0, ""
	}

	if secretHash == "" || bcrypt.CompareHashAndPassword([]byte(secretHash), []byte(provided)) != nil {
		fail()
		return false, http.StatusUnauthorized, "invalid management key"
	}

	reset()

	return true, 0, ""
}

// persist saves the current in-memory config to disk.
func (h *Handler) persist(c *gin.Context) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.persistLocked(c)
}

// persistLocked saves the current in-memory config to disk.
// It expects the caller to hold h.mu.
func (h *Handler) persistLocked(c *gin.Context) bool {
	if !h.protectPoolConfigurationLocked(c) {
		return false
	}
	// Preserve comments when writing
	if err := config.SaveConfigPreserveComments(h.configFilePath, h.cfg); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to save config: %v", err)})
		return false
	}
	snapshot := h.reloadSnapshotConfigLocked()
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	var reqCtx context.Context
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	h.reloadConfigAfterManagementSaveAsync(reqCtx, snapshot)
	return true
}

// Helper methods for simple types
func (h *Handler) updateBoolField(c *gin.Context, set func(bool)) {
	var body struct {
		Value *bool `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Value == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	set(*body.Value)
	h.persist(c)
}

func (h *Handler) updateIntField(c *gin.Context, set func(int)) {
	var body struct {
		Value *int `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Value == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	set(*body.Value)
	h.persist(c)
}

func (h *Handler) updateStringField(c *gin.Context, set func(string)) {
	var body struct {
		Value *string `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Value == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	set(*body.Value)
	h.persist(c)
}
