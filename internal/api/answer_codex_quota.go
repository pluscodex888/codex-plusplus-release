package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/codexquota"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/egress"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/serverassistant"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

const defaultCodexQuotaUsageURL = "https://chatgpt.com/backend-api/wham/usage"
const codexQuotaRefreshTimeout = 15 * time.Second

// The quota probe's wire identity.
//
// One identity on chatgpt.com. The probe is a credential-bound call to a
// chatgpt.com backend-api route that the relay also serves as business traffic,
// so it presents the business egress identity itself: the same pinned native
// transport and the same user agent, taken from egress.NormalizeCronetUserAgent
// instead of being restated here. Two fingerprints from one relay on one host is
// the defect this rules out, and there is nothing to keep in sync because the
// probe owns no identity of its own.
//
// Version red line. Every version-bearing field is derived from
// egress.CronetChromiumVersion, the Chromium generation the pinned native asset
// actually implements, and the platform and mobile hints are derived from the
// user agent above. A hint naming another generation would contradict the JA4
// the transport produces, so the values are computed, never written out by hand.
//
// Hint set. The probe sends the three client hints the official desktop client
// sends and no others; a wider set is a difference from that client, not extra
// fidelity.
//
// Not forged. Whatever only the real client can honestly produce stays absent:
// server-issued observation tokens, sentinel/anti-bot tokens, web build hashes,
// per-device and per-session ids, page fetch metadata and web-frontend markers.
// The relay is not the web client and does not claim to be one.
//
// History, from the official fingerprint library
// (native assets are not included in this public distribution),
// acceptance samples: the official Windows client bundles Chromium 151.0.7922.76
// (26.803.5235.0), 151.0.7922.137 (26.810.7004.0), 152.0.7977.64 (26.901.1978.0,
// 26.901.5280.0), 152.0.7977.83 (26.901.6511.0, 26.908.9136.0) and 153.0.8010.36
// (26.911.7940.0), and the official web client runs Chrome 154. No official
// sample carries 150, and the official generations drift between releases.
// Announcing 150 is therefore a self-consistent statement about our own
// transport rather than a copy of an official engine version: the value must
// stay equal to the Chromium build the pinned native asset implements, because
// that asset is what produces the JA4 the request is fingerprinted by. Copying
// an official number would announce a generation the native stack cannot back;
// real parity would require upgrading the asset, never restating a header.
const (
	codexQuotaEndpointPath = "/backend-api/wham/usage"
	// Locale is part of the observed client identity (oai-language and
	// Accept-Language are sent together by the real client).
	codexQuotaLanguage       = "zh-CN"
	codexQuotaAcceptLanguage = "zh-CN,zh;q=0.9"
)

// codexQuotaUserAgent is the business egress user agent, character for
// character: one relay, one browser identity on this host.
func codexQuotaUserAgent() string {
	return egress.NormalizeCronetUserAgent("")
}

// codexQuotaChromiumMajor is the major generation used by the User-Agent client
// hint brand list.
func codexQuotaChromiumMajor() string {
	major := egress.CronetChromiumVersion
	if index := strings.Index(major, "."); index >= 0 {
		major = major[:index]
	}
	return major
}

// codexQuotaPlatformHint is derived from the user agent, so the platform hint
// and the user agent can never describe two different platforms.
func codexQuotaPlatformHint() string {
	userAgent := codexQuotaUserAgent()
	switch {
	case strings.Contains(userAgent, "Windows"):
		return `"Windows"`
	case strings.Contains(userAgent, "Macintosh"):
		return `"macOS"`
	default:
		return `"Linux"`
	}
}

// codexQuotaMobileHint follows the user agent: a desktop browser identity is
// never a mobile one.
func codexQuotaMobileHint() string {
	if strings.Contains(codexQuotaUserAgent(), "Mobile") {
		return "?1"
	}
	return "?0"
}

// codexQuotaClientHintHeaders is the client-hint set paired with the user agent
// above, and it is exactly the set the official desktop client sends on this
// endpoint: the brand list, the mobile flag and the platform. Three hints, no
// more.
//
// The brand list matches the shape the official desktop client sends: the
// Chromium token, the Google Chrome brand at the same pinned generation, and the
// GREASE entry. The version is pinned to the native asset generation, so the
// declared brand can never be newer than the TLS stack that produces the
// handshake. Platform and mobile are derived from the user agent, so a hint can
// never describe a different client than the user agent beside it.
//
// The hints the desktop client does not send are deliberately not sent either:
// sec-ch-ua-arch, sec-ch-ua-bitness, sec-ch-ua-full-version,
// sec-ch-ua-full-version-list, sec-ch-ua-model and sec-ch-ua-platform-version.
// The platform-version hint is the clearest case: its value is an operating
// system build number that neither the user agent nor the native asset states,
// and the Windows build number it used to carry was exactly the platform split
// this probe no longer has.
func codexQuotaClientHintHeaders() map[string]string {
	major := codexQuotaChromiumMajor()
	return map[string]string{
		"sec-ch-ua":          `"Chromium";v="` + major + `", "Google Chrome";v="` + major + `", "Not A(Brand";v="99"`,
		"sec-ch-ua-mobile":   codexQuotaMobileHint(),
		"sec-ch-ua-platform": codexQuotaPlatformHint(),
	}
}

