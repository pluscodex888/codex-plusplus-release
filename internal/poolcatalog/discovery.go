package poolcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	discoveryTimeout   = 30 * time.Second
	discoveryLifetime  = 10 * time.Minute
	discoveryPageSize  = 2 << 20
	discoveryMaxPages  = 50
	discoveryMaxModels = 5000
)

// DiscoveryTarget is built from trusted channel configuration. Endpoint is the
// complete models-list URL, not an arbitrary URL supplied by a management user.
type DiscoveryTarget struct {
	ProviderID, Fingerprint, WireProtocol, Endpoint string
	CredentialID                                    string
	Headers                                         http.Header
	Client                                          *http.Client
}

type DiscoveredModel struct {
	ID                         string   `json:"id"`
	DisplayName                string   `json:"display_name,omitempty"`
	OwnedBy                    string   `json:"owned_by,omitempty"`
	Version                    string   `json:"version,omitempty"`
	Capabilities               []string `json:"capabilities,omitempty"`
	InputModalities            []string `json:"input_modalities,omitempty"`
	OutputModalities           []string `json:"output_modalities,omitempty"`
	SupportedGenerationMethods []string `json:"supported_generation_methods,omitempty"`
}

type DiscoveryResult struct {
	ProviderID, Fingerprint, WireProtocol string
	ObservedAt, ExpiresAt                 time.Time
	Models                                []DiscoveredModel
	Complete                              bool
	Pages                                 int
}

// DiscoveryError intentionally carries no response body, URL, header, transport
// error text, or model name. StatusCode is the actual HTTP status when available.
type DiscoveryError struct {
	Code       string `json:"code"`
	StatusCode int    `json:"status_code"`
}

func (e *DiscoveryError) Error() string { return e.Code }

// Discover performs bounded, read-only management discovery. Partial results
// always have Complete=false and must never replace a complete catalog snapshot.
func Discover(ctx context.Context, target DiscoveryTarget) (DiscoveryResult, error) {
	result := DiscoveryResult{ProviderID: target.ProviderID, Fingerprint: target.Fingerprint, WireProtocol: target.WireProtocol, Models: []DiscoveredModel{}}
	fail := func(code string, status int) (DiscoveryResult, error) {
		return result, &DiscoveryError{Code: code, StatusCode: status}
	}
	switch target.WireProtocol {
	case "openai-chat", "openai-responses", "anthropic", "gemini":
	default:
		return fail("discovery_protocol_unsupported", 0)
	}
	endpoint, err := url.Parse(target.Endpoint)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.User != nil || endpoint.Fragment != "" || target.ProviderID == "" || target.Fingerprint == "" {
		return fail("discovery_target_invalid", 0)
	}
	if ctx == nil {
		return fail("discovery_target_invalid", 0)
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	client := *http.DefaultClient
	if target.Client != nil {
		client = *target.Client
	}
	// Do not mutate a shared client or follow even same-origin redirects. A
	// redirected endpoint must be reviewed as a channel configuration change.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Jar = nil
	seenPages := map[string]bool{}
	seenModels := map[string]DiscoveredModel{}
	modelCount := 0
	for page := 0; page < discoveryMaxPages; page++ {
		if seenPages[endpoint.RawQuery] {
			return fail("discovery_pagination_cycle", 0)
		}
		seenPages[endpoint.RawQuery] = true
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return fail("discovery_target_invalid", 0)
		}
		request.Header = target.Headers.Clone()
		if request.Header == nil {
			request.Header = http.Header{}
		}
		request.Header.Set("Accept", "application/json")
		response, err := client.Do(request)
		if err != nil {
			if response != nil && response.Body != nil {
				_ = response.Body.Close()
			}
			return fail(discoveryIOCode(ctx, err), 0)
		}
		result.Pages++
		status := response.StatusCode
		if status < 200 || status >= 300 {
			_ = response.Body.Close()
			if status >= 300 && status < 400 {
				return fail("discovery_redirect_blocked", status)
			}
			return fail("discovery_upstream_http_error", status)
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, discoveryPageSize+1))
		_ = response.Body.Close()
		if readErr != nil {
			return fail(discoveryIOCode(ctx, readErr), status)
		}
		if len(body) > discoveryPageSize {
			return fail("discovery_response_too_large", status)
		}
		models, cursor, cursorKey, code := parseDiscoveryPage(body, target.WireProtocol)
		if code != "" {
			return fail(code, status)
		}
		modelCount += len(models)
		if modelCount > discoveryMaxModels {
			return fail("discovery_catalog_incomplete", status)
		}
		for _, model := range models {
			if old, exists := seenModels[model.ID]; exists {
				if !reflect.DeepEqual(old, model) {
					return fail("discovery_model_conflict", status)
				}
				continue
			}
			seenModels[model.ID] = model
			result.Models = append(result.Models, model)
		}
		if cursor == "" {
			result.ObservedAt = time.Now().UTC()
			result.ExpiresAt = result.ObservedAt.Add(discoveryLifetime)
			result.Complete = true
			return result, nil
		}
		if page+1 == discoveryMaxPages || modelCount == discoveryMaxModels {
			return fail("discovery_catalog_incomplete", status)
		}
		query := endpoint.Query()
		query.Set(cursorKey, cursor)
		endpoint.RawQuery = query.Encode()
	}
	return fail("discovery_catalog_incomplete", 0)
}

