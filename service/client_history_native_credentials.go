package service

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const clientHistoryNativeCredentialsKey = "client_history_native_final_credentials"

var ErrClientHistoryNativeCredentials = errors.New("client_history_native_credentials_invalid")

// Only the authenticated host installs this request-local state. Key and all
// effective credentials stay in memory; the returned domain is a scoped HMAC,
// not an account identifier or a caller-provided compatibility permission.
type ClientHistoryNativeCredentialSpec struct {
	RequestID, SessionSHA256, Branch string
	OwnerID                          int
	Epoch                            int64
	Key                              []byte
	MaxBytes                         int64
	Project                          func(domain string, finalJSON []byte) []byte
	// Observe receives only the final validated body, after Project. It grants
	// no dispatch, accepted-response or settlement proof.
	Observe func(ClientHistoryNativeEvidence, []byte)
}

// This proves the prepared final body and credential domain, not dispatch,
// acceptance, usage or billing. Those still require the actual attempt receipt.
type ClientHistoryNativeEvidence struct {
	RequestID   string
	DeliverySHA string
	Domain      string
}

type clientHistoryNativeCredentials struct {
	mu       sync.Mutex
	owner    *gin.Context
	spec     ClientHistoryNativeCredentialSpec
	evidence ClientHistoryNativeEvidence
}

func InstallClientHistoryNativeCredentials(c *gin.Context, spec ClientHistoryNativeCredentialSpec) error {
	if c == nil || c.Request == nil || spec.OwnerID <= 0 || spec.Epoch <= 0 ||
		!nativeCredentialText(spec.RequestID, 128) || !nativeCredentialText(spec.Branch, 128) ||
		!nativeCredentialDigest(spec.SessionSHA256) || len(spec.Key) != 32 || spec.MaxBytes <= 0 || spec.MaxBytes > 64<<20 ||
		common.GetContextKeyString(c, common.RequestIdKey) != spec.RequestID {
		return ErrClientHistoryNativeCredentials
	}
	if _, exists := c.Get(clientHistoryNativeCredentialsKey); exists {
		return ErrClientHistoryNativeCredentials
	}
	spec.Key = append([]byte(nil), spec.Key...)
	c.Set(clientHistoryNativeCredentialsKey, &clientHistoryNativeCredentials{owner: c, spec: spec})
	return nil
}

func ClearClientHistoryNativeCredentials(c *gin.Context) {
	if c != nil {
		delete(c.Keys, clientHistoryNativeCredentialsKey)
	}
}