// codexQuotaNativeErrorClass reports the probe's category for a failed native
// round trip.
//
// The probe fails closed. A missing or unusable pinned native asset is not a
// reason to retry over Go TLS, because a Go TLS handshake would contradict the
// browser identity the request declares; instead the egress stage name is
// published verbatim, so an operator sees cronet_build_required (this build has
// no native ABI), a cronet_library* stage (the asset cannot be loaded) or
// cronet_network (the native engine could not finish the request). A failure
// that carries no egress stage keeps the probe's existing generic label, so the
// non-native routes this probe still serves change no meaning.
func codexQuotaNativeErrorClass(err error) string {
	if err == nil {
		return ""
	}
	if class := egress.Classify(err); strings.HasPrefix(class, "cronet") {
		return class
	}
	return "request_failed"
}

type answerCodexQuotaCard struct {
	Provider          string     `json:"provider"`
	CredentialValid   bool       `json:"credential_valid"`
	TestCard          bool       `json:"test_card"`
	CardID            string     `json:"card_id"`
	Name              string     `json:"name"`
	PlanType          string     `json:"plan_type,omitempty"`
	WeeklyUsedPercent *float64   `json:"weekly_used_percent,omitempty"`
	WeeklyResetAt     *time.Time `json:"weekly_reset_at,omitempty"`
	ResetCredits      *int       `json:"reset_credits,omitempty"`
	ObservedAt        *time.Time `json:"observed_at,omitempty"`
	SourceEpoch       string     `json:"source_epoch,omitempty"`
	SourceSequence    int64      `json:"source_sequence,omitempty"`
	CumulativePercent float64    `json:"cumulative_percent,omitempty"`
	SourceResetCount  int64      `json:"source_reset_count,omitempty"`
	LastResetKind     string     `json:"last_reset_kind,omitempty"`
	LastResetBefore   float64    `json:"last_reset_before,omitempty"`
	LastResetAfter    float64    `json:"last_reset_after,omitempty"`
	QuotaSource       string     `json:"quota_source,omitempty"`
	RefreshError      string     `json:"refresh_error,omitempty"`
	Priority          int        `json:"priority"`
	Weight            int        `json:"weight"`
	Disabled          bool       `json:"disabled"`
	Unavailable       bool       `json:"unavailable"`
}

type answerCodexCardWeightRequest struct {
	Weight int `json:"weight"`
}

