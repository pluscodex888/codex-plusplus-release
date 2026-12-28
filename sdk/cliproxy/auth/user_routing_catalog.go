package auth

import "os"
import (
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	nethtml "golang.org/x/net/html"
)

type RoutingIllustration struct {
	URL    string `json:"url"`
	Alt    string `json:"alt"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type RoutingNotice struct {
	Title        string               `json:"title"`
	HTML         *string              `json:"html"`
	Illustration *RoutingIllustration `json:"illustration"`
}

type RoutingChannelDescription struct {
	IdleTimeoutSeconds               int     `json:"idle_timeout_seconds"`
	ReturningReservedSessionsPerCard int     `json:"returning_reserved_sessions_per_card"`
	ReturningUserWindowSeconds       int     `json:"returning_user_window_seconds"`
	ID                               string  `json:"id"`
	DisplayName                      string  `json:"display_name"`
	Priority                         int     `json:"priority"`
	IconKey                          string  `json:"icon_key"`
	DescriptionHTML                  *string `json:"description_html"`
}

type RoutingCatalog struct {
	CatalogVersion string                      `json:"catalog_version"`
	PolicyVersion  string                      `json:"policy_version"`
	ServerTime     time.Time                   `json:"server_time"`
	Notice         RoutingNotice               `json:"notice"`
	Channels       []RoutingChannelDescription `json:"channels"`
}

func defaultRoutingCatalog() RoutingCatalog {
	return RoutingCatalog{Notice: RoutingNotice{Title: "会话通道使用说明"}, Channels: []RoutingChannelDescription{
		{ID: "vip2", DisplayName: "VIP2 通道", Priority: 300, IconKey: "vip2"},
		{ID: "vip1", DisplayName: "VIP1 通道", Priority: 200, IconKey: "vip1"},
		{ID: "short", DisplayName: "普通通道", Priority: 100, IconKey: "standard"},
	}}
}

var routingColorPattern = regexp.MustCompile(`^(?:#[0-9a-fA-F]{3}|#[0-9a-fA-F]{4}|#[0-9a-fA-F]{6}|#[0-9a-fA-F]{8}|black|white|red|green|blue|orange|yellow|purple|gray|grey|teal|navy|maroon|olive|silver|lime|aqua|fuchsia|transparent|currentColor)$`)
var routingPlaceholderPattern = regexp.MustCompile(`\{\{([^{}]+)\}\}`)

func sanitizeRoutingHTML(raw *string, byteLimit int) (*string, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	if len(*raw) > byteLimit || !utf8.ValidString(*raw) {
		return nil, routingError(400, "INVALID_DESCRIPTION_SIZE")
	}
	for _, match := range routingPlaceholderPattern.FindAllStringSubmatch(*raw, -1) {
		switch match[1] {
		case "window_hours", "window_session_limit", "vip2_limit", "vip1_limit":
		default:
			return nil, routingError(400, "UNKNOWN_NOTICE_PLACEHOLDER")
		}
	}
	doc, err := nethtml.Parse(strings.NewReader(*raw))
	if err != nil {
		return nil, routingError(400, "INVALID_DESCRIPTION_HTML")
	}
	allowed := map[string]bool{"p": true, "br": true, "strong": true, "em": true, "ul": true, "ol": true, "li": true, "span": true, "mark": true}
	dropped := map[string]bool{"script": true, "style": true, "iframe": true, "object": true, "svg": true, "math": true, "form": true, "noscript": true, "template": true, "head": true}
	var output, visible strings.Builder
	var render func(*nethtml.Node, int)
	render = func(node *nethtml.Node, depth int) {
		if depth > 128 {
			return
		}
		if node.Type == nethtml.TextNode {
			output.WriteString(html.EscapeString(node.Data))
			visible.WriteString(node.Data)
			return
		}
		if node.Type != nethtml.ElementNode && node.Type != nethtml.DocumentNode {
			return
		}
		if dropped[node.Data] {
			return
		}
		keep := allowed[node.Data]
		if keep {
			output.WriteByte('<')
			output.WriteString(node.Data)
			if node.Data == "span" || node.Data == "mark" {
				var styles []string
				for _, attr := range node.Attr {
					if attr.Key != "style" {
						continue
					}
					for _, style := range strings.Split(attr.Val, ";") {
						parts := strings.SplitN(style, ":", 2)
						if len(parts) != 2 {
							continue
						}
						property, value := strings.ToLower(strings.TrimSpace(parts[0])), strings.TrimSpace(parts[1])
						if (property == "color" || property == "background-color") && routingColorPattern.MatchString(value) {
							styles = append(styles, property+":"+value)
						}
					}
				}
				if len(styles) > 0 {
					output.WriteString(` style="` + html.EscapeString(strings.Join(styles, ";")) + `"`)
				}
			}
			output.WriteByte('>')
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			render(child, depth+1)
		}
		if keep && node.Data != "br" {
			output.WriteString("</" + node.Data + ">")
		}
	}
	render(doc, 0)
	if strings.TrimSpace(visible.String()) == "" {
		return nil, nil
	}
	clean := output.String()
	return &clean, nil
}

func validateRoutingCatalog(input RoutingCatalog) (RoutingCatalog, error) {
	if strings.TrimSpace(input.Notice.Title) == "" || utf8.RuneCountInString(input.Notice.Title) > 60 {
		return input, routingError(400, "INVALID_NOTICE_TITLE")
	}
	var err error
	input.Notice.HTML, err = sanitizeRoutingHTML(input.Notice.HTML, 32<<10)
	if err != nil {
		return input, err
	}
	if input.Notice.Illustration != nil {
		image := input.Notice.Illustration
		parsed, parseErr := url.Parse(image.URL)
		// Only first-party published static assets are accepted. The desktop also
		// enforces a 512 KiB download cap and never evaluates SVG or active content.
		if parseErr != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Port() != "" ||
			(os.Getenv("PANEL_ASSET_HOST") == "" || parsed.Hostname() != os.Getenv("PANEL_ASSET_HOST")) || !strings.HasPrefix(parsed.Path, "/static/") ||
			(!strings.HasSuffix(strings.ToLower(parsed.Path), ".png") && !strings.HasSuffix(strings.ToLower(parsed.Path), ".webp") && !strings.HasSuffix(strings.ToLower(parsed.Path), ".jpg")) ||
			strings.TrimSpace(image.Alt) == "" || utf8.RuneCountInString(image.Alt) > 200 || image.Width < 1 || image.Width > 2048 || image.Height < 1 || image.Height > 2048 {
			return input, routingError(400, "INVALID_NOTICE_ILLUSTRATION")
		}
	}
	if len(input.Channels) != 3 {
		return input, routingError(400, "INVALID_CHANNEL_CATALOG")
	}
	defaults := defaultRoutingCatalog()
	byID := map[string]RoutingChannelDescription{}
	for _, channel := range input.Channels {
		if _, duplicate := byID[channel.ID]; duplicate {
			return input, routingError(400, "INVALID_CHANNEL_CATALOG")
		}
		if strings.TrimSpace(channel.DisplayName) == "" || utf8.RuneCountInString(channel.DisplayName) > 24 {
			return input, routingError(400, "INVALID_CHANNEL_NAME")
		}
		channel.DescriptionHTML, err = sanitizeRoutingHTML(channel.DescriptionHTML, 8<<10)
		if err != nil {
			return input, err
		}
		byID[channel.ID] = channel
	}
	for index, channel := range defaults.Channels {
		value, exists := byID[channel.ID]
		if !exists {
			return input, routingError(400, "INVALID_CHANNEL_CATALOG")
		}
		value.Priority, value.IconKey = channel.Priority, channel.IconKey
		setRoutingChannelRules(&value)
		input.Channels[index] = value
	}
	return input, nil
}

func configuredRoutingCatalog(r *userRoutingState, now time.Time) RoutingCatalog {
	result := defaultRoutingCatalog()
	if r.Catalog != nil {
		result = *r.Catalog
		result.Channels = append([]RoutingChannelDescription(nil), r.Catalog.Channels...)
	}
	result.CatalogVersion, result.PolicyVersion, result.ServerTime = r.CatalogVersion, r.PolicyVersion, now.UTC()
	for index := range result.Channels {
		setRoutingChannelRules(&result.Channels[index])
	}
	return result
}

// Rule metadata is server-owned even when an older saved catalog is loaded.
func setRoutingChannelRules(channel *RoutingChannelDescription) {
	channel.IdleTimeoutSeconds = int(admissionIdleTimeout(channel.ID).Seconds())
	channel.ReturningReservedSessionsPerCard, channel.ReturningUserWindowSeconds = 0, 0
	if channel.ID == "vip2" {
		channel.ReturningReservedSessionsPerCard = vip2ReturningSlots
		channel.ReturningUserWindowSeconds = int(vip2ReturningWindow.Seconds())
	}
}

func renderRoutingCatalog(r *userRoutingState, now time.Time) RoutingCatalog {
	result := configuredRoutingCatalog(r, now)
	replacements := strings.NewReplacer("{{window_hours}}", strconv.FormatFloat(float64(r.Policy.WindowSeconds)/3600, 'f', -1, 64),
		"{{window_session_limit}}", strconv.Itoa(r.Policy.WindowLimit), "{{vip2_limit}}", strconv.Itoa(r.Policy.Vip2Limit), "{{vip1_limit}}", strconv.Itoa(r.Policy.Vip1Limit))
	if result.Notice.HTML != nil {
		rendered := replacements.Replace(*result.Notice.HTML)
		result.Notice.HTML = &rendered
	}
	if result.Notice.HTML == nil {
		result.Notice.Illustration = nil
	}
	for index, channel := range result.Channels {
		if channel.DescriptionHTML != nil {
			rendered := replacements.Replace(*channel.DescriptionHTML)
			result.Channels[index].DescriptionHTML = &rendered
		}
	}
	return result
}

func (m *Manager) RoutingCatalog(now time.Time) (RoutingCatalog, error) {
	var result RoutingCatalog
	store, cfg, err := m.routingAuthority()
	if err != nil {
		return result, err
	}
	err = store.routingTransaction(now, cfg, func(state *admissionState) error { result = renderRoutingCatalog(state.Routing, now); return nil })
	return result, err
}

// Editors read the sanitized template; rendering placeholders is a client-view
// operation and must never freeze policy values during an unrelated text edit.
func (m *Manager) RoutingCatalogConfiguration(now time.Time) (RoutingCatalog, error) {
	var result RoutingCatalog
	store, cfg, err := m.routingAuthority()
	if err != nil {
		return result, err
	}
	err = store.routingTransaction(now, cfg, func(state *admissionState) error {
		result = configuredRoutingCatalog(state.Routing, now)
		return nil
	})
	return result, err
}

func (m *Manager) SetRoutingCatalog(input RoutingCatalog, expected string, preview bool, now time.Time, actor ...string) (RoutingCatalog, error) {
	validated, err := validateRoutingCatalog(input)
	if err != nil {
		return RoutingCatalog{}, err
	}
	store, cfg, err := m.routingAuthority()
	if err != nil {
		return RoutingCatalog{}, err
	}
	var result RoutingCatalog
	err = store.routingTransaction(now, cfg, func(state *admissionState) error {
		r := state.Routing
		if preview {
			copyState := *r
			copyState.Catalog = &validated
			result = renderRoutingCatalog(&copyState, now)
			return nil
		}
		if expected == "" || expected != r.CatalogVersion {
			return routingError(409, "CATALOG_VERSION_CONFLICT")
		}
		previous, version := r.Catalog, r.CatalogVersion
		r.Catalog = &validated
		r.CatalogVersion = "catalog_" + uuid.NewString()
		r.auditConfiguration("catalog", version, r.CatalogVersion, previous, validated, actor)
		r.appendEvent("", RoutingEvent{Type: "catalog_changed", OccurredAt: now.UTC(), CatalogVersion: r.CatalogVersion})
		result = renderRoutingCatalog(r, now)
		return nil
	})
	return result, err
}

func (m *Manager) RoutingCapabilities(p RoutingPrincipal, now time.Time) (map[string]any, error) {
	if err := validateRoutingPrincipal(p); err != nil {
		return nil, err
	}
	p, err := m.resolveRoutingPoolPolicy(p)
	if err != nil {
		return nil, err
	}
	store, cfg, err := m.routingAuthority()
	if err != nil {
		return nil, err
	}
	var result map[string]any
	err = store.routingTransaction(now, cfg, func(state *admissionState) error {
		r := state.Routing
		mode, reason := r.routingMode(p, now)
		var reasonValue any
		if reason != "" {
			reasonValue = reason
		}
		result = map[string]any{"enabled": r.Managed && r.Policy.Enabled, "mode": mode, "matching_enabled": mode == "enabled", "reason_code": reasonValue,
			"history_complete_since": r.HistoryCompleteSince, "policy_version": r.PolicyVersion, "catalog_version": r.CatalogVersion, "server_time": now.UTC(),
			"capabilities": []string{"session_options", "channel_admission", "session_restore", "cursor_events", "safe_html_notice"}, "refresh_after_seconds": 30, "session_refresh_seconds": 5}
		if !r.Managed {
			result["capabilities"] = []string{}
			result["reason_code"] = "LEGACY_POLICY_ACTIVE"
		}
		result["credential_group"] = normalizeAdmissionPool(p.Group)
		if !effectiveRoutingPoolPolicy(state, p).matching {
			result["enabled"], result["matching_enabled"] = false, false
			result["mode"], result["reason_code"] = "disabled", "FEATURE_DISABLED"
			result["capabilities"] = []string{}
		}
		return nil
	})
	return result, err
}

func (m *Manager) UserRoutingPolicyStatus() (UserRoutingPolicyStatus, error) {
	store, _, err := m.routingAuthority()
	if err != nil {
		return UserRoutingPolicyStatus{}, err
	}
	return store.UserRoutingPolicy()
}

func (m *Manager) SetUserRoutingPolicy(policy UserRoutingPolicy, expected string, actor ...string) (UserRoutingPolicyStatus, error) {
	if err := policy.Validate(); err != nil {
		failure := routingError(422, "INVALID_USER_ROUTING_POLICY")
		failure.Message = err.Error()
		return UserRoutingPolicyStatus{}, failure
	}
	store, _, err := m.routingAuthority()
	if err != nil {
		return UserRoutingPolicyStatus{}, err
	}
	result, err := store.SetUserRoutingPolicy(policy, expected, actor...)
	if err != nil && err.Error() == "POLICY_VERSION_CONFLICT" {
		return result, routingError(409, "POLICY_VERSION_CONFLICT")
	}
	return result, err
}

type RoutingCatalogStatus struct {
	RoutingCatalog
	Defaults          RoutingCatalog `json:"defaults"`
	ConfiguredVersion string         `json:"configured_version"`
	EffectiveVersion  string         `json:"effective_version"`
	ApplyStatus       string         `json:"apply_status"`
}

func RoutingCatalogAdminStatus(catalog RoutingCatalog) RoutingCatalogStatus {
	return RoutingCatalogStatus{RoutingCatalog: catalog, Defaults: defaultRoutingCatalog(), ConfiguredVersion: catalog.CatalogVersion, EffectiveVersion: catalog.CatalogVersion, ApplyStatus: "applied"}
}