func ClientHistoryNativeCredentialEvidence(c *gin.Context, requestID string) (ClientHistoryNativeEvidence, bool) {
	state := clientNativeCredentialState(c)
	if state == nil {
		return ClientHistoryNativeEvidence{}, false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	e := state.evidence
	if c.Request == nil || requestID != state.spec.RequestID || common.GetContextKeyString(c, common.RequestIdKey) != requestID ||
		e.RequestID != requestID || !nativeCredentialDigest(e.DeliverySHA) || !nativeCredentialDigest(e.Domain) {
		return ClientHistoryNativeEvidence{}, false
	}
	return e, true
}

func HasClientHistoryNativeEvidence(c *gin.Context, requestID string) bool {
	_, ok := ClientHistoryNativeCredentialEvidence(c, requestID)
	return ok
}

func clientNativeCredentialState(c *gin.Context) *clientHistoryNativeCredentials {
	if c == nil {
		return nil
	}
	value, _ := c.Get(clientHistoryNativeCredentialsKey)
	state, _ := value.(*clientHistoryNativeCredentials)
	// Gin.Copy shares pointers: a child cannot inherit its parent's authority,
	// even if the host accidentally omitted the normal explicit clear call.
	if state == nil || state.owner != c {
		return nil
	}
	return state
}

// Apply runs after every URL/header/body transform and before creating the HTTP
// client or sending. directRoute must come from server routing, never headers.
// Pool/gateway routes need a future signed end-credential proof and simply miss.
// A miss preserves the original request; no compatibility error or model call
// is created. The caller disables redirects/replay whenever evidence exists.
func ApplyClientHistoryNativeCredentials(c *gin.Context, req *http.Request, actualRequestID string, directRoute bool) bool {
	state := clientNativeCredentialState(c)
	if state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	state.evidence = ClientHistoryNativeEvidence{}
	spec := state.spec
	if !directRoute || c.Request == nil || req == nil || req.Body == nil || req.Method != http.MethodPost ||
		actualRequestID != spec.RequestID || common.GetContextKeyString(c, common.RequestIdKey) != actualRequestID ||
		c.Request.Context().Err() != nil || req.Context().Err() != nil {
		return false
	}
	identity, ok := nativeCredentialEndpoint(req)
	if !ok {
		return false
	}
	rawType, uniqueType := nativeCredentialHeader(req.Header, "Content-Type")
	encoding, uniqueEncoding := nativeCredentialHeader(req.Header, "Content-Encoding")
	contentType, _, parseErr := mime.ParseMediaType(rawType)
	if !uniqueType || !uniqueEncoding || parseErr != nil || contentType != "application/json" || encoding != "" || len(req.TransferEncoding) > 0 {
		return false
	}
	identity, ok = nativeCredentialHeaders(req.Header, identity)
	if !ok {
		return false
	}
	original := req.Body
	wire, readErr := io.ReadAll(io.LimitReader(original, spec.MaxBytes+1))
	// Restore every consumed byte before checking size, parsing or callback.
	// A bounded miss must retain the unread tail, including non-JSON bodies.
	var replay io.Reader = io.MultiReader(bytes.NewReader(wire), original)
	if readErr != nil {
		replay = io.MultiReader(bytes.NewReader(wire), &nativeCredentialReadError{err: readErr}, original)
	}
	req.Body = &nativeCredentialBody{Reader: replay, original: original}
	if readErr != nil || len(wire) == 0 || int64(len(wire)) > spec.MaxBytes || req.ContentLength > 0 && req.ContentLength != int64(len(wire)) {
		return false
	}
	// Restore the consumed body, but preserve its original replay policy on
	// every miss. Optional inspection cannot turn GetBody=nil into resend
	// permission for an otherwise non-replayable request.
	req.Body = &nativeCredentialBody{Reader: bytes.NewReader(wire), original: original}
	fields, model, ok := nativeCredentialResponseJSON(wire)
	if !ok {
		return false
	}
	identity = append(identity, strconv.Itoa(spec.OwnerID), spec.SessionSHA256, spec.Branch, strconv.FormatInt(spec.Epoch, 10), model)
	encoded, err := common.Marshal(identity)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, spec.Key)
	_, _ = mac.Write(encoded)
	domain := hex.EncodeToString(mac.Sum(nil))
	replaced := false
	if spec.Project != nil {
		candidate := spec.Project(domain, append([]byte(nil), wire...))
		if len(candidate) > 0 && int64(len(candidate)) <= spec.MaxBytes && !bytes.Equal(candidate, wire) {
			after, afterModel, valid := nativeCredentialResponseJSON(candidate)
			if valid && afterModel == model && nativeCredentialOnlyInputChanged(fields, after) {
				wire = append([]byte(nil), candidate...)
				replaced = true
			}
		}
	}
	if c.Request.Context().Err() != nil || req.Context().Err() != nil {
		return false
	}
	// GetBody must reproduce the final bytes, not the pre-projection input.
	// The host still disables automatic resend after a domain has been bound.
	req.Body = &nativeCredentialBody{Reader: bytes.NewReader(wire), original: original}
	req.ContentLength = int64(len(wire))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(wire)), nil }
	if req.Header.Get("Content-Length") != "" {
		req.Header.Set("Content-Length", strconv.Itoa(len(wire)))
	}
	sum := sha256.Sum256(wire)
	state.evidence = ClientHistoryNativeEvidence{RequestID: actualRequestID, DeliverySHA: hex.EncodeToString(sum[:]), Domain: domain}
	if spec.Observe != nil {
		spec.Observe(state.evidence, append([]byte(nil), wire...))
	}
	return replaced
}

type nativeCredentialBody struct {
	io.Reader
	original io.ReadCloser
}

func (b *nativeCredentialBody) Close() error { return b.original.Close() }

type nativeCredentialReadError struct{ err error }

func (r *nativeCredentialReadError) Read([]byte) (int, error) {
	if r.err == nil {
		return 0, io.EOF
	}
	err := r.err
	r.err = nil
	return 0, err
}

