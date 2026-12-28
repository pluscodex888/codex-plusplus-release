package answeridentity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

const (
	answerRoleAdmin         = 2
	answerUserStatusEnabled = 1
	answerEmailVerified     = 1
	answerTokenCacheTTL     = 30 * time.Second
	answerTokenCacheLimit   = 1024
)

var (
	ErrInvalidCredentials = errors.New("invalid answer credentials")
	ErrUserUnavailable    = errors.New("answer user unavailable")
	ErrInsufficientRole   = errors.New("answer user role is not allowed")
)

type Principal struct {
	ID          string
	Username    string
	Email       string
	DisplayName string
	RoleIDs     []int
}

type ManagementAuthenticator struct {
	db              *sql.DB
	requireVerified bool
	allowedRoles    map[int]struct{}
	queryTimeout    time.Duration
	verifyURL       string
	httpClient      *http.Client
	// accessTokenCache keeps only successful, short-lived identity results. The
	// raw bearer is never retained; cache keys are SHA-256 digests. In-flight
	// requests for the same token share one upstream verification call so the
	// management poller cannot fan out five-second Answer checks.
	accessTokenMu       sync.Mutex
	accessTokenCache    map[string]accessTokenCacheEntry
	accessTokenInflight map[string]*accessTokenInflight
	accessTokenTTL      time.Duration
	accessTokenCacheMax int
}

type accessTokenCacheEntry struct {
	principal *Principal
	storedAt  time.Time
	expiresAt time.Time
}

type accessTokenInflight struct {
	done      chan struct{}
	principal *Principal
	err       error
}

type answerUser struct {
	ID          string
	Username    string
	Pass        string
	Email       string
	MailStatus  int
	Status      int
	DisplayName string
}

func ManagementEnabledFromEnv() bool {
	return envBool("ANSWER_AUTH_ENABLED", false) ||
		strings.TrimSpace(os.Getenv("ANSWER_AUTH_DSN")) != "" ||
		resolveVerifyURLFromEnv() != ""
}

func ManagementKeyFallbackEnabledFromEnv() bool {
	return envBool("ANSWER_AUTH_ALLOW_MANAGEMENT_KEY_FALLBACK", false)
}

func NewManagementAuthenticatorFromEnv() (*ManagementAuthenticator, error) {
	if !ManagementEnabledFromEnv() {
		return nil, nil
	}
	dsn := strings.TrimSpace(os.Getenv("ANSWER_AUTH_DSN"))
	verifyURL := resolveVerifyURLFromEnv()
	if dsn == "" && verifyURL == "" {
		return nil, fmt.Errorf("ANSWER_AUTH_DSN or ANSWER_AUTH_VERIFY_URL is required when ANSWER_AUTH_ENABLED=true")
	}
	var db *sql.DB
	if dsn != "" {
		driver, normalizedDSN := normalizeDSN(dsn)
		var err error
		db, err = sql.Open(driver, normalizedDSN)
		if err != nil {
			return nil, err
		}
		db.SetMaxIdleConns(envInt("ANSWER_AUTH_SQL_MAX_IDLE_CONNS", 2))
		db.SetMaxOpenConns(envInt("ANSWER_AUTH_SQL_MAX_OPEN_CONNS", 10))
		db.SetConnMaxLifetime(time.Duration(envInt("ANSWER_AUTH_SQL_MAX_LIFETIME", 60)) * time.Second)
	}

	return &ManagementAuthenticator{
		db:                  db,
		requireVerified:     envBool("ANSWER_AUTH_REQUIRE_VERIFIED_EMAIL", false),
		allowedRoles:        parseAllowedRoles(os.Getenv("ANSWER_AUTH_MANAGEMENT_ROLE_IDS")),
		queryTimeout:        time.Duration(envInt("ANSWER_AUTH_SQL_QUERY_TIMEOUT_SECONDS", 5)) * time.Second,
		verifyURL:           verifyURL,
		httpClient:          &http.Client{Timeout: time.Duration(envInt("ANSWER_AUTH_HTTP_TIMEOUT_SECONDS", 5)) * time.Second},
		accessTokenCache:    make(map[string]accessTokenCacheEntry),
		accessTokenInflight: make(map[string]*accessTokenInflight),
		accessTokenTTL:      answerTokenCacheTTL,
		accessTokenCacheMax: answerTokenCacheLimit,
	}, nil
}