func (s *Server) answerCodexQuotaSnapshots(c *gin.Context) {
	if !answerInternalAuthorized(c) {
		return
	}
	if s == nil || s.authManager == nil || s.codexQuotaStore == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "credential pool unavailable"})
		return
	}

	entries := s.authManager.List()
	// The refresh itself runs on the scheduler's per-card jittered cadence. The
	// polling path only registers unknown cards, so a client cannot synchronize
	// the pool by polling.
	for _, entry := range entries {
		if codexQuotaEntry(entry) {
			s.codexQuotaScheduler.bootstrap(codexQuotaCardID(entry), time.Now())
		}
	}
	entries = s.authManager.List()
	cards := make([]answerCodexQuotaCard, 0)
	for _, entry := range entries {
		if entry == nil || !answerCostCardProvider(entry.Provider) {
			continue
		}
		cardID := entry.EnsureIndex()
		if cardID == "" {
			cardID = entry.ID
		}
		name := strings.TrimSpace(entry.Label)
		if name == "" {
			name = strings.TrimSpace(entry.FileName)
		}
		if name == "" {
			name = "Codex card"
		}
		card := answerCodexQuotaCard{
			Provider:        strings.ToLower(strings.TrimSpace(entry.Provider)),
			CardID:          cardID,
			Name:            name,
			Priority:        answerAuthInt(entry, auth.AttributePriority, 0),
			Weight:          answerAuthInt(entry, auth.AttributeWeight, 1),
			Disabled:        entry.Disabled || entry.Status == auth.StatusDisabled,
			Unavailable:     auth.SchedulerWorkStatus(entry, time.Now()) != "schedulable",
			CredentialValid: answerAuthMetadataString(entry, "access_token") != "" && s.codexQuotaScheduler.lastError(cardID) == "",
			TestCard:        entry.Attributes["test_card"] == "true" || entry.Metadata["test_card"] == true,
			RefreshError:    s.codexQuotaScheduler.lastError(cardID),
		}
		if card.Provider != "codex" {
			// Provider quota windows are not interchangeable with Codex weekly usage.
			// Export inventory without inventing a consumption percentage.
			card.RefreshError = "quota_not_collected"
			cards = append(cards, card)
			continue
		}
		if snapshot, ok := s.codexQuotaStore.Latest(cardID, entry.ID); ok {
			card.QuotaSource = snapshot.Source
			card.PlanType = snapshot.PlanType
			usedPercent := snapshot.WeeklyUsedPercent
			card.WeeklyUsedPercent = &usedPercent
			card.ResetCredits = snapshot.ResetCredits
			card.SourceEpoch = snapshot.Epoch
			card.SourceSequence = snapshot.Sequence
			card.CumulativePercent = snapshot.CumulativePercent
			card.SourceResetCount = snapshot.ResetCount
			card.LastResetKind = snapshot.LastResetKind
			card.LastResetBefore = snapshot.LastResetBefore
			card.LastResetAfter = snapshot.LastResetAfter
			observedAt := snapshot.ObservedAt.UTC()
			card.ObservedAt = &observedAt
			if !snapshot.WeeklyResetAt.IsZero() {
				resetAt := snapshot.WeeklyResetAt.UTC()
				card.WeeklyResetAt = &resetAt
			}
		}
		cards = append(cards, card)
	}
	sort.Slice(cards, func(i, j int) bool {
		if cards[i].Priority != cards[j].Priority {
			return cards[i].Priority > cards[j].Priority
		}
		if cards[i].Name != cards[j].Name {
			return cards[i].Name < cards[j].Name
		}
		return cards[i].CardID < cards[j].CardID
	})

	c.JSON(http.StatusOK, gin.H{"cards": cards, "updated_at": time.Now().UTC()})
}

func (s *Server) refreshAnswerCodexQuota(ctx context.Context, entry *auth.Auth, cardID string) string {
	if cfg := serverassistant.CardConfigFromMetadata(entry.Metadata, entry.Attributes); cfg.Enabled {
		body, err := serverassistant.ReadAccountInfo(ctx, cfg, "quota")
		if err != nil {
			return err.Error()
		}
		return s.observeAnswerCodexQuota(ctx, entry, cardID, body)
	}
	accessToken := answerAuthMetadataString(entry, "access_token")
	if accessToken == "" {
		return "missing_access_token"
	}
	usageURL := strings.TrimSpace(s.codexQuotaUsageURL)
	if usageURL == "" {
		usageURL = defaultCodexQuotaUsageURL
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if err != nil {
		return "create_request_failed"
	}
	request.Header.Set("Authorization", "Bearer "+accessToken)
	request.Header.Set("Accept", "*/*")
	request.Header.Set("Accept-Language", codexQuotaAcceptLanguage)
	request.Header.Set("Priority", "u=1, i")
	request.Header.Set("User-Agent", codexQuotaUserAgent())
	request.Header.Set("Oai-Language", codexQuotaLanguage)
	for name, value := range codexQuotaClientHintHeaders() {
		request.Header.Set(name, value)
	}
	request.Header.Set("X-Openai-Target-Path", codexQuotaEndpointPath)
	request.Header.Set("X-Openai-Target-Route", codexQuotaEndpointPath)
	if accountID := answerAuthMetadataString(entry, "account_id"); accountID != "" {
		request.Header.Set("Chatgpt-Account-Id", accountID)
	}
	// No Content-Type: this is a bodyless GET, and the real client removes the
	// header for exactly that case before sending.
	//
	// The quota refresh is a relay-side health probe of its own credentials, not
	// user traffic: it presents the declared client identity above instead of the
	// relay's own name. What must not happen is a synchronized fan-out, so the
	// scheduler that calls this function owns a per-card jittered cadence.
	//
	// Transport. This endpoint is served to browser clients, so the probe runs on
	// the same pinned native stack as production chatgpt.com traffic and not on
	// the Go TLS stack. Every other origin keeps the previous behaviour. When the
	// native asset is unavailable the probe fails with the egress stage name
	// rather than falling back.
	client, err := s.mgmt.NewNativeCredentialHTTPClient(entry, codexQuotaRefreshTimeout, request)
	if err != nil {
		return codexQuotaNativeErrorClass(err)
	}
	response, err := client.Do(request)
	if err != nil {
		return codexQuotaNativeErrorClass(err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))
		return "http_" + strconv.Itoa(response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "read_response_failed"
	}
	return s.observeAnswerCodexQuota(ctx, entry, cardID, body)
}

func (s *Server) observeAnswerCodexQuota(ctx context.Context, entry *auth.Auth, cardID string, body []byte) string {
	snapshot, err := codexquota.SnapshotFromOfficialUsage(body, time.Now().UTC())
	if err != nil {
		return "invalid_response"
	}
	if !s.codexQuotaStore.ObserveActive(cardID, entry.ID, snapshot) {
		return "store_failed"
	}
	s.authManager.ObserveQuotaAvailability(ctx, entry.ID, s.authManager.EvaluationQuotaExhausted(entry.ID, snapshot), snapshot.LimitResetAt)
	if err := s.authManager.ObserveEvaluation(ctx, entry.ID, snapshot); err != nil {
		return "evaluation_observation_failed"
	}
	return ""
}

func answerAuthMetadataString(entry *auth.Auth, key string) string {
	if entry == nil || entry.Metadata == nil {
		return ""
	}
	value, _ := entry.Metadata[key].(string)
	return strings.TrimSpace(value)
}

func (s *Server) answerCodexCardWeight(c *gin.Context) {
	if !answerInternalAuthorized(c) {
		return
	}
	if s == nil || s.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "credential pool unavailable"})
		return
	}
	var request answerCodexCardWeightRequest
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || request.Weight < 1 || request.Weight > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "weight must be an integer between 1 and 100"})
		return
	}

	cardID := strings.TrimSpace(c.Param("card_id"))
	var target *auth.Auth
	for _, entry := range s.authManager.List() {
		if entry == nil || !strings.EqualFold(strings.TrimSpace(entry.Provider), "codex") {
			continue
		}
		if entry.EnsureIndex() == cardID || entry.ID == cardID {
			target = entry
			break
		}
	}
	if target == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Codex card not found"})
		return
	}
	if err := persistAnswerCodexCardWeight(target, request.Weight); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to persist Codex card weight"})
		return
	}
	if target.Metadata == nil {
		target.Metadata = make(map[string]any)
	}
	target.Metadata[auth.AttributeWeight] = request.Weight
	auth.ApplySchedulingAttributesFromMetadata(target)
	target.UpdatedAt = time.Now().UTC()
	if _, err := s.authManager.Update(c.Request.Context(), target); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update Codex card weight"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "card_id": cardID, "weight": request.Weight})
}

