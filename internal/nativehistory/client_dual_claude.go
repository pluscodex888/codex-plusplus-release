package nativehistory

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/claudeprotocol"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const ClientDualClaudeFamily = "claude-messages-v1"

// These bytes belong only to one authenticated physical attempt. The signed
// offer remains in Responses format; only the derived delivery uses messages.
type clientDualClaudeInput struct {
	commonSHA  string
	native     []byte
	candidates []ClientDualCandidateInput
}

func clientDualClaudeConfig(raw []byte) bool {
	var fields map[string]json.RawMessage
	if decodeGapJSON(raw, &fields) != nil || len(fields) < 1 || len(fields) > 2 || string(fields["type"]) != `"summarize"` {
		return false
	}
	for name, value := range fields {
		if name == "type" {
			continue
		}
		var instructions string
		if name != "instructions" || json.Unmarshal(value, &instructions) != nil || len(instructions) > 16384 {
			return false
		}
	}
	return true
}

func clientDualFamily(value string) bool {
	return value == "openai-responses-v1" || value == "codex-responses" || value == "azure-responses-v1" || value == "azure-responses" || value == ClientDualClaudeFamily
}

func clientDualClaudeJSON(raw []byte) (map[string]json.RawMessage, string, bool) {
	var fields map[string]json.RawMessage
	var model string
	if decodeGapJSON(raw, &fields) != nil || json.Unmarshal(fields["model"], &model) != nil ||
		!clientDualText(model, 256) || !clientDualInput(fields["messages"]) {
		return nil, "", false
	}
	return fields, model, true
}

func clientDualOnlyMessagesChanged(a, b map[string]json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		other, ok := b[key]
		if !ok || key != "messages" && !bytes.Equal(bytes.TrimSpace(value), bytes.TrimSpace(other)) {
			return false
		}
	}
	return true
}

