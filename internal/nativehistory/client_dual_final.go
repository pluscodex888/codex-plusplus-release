package nativehistory

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/sjson"
)

// ClientDualFinalMetadata proves preparation, not dispatch, acceptance or payment.
// No credential, account name, body or encrypted checkpoint is exposed here.
type ClientDualFinalMetadata struct {
	RequestID, IngressDeliverySHA256, PhysicalDeliverySHA256            string
	Domain, Model, EndpointFamily, Selected                             string
	SelectedCandidateID, SelectedSourceInputSHA256, PhysicalInputSHA256 string
}

type ClientDualFinal struct {
	offerSHA         string
	meta             ClientDualFinalMetadata
	claudeCompaction bool
}

func (f *ClientDualFinal) Metadata() ClientDualFinalMetadata {
	if f == nil {
		return ClientDualFinalMetadata{}
	}
	return f.meta
}

// ApplyClientDualFinal runs at the physical executor after all URL, authentication
// and JSON transforms. directOfficial is a host routing decision, not a header.
// Gateways and server-assistant hops must pass the offer to their actual executor
// and cannot substitute their service token for the end account's credentials.
//
// Each retry starts from its immutable common request. The common input must still
// match the authenticated offer exactly; an unbound translation is a safe miss.
// A miss preserves the body. No model request or compatibility error is generated.
// A non-nil result requires the host to disable automatic redirects/body replay,
// and to bind any eventual attestation to the separately settled pool receipt.
func ApplyClientDualFinal(v *VerifiedClientDual, req *http.Request, requestID string, directOfficial bool) (*ClientDualFinal, bool) {
	if v == nil || !directOfficial || req == nil || req.Body == nil || req.Method != http.MethodPost || requestID != v.claims.RequestID || req.Context().Err() != nil || !validClientDualClaims(v.claims, time.Now()) {
		return nil, false
	}
	identity, ok := clientDualEndpoint(req)
	if !ok {
		return nil, false
	}
	rawType, uniqueType := clientDualHeader(req.Header, "Content-Type")
	encoding, uniqueEncoding := clientDualHeader(req.Header, "Content-Encoding")
	contentType, _, parseErr := mime.ParseMediaType(rawType)
	if !uniqueType || !uniqueEncoding || parseErr != nil || contentType != "application/json" || encoding != "" || len(req.TransferEncoding) != 0 {
		return nil, false
	}
	identity, ok = clientDualHeaders(req.Header, identity)
	if !ok {
		return nil, false
	}
	original := req.Body
	wire, readErr := io.ReadAll(io.LimitReader(original, MaxBodyBytes+1))
	var replay io.Reader = io.MultiReader(bytes.NewReader(wire), original)
	if readErr != nil {
		replay = io.MultiReader(bytes.NewReader(wire), &clientDualReadError{err: readErr}, original)
	}
	req.Body = &clientDualBody{Reader: replay, original: original}
	if readErr != nil || len(wire) == 0 || len(wire) > MaxBodyBytes || req.ContentLength > 0 && req.ContentLength != int64(len(wire)) {
		return nil, false
	}
	// Inspection must not add replay authority on a miss. Keep the original
	// GetBody (including nil); only the consumed Body needs reconstruction.
	req.Body = &clientDualBody{Reader: bytes.NewReader(wire), original: original}
	fields, model, ok := clientDualResponseJSON(wire)
	commonSHA, nativeInput := v.claims.CommonInputSHA256, v.nativeInput
	if v.deliveryCommonSHA != "" {
		commonSHA, nativeInput = v.deliveryCommonSHA, v.deliveryNative
	}
	if !ok || Digest(fields["input"]) != commonSHA || !clientDualReadable(fields["input"]) {
		return nil, false
	}
	scope := v.claims.Scope
	identity = append(identity, scope.OwnerID, scope.SessionSHA256, scope.Branch, strconv.FormatInt(scope.Epoch, 10), model)
	encoded, err := json.Marshal(identity)
	if err != nil {
		return nil, false
	}
	mac := hmac.New(sha256.New, v.key)
	_, _ = mac.Write(encoded)
	domain := hex.EncodeToString(mac.Sum(nil))
	// A paid rebind is a mandatory account constraint, not an optional cache
	// lookup. The executor must reject this miss before calling its HTTP client.
	if v.claims.RequireDomain != "" && !hmac.Equal([]byte(v.claims.RequireDomain), []byte(domain)) {
		return nil, false
	}
	selected := "common"
	selectedID, selectedSource := "", v.claims.CommonInputSHA256
	if v.claimsV2 != nil {
		nativeInput = nil
		candidates := v.candidates
		if v.deliveryCommonSHA != "" {
			candidates = v.deliveryCandidates
		}
		for i, candidate := range v.claimsV2.NativeCandidates {
			if candidate.Domain == domain && i < len(candidates) && candidates[i].ID == candidate.ID {
				nativeInput = candidates[i].Input
				selectedID, selectedSource = candidate.ID, candidate.InputSHA256
				break
			}
		}
	}
	if len(nativeInput) > 0 && (v.claimsV2 != nil || hmac.Equal([]byte(v.claims.ExpectedDomain), []byte(domain))) {
		candidate, err := sjson.SetRawBytes(wire, "input", nativeInput)
		after, afterModel, valid := clientDualResponseJSON(candidate)
		if err == nil && len(candidate) <= MaxBodyBytes && valid && afterModel == model && clientDualOnlyInputChanged(fields, after) {
			wire = candidate
			selected = "native"
		}
	}
	if selected == "common" {
		selectedID, selectedSource = "", v.claims.CommonInputSHA256
	}
	physicalInputSHA := Digest(fields["input"])
	if selected == "native" {
		physicalInputSHA = Digest(nativeInput)
	}
	if req.Context().Err() != nil {
		return nil, false
	}
	req.Body = &clientDualBody{Reader: bytes.NewReader(wire), original: original}
	req.ContentLength = int64(len(wire))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(wire)), nil }
	if req.Header.Get("Content-Length") != "" {
		req.Header.Set("Content-Length", strconv.Itoa(len(wire)))
	}
	return &ClientDualFinal{offerSHA: v.offerSHA, meta: ClientDualFinalMetadata{RequestID: requestID, IngressDeliverySHA256: v.ingressSHA, PhysicalDeliverySHA256: Digest(wire), Domain: domain, Model: model, EndpointFamily: identity[2], Selected: selected, SelectedCandidateID: selectedID, SelectedSourceInputSHA256: selectedSource, PhysicalInputSHA256: physicalInputSHA}}, selected == "native"
}