func discoveryIOCode(ctx context.Context, err error) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return "discovery_timeout"
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return "discovery_canceled"
	}
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return "discovery_timeout"
	}
	return "discovery_transport_error"
}

func parseDiscoveryPage(body []byte, protocol string) ([]DiscoveredModel, string, string, string) {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil || envelope == nil {
		return nil, "", "", "discovery_response_malformed"
	}
	if value := envelope["error"]; len(value) != 0 && string(value) != "null" {
		return nil, "", "", "discovery_upstream_response_error"
	}
	collection := "data"
	if protocol == "gemini" {
		collection = "models"
	}
	value, exists := envelope[collection]
	var entries []map[string]json.RawMessage
	if !exists || json.Unmarshal(value, &entries) != nil || entries == nil {
		return nil, "", "", "discovery_response_malformed"
	}
	models := make([]DiscoveredModel, 0, len(entries))
	for _, entry := range entries {
		model, ok := parseDiscoveredModel(entry, protocol)
		if !ok {
			return nil, "", "", "discovery_response_malformed"
		}
		models = append(models, model)
	}
	cursor, key, code := discoveryCursor(envelope, protocol)
	return models, cursor, key, code
}

func discoveryCursor(envelope map[string]json.RawMessage, protocol string) (string, string, string) {
	// Only documented cursor fields are interpreted. Arbitrary next URLs are
	// not followed, including same-origin URLs and protocol-relative addresses.
	for _, key := range []string{"next", "next_url", "nextPage", "next_page", "next_page_url", "nextPageUrl", "next_cursor", "next_page_token", "links", "pagination"} {
		if value := envelope[key]; discoveryHasValue(value) {
			return "", "", "discovery_pagination_unsupported"
		}
	}
	if protocol == "gemini" {
		if discoveryHasValue(envelope["has_more"]) {
			return "", "", "discovery_pagination_unsupported"
		}
		var cursor string
		if value, exists := envelope["nextPageToken"]; exists && json.Unmarshal(value, &cursor) != nil {
			return "", "", "discovery_response_malformed"
		}
		if !validDiscoveryCursor(cursor) {
			return "", "", "discovery_pagination_unsupported"
		}
		return cursor, "pageToken", ""
	}
	if discoveryHasValue(envelope["nextPageToken"]) {
		return "", "", "discovery_pagination_unsupported"
	}
	var hasMore bool
	if value, exists := envelope["has_more"]; exists {
		if string(value) == "null" || json.Unmarshal(value, &hasMore) != nil {
			return "", "", "discovery_response_malformed"
		}
	} else if protocol == "anthropic" {
		return "", "", "discovery_response_malformed"
	}
	if !hasMore {
		return "", "", ""
	}
	var cursor string
	if json.Unmarshal(envelope["last_id"], &cursor) != nil || cursor == "" || !validDiscoveryCursor(cursor) {
		return "", "", "discovery_catalog_incomplete"
	}
	key := "after"
	if protocol == "anthropic" {
		key = "after_id"
	}
	return cursor, key, ""
}

func discoveryHasValue(value json.RawMessage) bool {
	return len(value) != 0 && string(value) != "null" && string(value) != "false" && string(value) != `""`
}

func validDiscoveryCursor(cursor string) bool {
	if len(cursor) > 4096 || strings.TrimSpace(cursor) != cursor || strings.Contains(cursor, "://") || strings.HasPrefix(cursor, "//") {
		return false
	}
	for _, r := range cursor {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func parseDiscoveredModel(entry map[string]json.RawMessage, protocol string) (DiscoveredModel, bool) {
	m := DiscoveredModel{}
	idField := "id"
	if protocol == "gemini" {
		idField = "name"
	}
	if json.Unmarshal(entry[idField], &m.ID) != nil || strings.TrimSpace(m.ID) != m.ID || m.ID == "" || len(m.ID) > 512 {
		return m, false
	}
	for _, r := range m.ID {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return m, false
		}
	}
	if protocol == "gemini" {
		if !strings.HasPrefix(m.ID, "models/") || len(m.ID) == len("models/") {
			return m, false
		}
		m.ID = strings.TrimPrefix(m.ID, "models/")
	}
	for key, dst := range map[string]*string{"display_name": &m.DisplayName, "displayName": &m.DisplayName, "owned_by": &m.OwnedBy, "version": &m.Version} {
		if value, exists := entry[key]; exists && json.Unmarshal(value, dst) != nil {
			return m, false
		}
	}
	for key, dst := range map[string]*[]string{"capabilities": &m.Capabilities, "input_modalities": &m.InputModalities, "output_modalities": &m.OutputModalities, "supportedGenerationMethods": &m.SupportedGenerationMethods} {
		if value, exists := entry[key]; exists {
			if json.Unmarshal(value, dst) != nil {
				// Some compatible catalogs explicitly report capability flags.
				if key != "capabilities" {
					return m, false
				}
				var flags map[string]bool
				if json.Unmarshal(value, &flags) != nil || flags == nil {
					return m, false
				}
				for name, enabled := range flags {
					if enabled {
						*dst = append(*dst, name)
					}
				}
			}
			values := make([]string, 0, len(*dst))
			seen := map[string]bool{}
			for _, item := range *dst {
				item = strings.TrimSpace(item)
				if item == "" {
					return m, false
				}
				if !seen[item] {
					seen[item] = true
					values = append(values, item)
				}
			}
			sort.Strings(values)
			*dst = values
		}
	}
	return m, true
}