// Both alternatives use the same complete executor transformations. An admin
// mutation or unsupported translation safely retains the existing common body.
func DeriveClientDualClaudeInput(ctx context.Context, commonBody, physicalCommon []byte, translate func([]byte) []byte) bool {
	if ctx == nil || translate == nil {
		return false
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	if a == nil || a.assistantOnly {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.claude, a.final = nil, nil
	v := a.verified
	before, _, valid := clientDualResponseJSON(commonBody)
	common, _, ok := clientDualClaudeJSON(physicalCommon)
	if v == nil || !valid || !ok || Digest(before["input"]) != v.claims.CommonInputSHA256 ||
		!clientDualReadable(before["input"]) || !clientDualReadable(common["messages"]) {
		return false
	}
	out := &clientDualClaudeInput{commonSHA: Digest(common["messages"])}
	total := len(physicalCommon) + v.candidateOverhead
	derive := func(input []byte) ([]byte, bool) {
		candidate, err := sjson.SetRawBytes(commonBody, "input", input)
		if err != nil || claudeprotocol.ValidateCompactionInput(candidate) != nil {
			return nil, false
		}
		physical := translate(candidate)
		fields, _, valid := clientDualClaudeJSON(physical)
		if !valid || !clientDualOnlyMessagesChanged(common, fields) || len(fields["messages"]) > MaxBodyBytes-total {
			return nil, false
		}
		for _, item := range gjson.ParseBytes(input).Array() {
			if !claudeprotocol.IsCompactionBlock(item) {
				continue
			}
			matches := 0
			for _, message := range gjson.GetBytes(physical, "messages").Array() {
				for _, block := range message.Get("content").Array() {
					if claudeprotocol.IsCompactionBlock(block) && block.Get("content").String() == item.Get("content").String() && block.Get("signature").String() == item.Get("signature").String() {
						matches++
					}
				}
			}
			if matches != 1 {
				return nil, false
			}
		}
		total += len(fields["messages"])
		return bytes.Clone(fields["messages"]), true
	}
	if total > MaxBodyBytes {
		return false
	}
	if len(v.nativeInput) != 0 {
		var valid bool
		out.native, valid = derive(v.nativeInput)
		if !valid {
			return false
		}
	}
	for _, candidate := range v.candidates {
		messages, valid := derive(candidate.Input)
		if !valid {
			return false
		}
		out.candidates = append(out.candidates, ClientDualCandidateInput{ID: candidate.ID, Input: messages})
	}
	a.claude = out
	return true
}

// This proves the configured CPA outbound producer boundary, including a
// compatible gateway. It does not assert the identity of an account behind it.
func clientDualClaudeIdentity(req *http.Request, provider, authID string) ([]string, bool) {
	if !clientDualText(provider, 256) || !clientDualText(authID, 256) || req == nil || req.URL == nil {
		return nil, false
	}
	u := req.URL
	if u.Scheme != "https" || u.Host == "" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.RawPath != "" || u.ForceQuery ||
		path.Clean(u.Path) != u.Path || !strings.HasSuffix(u.Path, "/v1/messages") || req.Host != "" && !strings.EqualFold(req.Host, u.Host) {
		return nil, false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) > 1 || len(query) == 1 && (len(query["beta"]) != 1 || query.Get("beta") != "true") {
		return nil, false
	}
	for name := range req.Header {
		lower := strings.ToLower(name)
		if lower == "cookie" || lower == "proxy-authorization" || strings.HasPrefix(lower, "x-aiopentool-pool-") {
			return nil, false
		}
	}
	auth, uniqueAuth := clientDualHeader(req.Header, "Authorization")
	key, uniqueKey := clientDualHeader(req.Header, "X-Api-Key")
	version, uniqueVersion := clientDualHeader(req.Header, "Anthropic-Version")
	if !uniqueAuth || !uniqueKey || !uniqueVersion || !clientDualText(version, 128) || (auth == "") == (key == "") {
		return nil, false
	}
	if key != "" && !clientDualText(key, 32768) || auth != "" && (!strings.HasPrefix(auth, "Bearer ") || !clientDualText(strings.TrimPrefix(auth, "Bearer "), 32761) || strings.Contains(auth, ",")) {
		return nil, false
	}
	return []string{"client-native-claude-producer-domain-v1", "https://" + strings.ToLower(u.Host), ClientDualClaudeFamily, u.Path, query.Encode(), provider, authID, auth, key, version}, true
}

// Apply is the last physical body selection, after custom headers. It never
// forwards the signed offer or changes anything except the messages array.
func ApplyClientDualClaudeAttempt(ctx context.Context, req *http.Request, provider, authID string, allowNative ...bool) ([]byte, bool) {
	if ctx == nil {
		return nil, false
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	if a == nil || a.assistantOnly {
		return nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.final = nil
	v, derived := a.verified, a.claude
	if v == nil || derived == nil || req == nil || req.Body == nil || req.Method != http.MethodPost || req.Context().Err() != nil || !validClientDualClaims(v.claims, time.Now()) {
		return nil, false
	}
	identity, ok := clientDualClaudeIdentity(req, provider, authID)
	if !ok {
		return nil, false
	}
	rawType, uniqueType := clientDualHeader(req.Header, "Content-Type")
	encoding, uniqueEncoding := clientDualHeader(req.Header, "Content-Encoding")
	contentType, _, parseErr := mime.ParseMediaType(rawType)
	if !uniqueType || !uniqueEncoding || parseErr != nil || contentType != "application/json" || encoding != "" || len(req.TransferEncoding) != 0 {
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
	req.Body = &clientDualBody{Reader: bytes.NewReader(wire), original: original}
	fields, model, ok := clientDualClaudeJSON(wire)
	if !ok || Digest(fields["messages"]) != derived.commonSHA || !clientDualReadable(fields["messages"]) {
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
	if v.claims.RequireDomain != "" && !hmac.Equal([]byte(v.claims.RequireDomain), []byte(domain)) {
		return nil, false
	}
	selected, selectedID, selectedSource := "common", "", v.claims.CommonInputSHA256
	var native []byte
	nativeAllowed := len(allowNative) == 0 || allowNative[0]
	if nativeAllowed && v.claimsV2 != nil {
		for i, candidate := range v.claimsV2.NativeCandidates {
			if hmac.Equal([]byte(candidate.Domain), []byte(domain)) && i < len(derived.candidates) && derived.candidates[i].ID == candidate.ID {
				native, selectedID, selectedSource = derived.candidates[i].Input, candidate.ID, candidate.InputSHA256
				break
			}
		}
	} else if nativeAllowed && hmac.Equal([]byte(v.claims.ExpectedDomain), []byte(domain)) {
		native = derived.native
	}
	physicalInput := fields["messages"]
	if len(native) > 0 {
		candidate, err := sjson.SetRawBytes(wire, "messages", native)
		after, afterModel, valid := clientDualClaudeJSON(candidate)
		if err == nil && len(candidate) <= MaxBodyBytes && valid && afterModel == model && clientDualOnlyMessagesChanged(fields, after) {
			wire, physicalInput, selected = candidate, native, "native"
		}
	}
	if selected == "common" {
		selectedID, selectedSource = "", v.claims.CommonInputSHA256
	}
	if req.Context().Err() != nil {
		return nil, false
	}
	req.Body = &clientDualBody{Reader: bytes.NewReader(wire), original: original}
	req.ContentLength, req.GetBody = int64(len(wire)), nil
	if req.Header.Get("Content-Length") != "" {
		req.Header.Set("Content-Length", strconv.Itoa(len(wire)))
	}
	a.final = &ClientDualFinal{offerSHA: v.offerSHA, claudeCompaction: len(fields["compaction"]) > 0, meta: ClientDualFinalMetadata{
		RequestID: v.claims.RequestID, IngressDeliverySHA256: v.ingressSHA, PhysicalDeliverySHA256: Digest(wire), Domain: domain, Model: model,
		EndpointFamily: ClientDualClaudeFamily, Selected: selected, SelectedCandidateID: selectedID, SelectedSourceInputSHA256: selectedSource, PhysicalInputSHA256: Digest(physicalInput)}}
	return bytes.Clone(wire), true
}

func clientDualClaudeCompleted(raw []byte, requested bool) bool {
	var body map[string]json.RawMessage
	if len(raw) == 0 || len(raw) > MaxBodyBytes || decodeGapJSON(raw, &body) != nil {
		return false
	}
	root := gjson.ParseBytes(raw)
	if root.Get("object").String() != "response" || root.Get("status").String() != "completed" {
		return false
	}
	for _, name := range []string{"error", "incomplete_details"} {
		if value, exists := body[name]; exists && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return false
		}
	}
	items := root.Get("output")
	if !items.IsArray() || len(items.Array()) == 0 || len(items.Array()) > 32768 {
		return false
	}
	reason := root.Get("stop_reason").String()
	if requested || reason == "compaction" {
		return reason == "compaction" && len(items.Array()) == 1 && claudeprotocol.IsCompactionBlock(items.Array()[0])
	}
	if reason != "end_turn" && reason != "tool_use" {
		return false
	}
	for _, item := range items.Array() {
		if !item.IsObject() || item.Get("type").String() == "" || item.Get("type").String() == "compaction" {
			return false
		}
	}
	return true
}