type clientDualBody struct {
	io.Reader
	original io.ReadCloser
}

func (b *clientDualBody) Close() error { return b.original.Close() }

type clientDualReadError struct{ err error }

func (r *clientDualReadError) Read([]byte) (int, error) {
	if r.err == nil {
		return 0, io.EOF
	}
	err := r.err
	r.err = nil
	return 0, err
}

func clientDualEndpoint(req *http.Request) ([]string, bool) {
	u := req.URL
	if u == nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.RawPath != "" || u.ForceQuery || u.Port() != "" && u.Port() != "443" || req.Host != "" && !strings.EqualFold(req.Host, u.Host) {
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
	case clientDualAzureHost(host, ".openai.azure.com") && path == "/openai/v1/responses":
		family = "azure-responses-v1"
	case clientDualAzureHost(host, ".cognitiveservices.azure.com") && path == "/openai/responses":
		family = "azure-responses"
	default:
		return nil, false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) > 1 || len(query) == 1 && (len(query["api-version"]) != 1 || !clientDualText(query.Get("api-version"), 128)) {
		return nil, false
	}
	if !strings.HasPrefix(family, "azure-") && len(query) != 0 {
		return nil, false
	}
	return []string{"client-native-pool-credential-domain-v1", "https://" + host, family, query.Get("api-version")}, true
}
func clientDualAzureHost(host, suffix string) bool {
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
func clientDualHeader(headers http.Header, name string) (string, bool) {
	var values []string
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
func clientDualHeaders(headers http.Header, identity []string) ([]string, bool) {
	for name := range headers {
		lower := strings.ToLower(name)
		if lower == "cookie" || lower == "proxy-authorization" || lower == "x-api-key" || strings.HasPrefix(lower, "x-aiopentool-pool-") {
			return nil, false
		}
	}
	names := []string{"Authorization", "api-key", "chatgpt-account-id", "OpenAI-Organization", "OpenAI-Project", "api-version", "OpenAI-Beta"}
	values := make([]string, len(names))
	for i, name := range names {
		value, ok := clientDualHeader(headers, name)
		if !ok {
			return nil, false
		}
		values[i] = value
	}
	auth, apiKey, account := values[0], values[1], values[2]
	validBearer := strings.HasPrefix(auth, "Bearer ") && clientDualText(strings.TrimPrefix(auth, "Bearer "), 32761) && !strings.Contains(auth, ",")
	if strings.HasPrefix(identity[2], "azure-") {
		if (apiKey == "") == (auth == "") || apiKey != "" && !clientDualText(apiKey, 32768) || auth != "" && !validBearer || account != "" {
			return nil, false
		}
	} else if !validBearer || apiKey != "" || identity[2] == "codex-responses" && !clientDualText(account, 256) {
		return nil, false
	}
	if values[5] != "" && !clientDualText(values[5], 128) || identity[3] != "" && values[5] != "" && identity[3] != values[5] {
		return nil, false
	}
	return append(identity, values...), true
}

func clientDualResponseJSON(raw []byte) (map[string]json.RawMessage, string, bool) {
	var fields map[string]json.RawMessage
	if decodeGapJSON(raw, &fields) != nil || fields == nil {
		return nil, "", false
	}
	for name := range fields {
		switch name {
		case "model", "input", "include", "instructions", "max_output_tokens", "top_logprobs", "metadata", "parallel_tool_calls", "reasoning", "service_tier", "store", "prompt_cache_key", "prompt_cache_retention", "safety_identifier", "stream", "stream_options", "temperature", "text", "tool_choice", "tools", "top_p", "truncation", "user", "max_tool_calls", "context_management", "client_metadata", "background", "compaction":
		default:
			return nil, "", false
		}
	}
	if raw, exists := fields["compaction"]; exists && !clientDualClaudeConfig(raw) {
		return nil, "", false
	}
	var model string
	if json.Unmarshal(fields["model"], &model) != nil || !clientDualText(model, 256) || !clientDualInput(fields["input"]) {
		return nil, "", false
	}
	return fields, model, true
}
func clientDualOnlyInputChanged(before, after map[string]json.RawMessage) bool {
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