func nativeCredentialText(value string, limit int) bool {
	if value == "" || len(value) > limit || strings.TrimSpace(value) != value {
		return false
	}
	for _, c := range value {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

func nativeCredentialDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && value == strings.ToLower(value)
}

// Only canonical official HTTPS origins and Responses endpoints qualify. Azure
// resource labels are single DNS labels under the two supported official zones.
// Exact origin is included in the HMAC; different resources never share a domain.
func nativeCredentialEndpoint(req *http.Request) ([]string, bool) {
	u := req.URL
	if u == nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.RawPath != "" ||
		u.ForceQuery || u.Port() != "" && u.Port() != "443" || req.Host != "" && !strings.EqualFold(req.Host, u.Host) {
		return nil, false
	}
	host := strings.ToLower(u.Hostname())
	if !strings.EqualFold(u.Host, host) && !strings.EqualFold(u.Host, host+":443") {
		return nil, false
	}
	path := strings.TrimSuffix(u.Path, "/compact")
	family := ""
	switch {
	case host == "api.openai.com" && path == "/v1/responses":
		family = "openai-responses-v1"
	case host == "chatgpt.com" && path == "/backend-api/codex/responses":
		family = "codex-responses"
	case nativeAzureHost(host, ".openai.azure.com") && path == "/openai/v1/responses":
		family = "azure-responses-v1"
	case nativeAzureHost(host, ".cognitiveservices.azure.com") && path == "/openai/responses":
		family = "azure-responses"
	default:
		return nil, false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) > 1 || len(query) == 1 && (len(query["api-version"]) != 1 || !nativeCredentialText(query.Get("api-version"), 128)) {
		return nil, false
	}
	if !strings.HasPrefix(family, "azure-") && len(query) != 0 {
		return nil, false
	}
	return []string{"client-native-credential-domain-v1", "https://" + host, family, query.Get("api-version")}, true
}

func nativeAzureHost(host, suffix string) bool {
	if !strings.HasSuffix(host, suffix) {
		return false
	}
	resource := strings.TrimSuffix(host, suffix)
	if len(resource) == 0 || len(resource) > 63 || resource[0] == '-' || resource[len(resource)-1] == '-' {
		return false
	}
	for _, c := range resource {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func nativeCredentialHeader(headers http.Header, name string) (string, bool) {
	values := []string{}
	for key, items := range headers {
		if strings.EqualFold(key, name) {
			values = append(values, items...)
		}
	}
	if len(values) == 0 {
		return "", true
	}
	if len(values) != 1 || len(values[0]) > 32768 || strings.ContainsAny(values[0], "\r\n\x00") || strings.TrimSpace(values[0]) != values[0] {
		return "", false
	}
	return values[0], true
}

func nativeCredentialHeaders(headers http.Header, identity []string) ([]string, bool) {
	for name := range headers {
		lower := strings.ToLower(name)
		if lower == "cookie" || lower == "proxy-authorization" || lower == "x-api-key" || strings.HasPrefix(lower, "x-aiopentool-pool-") {
			return nil, false
		}
	}
	names := []string{"Authorization", "api-key", "chatgpt-account-id", "OpenAI-Organization", "OpenAI-Project", "api-version", "OpenAI-Beta"}
	values := make([]string, len(names))
	for i, name := range names {
		value, ok := nativeCredentialHeader(headers, name)
		if !ok {
			return nil, false
		}
		values[i] = value
	}
	auth, apiKey, account := values[0], values[1], values[2]
	validBearer := strings.HasPrefix(auth, "Bearer ") && nativeCredentialText(strings.TrimPrefix(auth, "Bearer "), 32761) && !strings.Contains(auth, ",")
	azure := strings.HasPrefix(identity[2], "azure-")
	if azure {
		if (apiKey == "") == (auth == "") || apiKey != "" && !nativeCredentialText(apiKey, 32768) || auth != "" && !validBearer || account != "" {
			return nil, false
		}
	} else if !validBearer || apiKey != "" || identity[2] == "codex-responses" && !nativeCredentialText(account, 256) {
		return nil, false
	}
	if values[5] != "" && !nativeCredentialText(values[5], 128) || identity[3] != "" && values[5] != "" && identity[3] != values[5] {
		return nil, false
	}
	return append(identity, values...), true
}

func nativeCredentialResponseJSON(raw []byte) (map[string]json.RawMessage, string, bool) {
	var fields map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &fields) != nil || fields == nil {
		return nil, "", false
	}
	for name := range fields {
		switch name {
		case "model", "input", "include", "instructions", "max_output_tokens", "top_logprobs", "metadata", "parallel_tool_calls", "reasoning", "service_tier", "store", "prompt_cache_key", "prompt_cache_retention", "safety_identifier", "stream", "stream_options", "temperature", "text", "tool_choice", "tools", "top_p", "truncation", "user", "max_tool_calls", "context_management", "client_metadata", "background":
		default:
			return nil, "", false
		}
	}
	var model string
	var input []map[string]json.RawMessage
	if common.Unmarshal(fields["model"], &model) != nil || !nativeCredentialText(model, 256) ||
		common.Unmarshal(fields["input"], &input) != nil || len(input) == 0 || len(input) > 32768 {
		return nil, "", false
	}
	for _, item := range input {
		if len(item) == 0 {
			return nil, "", false
		}
	}
	return fields, model, true
}

func nativeCredentialOnlyInputChanged(before, after map[string]json.RawMessage) bool {
	if len(before) != len(after) {
		return false
	}
	for name, value := range before {
		other, exists := after[name]
		if !exists || name != "input" && !bytes.Equal(bytes.TrimSpace(value), bytes.TrimSpace(other)) {
			return false
		}
	}
	return true
}