func persistAnswerCodexCardWeight(target *auth.Auth, weight int) error {
	if target == nil || !auth.IsPluginVirtualAuth(target) {
		return nil
	}
	path := strings.TrimSpace(target.Attributes[auth.AttributeVirtualSource])
	ordinal, err := strconv.Atoi(strings.TrimSpace(target.Attributes[auth.AttributeVirtualOrdinal]))
	if err != nil || ordinal < 0 || path == "" {
		return fmt.Errorf("invalid virtual auth source")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read virtual auth source: %w", err)
	}
	var records []map[string]any
	if err = json.Unmarshal(data, &records); err != nil {
		return fmt.Errorf("decode virtual auth source: %w", err)
	}
	if ordinal >= len(records) || records[ordinal] == nil {
		return fmt.Errorf("virtual auth record not found")
	}
	records[ordinal][auth.AttributeWeight] = weight
	updated, err := json.Marshal(records)
	if err != nil {
		return fmt.Errorf("encode virtual auth source: %w", err)
	}
	return atomicWriteAnswerAuthFile(path, updated)
}

func atomicWriteAnswerAuthFile(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".answer-auth-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp auth file: %w", err)
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err = temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("chmod temp auth file: %w", err)
	}
	if _, err = temp.Write(data); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write temp auth file: %w", err)
	}
	if err = temp.Close(); err != nil {
		return fmt.Errorf("close temp auth file: %w", err)
	}
	if err = os.Rename(tempPath, path); err != nil {
		if runtime.GOOS == "windows" {
			if errWrite := os.WriteFile(path, data, 0o600); errWrite == nil {
				return nil
			}
		}
		return fmt.Errorf("replace auth file: %w", err)
	}
	return nil
}

func answerAuthInt(entry *auth.Auth, key string, fallback int) int {
	if entry == nil || entry.Attributes == nil {
		return fallback
	}
	value, err := strconv.Atoi(strings.TrimSpace(entry.Attributes[key]))
	if err != nil {
		return fallback
	}
	return value
}

func answerCostCardProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codex", "xai", "antigravity":
		return true
	default:
		return false
	}
}