func (a *ManagementAuthenticator) Authenticate(ctx context.Context, account string, password string) (*Principal, error) {
	if a == nil || a.db == nil {
		return nil, ErrInvalidCredentials
	}
	account = strings.TrimSpace(account)
	if account == "" || password == "" {
		return nil, ErrInvalidCredentials
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := a.queryTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	queryCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	user, err := a.findUser(queryCtx, account)
	if err != nil {
		return nil, err
	}
	if user.Pass == "" || bcrypt.CompareHashAndPassword([]byte(user.Pass), []byte(password)) != nil {
		return nil, ErrInvalidCredentials
	}
	if user.Status != answerUserStatusEnabled {
		return nil, ErrUserUnavailable
	}
	if a.requireVerified && user.MailStatus != answerEmailVerified {
		return nil, ErrUserUnavailable
	}

	roleIDs, err := a.roleIDs(queryCtx, user.ID)
	if err != nil {
		return nil, err
	}
	if !a.roleAllowed(roleIDs) {
		return nil, ErrInsufficientRole
	}

	return &Principal{
		ID:          user.ID,
		Username:    user.Username,
		Email:       strings.ToLower(strings.TrimSpace(user.Email)),
		DisplayName: user.DisplayName,
		RoleIDs:     roleIDs,
	}, nil
}

type answerAPIResponse struct {
	Data *answerSessionUser `json:"data"`
}

type answerSessionUser struct {
	ID          interface{} `json:"id"`
	Username    string      `json:"username"`
	Email       string      `json:"e_mail"`
	DisplayName string      `json:"display_name"`
	MailStatus  int         `json:"mail_status"`
	Status      string      `json:"status"`
	RoleID      int         `json:"role_id"`
}

func (a *ManagementAuthenticator) AuthenticateAccessToken(ctx context.Context, token string) (*Principal, error) {
	if a == nil {
		return nil, ErrInvalidCredentials
	}
	token = normalizeBearerToken(token)
	if token == "" || a.verifyURL == "" {
		return nil, ErrInvalidCredentials
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := accessTokenCacheKey(token)
	if principal, ok := a.accessTokenCached(key, time.Now()); ok {
		return clonePrincipal(principal), nil
	}

	// Join an existing verification for this token. A canceled waiter does not
	// cancel the shared upstream request; only its own caller returns early.
	if flight := a.joinAccessTokenVerification(key); flight != nil {
		select {
		case <-flight.done:
			if flight.err != nil {
				return nil, flight.err
			}
			return clonePrincipal(flight.principal), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	principal, err := a.verifyAccessToken(ctx, token)
	a.finishAccessTokenVerification(key, principal, err, time.Now())
	if err != nil {
		return nil, err
	}
	return clonePrincipal(principal), nil
}

// verifyAccessToken performs one uncached Answer verification. Callers must
// use AuthenticateAccessToken so successful results remain bounded and
// duplicate checks are coalesced.
func (a *ManagementAuthenticator) verifyAccessToken(ctx context.Context, token string) (*Principal, error) {
	timeout := a.queryTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	queryCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(queryCtx, http.MethodGet, a.verifyURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	client := a.httpClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, ErrInvalidCredentials
	}

	var payload answerAPIResponse
	if err = json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	if payload.Data == nil || strings.TrimSpace(payload.Data.Username) == "" {
		return nil, ErrInvalidCredentials
	}
	if payload.Data.Status != "" && payload.Data.Status != "normal" {
		return nil, ErrUserUnavailable
	}
	if a.requireVerified && payload.Data.MailStatus != answerEmailVerified {
		return nil, ErrUserUnavailable
	}

	roleIDs := []int{payload.Data.RoleID}
	if !a.roleAllowed(roleIDs) {
		return nil, ErrInsufficientRole
	}
	return &Principal{
		ID:          fmt.Sprint(payload.Data.ID),
		Username:    payload.Data.Username,
		Email:       strings.ToLower(strings.TrimSpace(payload.Data.Email)),
		DisplayName: payload.Data.DisplayName,
		RoleIDs:     roleIDs,
	}, nil
}

func accessTokenCacheKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func clonePrincipal(principal *Principal) *Principal {
	if principal == nil {
		return nil
	}
	copyPrincipal := *principal
	if len(principal.RoleIDs) > 0 {
		copyPrincipal.RoleIDs = append([]int(nil), principal.RoleIDs...)
	}
	return &copyPrincipal
}

func (a *ManagementAuthenticator) tokenCacheConfig() (time.Duration, int) {
	if a == nil {
		return 0, 0
	}
	ttl := a.accessTokenTTL
	if ttl <= 0 {
		ttl = answerTokenCacheTTL
	}
	maxEntries := a.accessTokenCacheMax
	if maxEntries <= 0 {
		maxEntries = answerTokenCacheLimit
	}
	return ttl, maxEntries
}

func (a *ManagementAuthenticator) accessTokenCached(key string, now time.Time) (*Principal, bool) {
	if a == nil || key == "" {
		return nil, false
	}
	a.accessTokenMu.Lock()
	defer a.accessTokenMu.Unlock()
	entry, ok := a.accessTokenCache[key]
	if !ok || entry.principal == nil {
		return nil, false
	}
	if !entry.expiresAt.After(now) {
		delete(a.accessTokenCache, key)
		return nil, false
	}
	return clonePrincipal(entry.principal), true
}

// joinAccessTokenVerification returns nil for the caller that owns a new
// flight, and the existing flight for all concurrent waiters.
func (a *ManagementAuthenticator) joinAccessTokenVerification(key string) *accessTokenInflight {
	a.accessTokenMu.Lock()
	defer a.accessTokenMu.Unlock()
	if a.accessTokenCache == nil {
		a.accessTokenCache = make(map[string]accessTokenCacheEntry)
	}
	if a.accessTokenInflight == nil {
		a.accessTokenInflight = make(map[string]*accessTokenInflight)
	}
	if flight, ok := a.accessTokenInflight[key]; ok {
		return flight
	}
	a.accessTokenInflight[key] = &accessTokenInflight{done: make(chan struct{})}
	return nil
}

func (a *ManagementAuthenticator) finishAccessTokenVerification(key string, principal *Principal, err error, now time.Time) {
	a.accessTokenMu.Lock()
	defer a.accessTokenMu.Unlock()
	flight := a.accessTokenInflight[key]
	if err == nil && principal != nil {
		ttl, maxEntries := a.tokenCacheConfig()
		if ttl > 0 && maxEntries > 0 {
			if len(a.accessTokenCache) >= maxEntries {
				oldestKey := ""
				var oldest time.Time
				for candidateKey, candidate := range a.accessTokenCache {
					if oldestKey == "" || candidate.storedAt.Before(oldest) {
						oldestKey, oldest = candidateKey, candidate.storedAt
					}
				}
				if oldestKey != "" {
					delete(a.accessTokenCache, oldestKey)
				}
			}
			a.accessTokenCache[key] = accessTokenCacheEntry{
				principal: clonePrincipal(principal), storedAt: now, expiresAt: now.Add(ttl),
			}
		}
	}
	if flight == nil {
		return
	}
	flight.principal = clonePrincipal(principal)
	flight.err = err
	delete(a.accessTokenInflight, key)
	close(flight.done)
}

func (a *ManagementAuthenticator) findUser(ctx context.Context, account string) (*answerUser, error) {
	user := &answerUser{}
	err := a.db.QueryRowContext(
		ctx,
		"SELECT id, username, pass, e_mail, mail_status, status, display_name FROM `user` WHERE username = ? OR LOWER(e_mail) = LOWER(?) LIMIT 1",
		account,
		account,
	).Scan(&user.ID, &user.Username, &user.Pass, &user.Email, &user.MailStatus, &user.Status, &user.DisplayName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	return user, nil
}

func (a *ManagementAuthenticator) roleIDs(ctx context.Context, userID string) ([]int, error) {
	rows, err := a.db.QueryContext(ctx, "SELECT role_id FROM user_role_rel WHERE user_id = ?", userID)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = rows.Close()
	}()

	roleIDs := make([]int, 0, 2)
	for rows.Next() {
		var roleID int
		if err = rows.Scan(&roleID); err != nil {
			return nil, err
		}
		roleIDs = append(roleIDs, roleID)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return roleIDs, nil
}

func (a *ManagementAuthenticator) roleAllowed(roleIDs []int) bool {
	for _, roleID := range roleIDs {
		if _, ok := a.allowedRoles[roleID]; ok {
			return true
		}
	}
	return false
}

func parseAllowedRoles(raw string) map[int]struct{} {
	out := map[int]struct{}{
		answerRoleAdmin: {},
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return out
	}
	out = make(map[int]struct{})
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	}) {
		roleID, err := strconv.Atoi(strings.TrimSpace(part))
		if err == nil && roleID > 0 {
			out[roleID] = struct{}{}
		}
	}
	if len(out) == 0 {
		out[answerRoleAdmin] = struct{}{}
	}
	return out
}

func normalizeDSN(dsn string) (string, string) {
	if path := sqlitePath(dsn); path != "" {
		return "sqlite", "file:" + path + "?mode=ro&_pragma=busy_timeout(5000)"
	}
	return "mysql", withParseTime(dsn)
}

func sqlitePath(dsn string) string {
	dsn = strings.TrimSpace(dsn)
	lower := strings.ToLower(dsn)
	switch {
	case strings.HasPrefix(lower, "sqlite://"):
		return strings.TrimSpace(dsn[len("sqlite://"):])
	case strings.HasPrefix(lower, "sqlite:"):
		return strings.TrimSpace(dsn[len("sqlite:"):])
	case strings.HasSuffix(lower, ".db"):
		return dsn
	default:
		return ""
	}
}

func withParseTime(dsn string) string {
	if strings.Contains(strings.ToLower(dsn), "parsetime=") {
		return dsn
	}
	if strings.Contains(dsn, "?") {
		return dsn + "&parseTime=true"
	}
	return dsn + "?parseTime=true"
}

func resolveVerifyURLFromEnv() string {
	if raw := strings.TrimSpace(os.Getenv("ANSWER_AUTH_VERIFY_URL")); raw != "" {
		return raw
	}
	base := strings.TrimSpace(os.Getenv("ANSWER_AUTH_BASE_URL"))
	if base == "" {
		base = strings.TrimSpace(os.Getenv("ANSWER_SITE_BASE_URL"))
	}
	if base == "" {
		return ""
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return ""
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/answer/api/v1/user/info"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func normalizeBearerToken(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parts := strings.SplitN(raw, " ", 2)
	if len(parts) == 2 && strings.EqualFold(strings.TrimSpace(parts[0]), "bearer") {
		return strings.TrimSpace(parts[1])
	}
	return raw
}

func envBool(name string, fallback bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	if raw == "" {
		return fallback
	}
	switch raw {
	case "1", "true", "yes", "y", "on":
		return true
	case "0", "false", "no", "n", "off":
		return false
	default:
		return fallback
	}
}

func envInt(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}
