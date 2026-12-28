package service

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/clientdualwire"
	"github.com/QuantumNous/new-api/pkg/requestbody"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const clientHistoryPoolNativeKey = "client_history_pool_native_v1"

// This state is installed only from the authenticated client packet. It cannot
// read a server history mirror or grant an additional model invocation.
type ClientHistoryPoolNativeSpec struct {
	Scope                       clientdualwire.Scope
	RequestID, SessionID, KeyID string
	RequireDomain               string
	Key                         []byte
	ProjectNative               func(commonJSON []byte) (nativeInput []byte, domain string)
	ProjectCandidates           func(commonJSON []byte) ([]clientdualwire.CandidateClaim, []clientdualwire.CandidateInput)
}

type clientHistoryPoolNative struct {
	mu                                   sync.Mutex
	owner                                *gin.Context
	spec                                 ClientHistoryPoolNativeSpec
	prepared                             clientdualwire.PreparedRequest
	candidates                           *clientPoolNativeV2Prepared
	commonBody, nativeInput              []byte
	target, token, providerSHA, localSHA string
	responseBound                        bool
	invalid                              bool
}

// Ingress and physical delivery have deliberately different identities. The
// existing invocation/pool ledger owns IngressSHA; only the signed final
// executor can attest PhysicalSHA and Domain.
type ClientHistoryPoolNativeEvidence struct {
	RequestID, OfferSHA, IngressSHA, PhysicalSHA, Domain, Model, OutputSHA, Selected string
	Input, ContextManagement                                                         json.RawMessage
}

// This is a signed delegation, not evidence of an observed remote credential.
// Read it from the actual private child's final dispatch guard, after its pool
// owner has registered the same ingress bytes.
type ClientHistoryPoolNativeDispatchEvidence struct {
	RequestID, IngressSHA256, OfferSHA256, RequireDomain string
}

func ClientHistoryPoolNativeDispatch(c *gin.Context, info *relaycommon.RelayInfo) (ClientHistoryPoolNativeDispatchEvidence, bool) {
	var empty ClientHistoryPoolNativeDispatchEvidence
	s := clientPoolNativeState(c)
	if s == nil || info == nil || info.RequestId != s.spec.RequestID || c.Request.Context().Err() != nil {
		return empty, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.spec.RequireDomain == "" || s.prepared.OfferSHA256 == "" || s.prepared.Claims.RequireDomain != s.spec.RequireDomain {
		return empty, false
	}
	owner, ok := info.Billing.(*PoolStageBillingSettler)
	if !ok || owner == nil {
		return empty, false
	}
	owner.mu.Lock()
	registered, request := owner.registered, owner.request
	owner.mu.Unlock()
	if !registered || request.RequestID != info.RequestId || request.UserID != info.UserId || request.TokenID != info.TokenId || request.RequestDigest != s.prepared.IngressDeliverySHA256 {
		return empty, false
	}
	return ClientHistoryPoolNativeDispatchEvidence{RequestID: s.spec.RequestID, IngressSHA256: s.prepared.IngressDeliverySHA256, OfferSHA256: s.prepared.OfferSHA256, RequireDomain: s.spec.RequireDomain}, true
}

func InstallClientHistoryPoolNative(c *gin.Context, spec ClientHistoryPoolNativeSpec) error {
	if c == nil || c.Request == nil || spec.RequestID == "" || common.GetContextKeyString(c, common.RequestIdKey) != spec.RequestID ||
		spec.Scope.OwnerID == "" || spec.Scope.SessionSHA256 != clientdualwire.Digest([]byte(spec.SessionID)) || spec.SessionID == "" || len(spec.Key) < 32 || spec.KeyID == "" {
		return clientdualwire.ErrContract
	}
	if spec.RequireDomain != "" && !nativeCredentialDigest(spec.RequireDomain) {
		return clientdualwire.ErrContract
	}
	if _, exists := c.Get(clientHistoryPoolNativeKey); exists {
		return clientdualwire.ErrContract
	}
	spec.Key = bytes.Clone(spec.Key)
	c.Set(clientHistoryPoolNativeKey, &clientHistoryPoolNative{owner: c, spec: spec})
	return nil
}

// A mandatory paid rebind cannot fall back to an unsigned ordinary request.
// This proves only that a required offer was prepared for delegated checking;
// the actual remote account is established later by the settled attestation.
func CheckClientHistoryPoolNativeRequired(c *gin.Context) error {
	if c == nil {
		return nil
	}
	value, _ := c.Get(clientHistoryPoolNativeKey)
	s, _ := value.(*clientHistoryPoolNative)
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.spec.RequireDomain != "" && (s.owner != c || c.Request == nil || common.GetContextKeyString(c, common.RequestIdKey) != s.spec.RequestID || s.prepared.OfferSHA256 == "" || s.prepared.Claims.RequireDomain != s.spec.RequireDomain) {
		return clientdualwire.ErrContract
	}
	return nil
}

func ClearClientHistoryPoolNative(c *gin.Context) {
	if c != nil {
		delete(c.Keys, clientHistoryPoolNativeKey)
	}
}

func clientPoolNativeState(c *gin.Context) *clientHistoryPoolNative {
	if c == nil {
		return nil
	}
	value, _ := c.Get(clientHistoryPoolNativeKey)
	s, _ := value.(*clientHistoryPoolNative)
	if s == nil || s.owner != c || c.Request == nil || common.GetContextKeyString(c, common.RequestIdKey) != s.spec.RequestID {
		return nil
	}
	return s
}

func HasClientHistoryPoolNativeOffer(c *gin.Context) bool {
	s := clientPoolNativeState(c)
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prepared.OfferSHA256 != ""
}

// Called after identity headers and before the original pool wire digest is
// registered. A receiver is explicitly configured as upgraded; unknown targets
// keep the original readable request. Every miss preserves Body/GetBody.
func ApplyClientHistoryPoolNative(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, enabled bool) bool {
	s := clientPoolNativeState(c)
	if s == nil || !enabled || info == nil || req == nil || req.URL == nil || req.Body == nil || req.GetBody == nil || req.Method != http.MethodPost || req.Context().Err() != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prepared.OfferSHA256 != "" {
		return false
	}
	reader, err := req.GetBody()
	if err != nil {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(reader, clientdualwire.MaxBodyBytes+1))
	_ = reader.Close()
	if err != nil || len(raw) > clientdualwire.MaxBodyBytes {
		return false
	}
	prepared, native, candidates, err := prepareClientHistoryPoolNative(s, info, req, raw)
	if err != nil {
		return false
	}
	s.prepared, s.commonBody, s.nativeInput = prepared, bytes.Clone(raw), bytes.Clone(native)
	s.candidates = candidates
	s.target = req.URL.String()
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(prepared.Body))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(prepared.Body)), nil }
	req.ContentLength = int64(len(prepared.Body))
	if req.Header.Get("Content-Length") != "" {
		req.Header.Set("Content-Length", strconv.Itoa(len(prepared.Body)))
	}
	return true
}

// The raw assistant part has an independent source. Its offer never asserts
// equality with the ordinary provider part. Both parts and their framing remain
// covered by the original pool's complete-wire admission and settlement.
// build must derive independent readers without changing the current request.
func ApplyClientHistoryPoolNativeEnvelope(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, raw []byte,
	build func([]byte) (requestbody.Open, int64, error)) bool {
	s := clientPoolNativeState(c)
	if s == nil || info == nil || req == nil || req.URL == nil || req.Body == nil || build == nil || req.Context().Err() != nil ||
		req.Method != http.MethodPost || req.URL.Path != "/v1/server-assistant/responses" || len(raw) > clientdualwire.MaxBodyBytes {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prepared.OfferSHA256 != "" {
		return false
	}
	prepared, native, candidates, err := prepareClientHistoryPoolNative(s, info, req, raw)
	if err != nil {
		return false
	}
	open, size, err := build(prepared.Body)
	if err != nil || open == nil || size <= 0 {
		return false
	}
	reader, err := open()
	if err != nil {
		return false
	}
	inspection := req.Clone(req.Context())
	inspection.ContentLength = size
	// Inspect computes the actual multipart digest including any epilogue;
	// the later existing pool owner still validates and authorizes the normal
	// request. An inner offer digest is never substituted for this wire digest.
	wireSHA, err := requestbody.Inspect(inspection, reader, requestbody.MaxPartBytes, func(io.Reader) error { return nil })
	_ = reader.Close()
	if err != nil {
		return false
	}
	body, err := open()
	if err != nil {
		return false
	}
	prepared.IngressDeliverySHA256 = wireSHA
	s.prepared, s.commonBody, s.nativeInput = prepared, bytes.Clone(raw), bytes.Clone(native)
	s.candidates = candidates
	s.target = req.URL.String()
	_ = req.Body.Close()
	req.Body, req.GetBody, req.ContentLength = body, open, size
	req.Header.Del("Content-Length")
	return true
}

// Caller owns s.mu and has not changed either the state or request yet.
func prepareClientHistoryPoolNative(s *clientHistoryPoolNative, info *relaycommon.RelayInfo, req *http.Request, raw []byte) (clientdualwire.PreparedRequest, []byte, *clientPoolNativeV2Prepared, error) {
	var empty clientdualwire.PreparedRequest
	owner, ok := info.Billing.(*PoolStageBillingSettler)
	if !ok {
		return empty, nil, nil, clientdualwire.ErrContract
	}
	owner.mu.Lock()
	owned := owner.request.RequestID == s.spec.RequestID && owner.request.UserID == info.UserId && owner.request.TokenID == info.TokenId && !owner.registered
	owner.mu.Unlock()
	if !owned || strconv.Itoa(info.UserId) != s.spec.Scope.OwnerID || req.Header.Get("X-Answer-User-ID") != s.spec.Scope.OwnerID || req.Header.Get("Session_id") != s.spec.SessionID {
		return empty, nil, nil, clientdualwire.ErrContract
	}
	nonce, unique := nativeCredentialHeader(req.Header, "X-Answer-Level-Nonce")
	if !unique || nonce == "" {
		return empty, nil, nil, clientdualwire.ErrContract
	}
	if prepared, candidates, ok := prepareClientPoolNativeCandidates(s, info, req, raw, nonce); ok {
		return prepared, nil, candidates, nil
	}
	var native []byte
	domain := ""
	if s.spec.ProjectNative != nil {
		native, domain = s.spec.ProjectNative(bytes.Clone(raw))
	}
	now := time.Now().Unix()
	prepared, err := clientdualwire.BuildRequest(clientdualwire.Claims{
		Version: 1, KeyID: s.spec.KeyID, Scope: s.spec.Scope, RequestID: s.spec.RequestID, ExpectedDomain: domain, RequireDomain: s.spec.RequireDomain,
		Method: req.Method, Path: req.URL.Path, IdentityNonce: nonce, IssuedAt: now, ExpiresAt: now + 300,
	}, raw, native, s.spec.Key)
	return prepared, native, nil, err
}

// Header proofs never escape to a public client, even on an ineligible route.
func CaptureClientHistoryPoolNativeHeader(c *gin.Context, req *http.Request, resp *http.Response) {
	if resp == nil {
		return
	}
	values := resp.Header.Values(clientdualwire.ReceiptHeader)
	resp.Header.Del(clientdualwire.ReceiptHeader)
	s := clientPoolNativeState(c)
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(values) > 1 || len(values) == 1 && len(values[0]) > clientdualwire.MaxTokenBytes || req == nil || req.URL == nil || req.URL.String() != s.target ||
		resp.Request != nil && (resp.Request.URL == nil || resp.Request.URL.String() != s.target) || resp.StatusCode < 200 || resp.StatusCode >= 300 || s.prepared.OfferSHA256 == "" {
		s.invalid = true
		return
	}
	s.responseBound = true
	if len(values) == 1 {
		s.token = values[0]
	}
}

// Observe is before model-name restoration. SSE proof sits outside response so
// removing it preserves the exact signed response bytes. No proof means an
// optional cache miss, not a failed ordinary request.
func ObserveClientHistoryPoolNativeResponse(c *gin.Context, raw []byte, stream bool) []byte {
	s := clientPoolNativeState(c)
	clean, response, token := raw, raw, ""
	privateCount := 0
	terminal := !stream
	if stream {
		field := gjson.GetBytes(raw, clientdualwire.ReceiptField)
		if field.Exists() {
			// Strip all duplicate private fields too. Adoption stays invalid, but
			// private routing metadata must never escape through an error path.
			var sanitized bytes.Buffer
			sanitized.WriteByte('{')
			first := true
			gjson.ParseBytes(raw).ForEach(func(k, v gjson.Result) bool {
				if k.Str == clientdualwire.ReceiptField {
					privateCount++
					return true
				}
				if !first {
					sanitized.WriteByte(',')
				}
				first = false
				sanitized.WriteString(k.Raw)
				sanitized.WriteByte(':')
				sanitized.WriteString(v.Raw)
				return true
			})
			sanitized.WriteByte('}')
			if stripped, err := sjson.DeleteBytes(raw, clientdualwire.ReceiptField); err == nil {
				clean = stripped
			}
			if field.Type == gjson.String {
				token = field.String()
			}
			if privateCount > 1 {
				clean = sanitized.Bytes()
			}
		}
		terminal = gjson.GetBytes(raw, "type").String() == "response.completed"
		response = []byte(gjson.GetBytes(raw, "response").Raw)
	}
	if s == nil || !terminal {
		return clean
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prepared.OfferSHA256 == "" {
		return clean
	}
	var document map[string]json.RawMessage
	if !s.responseBound || common.DecodeJsonStrict(raw, &document) != nil || len(response) == 0 || len(response) > clientdualwire.MaxBodyBytes || s.providerSHA != "" {
		s.invalid = true
		return clean
	}
	if stream {
		if privateCount != 1 || len(token) == 0 || len(token) > clientdualwire.MaxTokenBytes || s.token != "" {
			s.invalid = true
			return clean
		}
		s.token = token
	}
	s.providerSHA = clientdualwire.Digest(response)
	return clean
}

// The adapter calls this immediately after its existing model-only restore.
// Bind both raw identities; verification never hashes the restored body as if
// it were the remote executor's original wire response.
func BindClientHistoryPoolNativeResponse(c *gin.Context, local []byte, stream bool) {
	s := clientPoolNativeState(c)
	if s == nil {
		return
	}
	if stream {
		if gjson.GetBytes(local, "type").String() != "response.completed" {
			return
		}
		local = []byte(gjson.GetBytes(local, "response").Raw)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.providerSHA != "" && len(local) > 0 {
		s.localSHA = clientdualwire.Digest(local)
	}
}

// Read only after the ordinary settlement has succeeded. HTTP status and a
// signed native proof alone do not authorize adoption or a second charge.
func ClientHistoryPoolNativeReceipt(c *gin.Context, info *relaycommon.RelayInfo, local []byte) (ClientHistoryPoolNativeEvidence, bool) {
	var empty ClientHistoryPoolNativeEvidence
	s := clientPoolNativeState(c)
	// A completed private round has closed its scoped timeout before the paid
	// host joins its receipt. Publication checks the live parent's epoch/context;
	// a canceled child context does not invalidate already settled evidence.
	if s == nil || info == nil || info.RequestId != s.spec.RequestID {
		return empty, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.invalid || s.token == "" || s.providerSHA == "" || (clientdualwire.Digest(local) != s.localSHA && clientdualwire.Digest(local) != s.providerSHA) {
		return empty, false
	}
	producer, err := ContextSummaryProducerIdentityForRelay(info)
	if err != nil || producer.Kind != "signed_pool_receipt" || producer.RequestID != s.spec.RequestID {
		return empty, false
	}
	request, err := model.GetPoolStageRequest(info.RequestId)
	if err != nil || request.RequestDigest != s.prepared.IngressDeliverySHA256 {
		return empty, false
	}
	stage, err := model.GetPoolBillingStage(info.RequestId, producer.StageIndex)
	// Non-streaming terminal bytes can be held until Finish, so the original
	// receipt may truthfully say OutputCommitted=false. The producer join above
	// already requires a successful settled receipt and exact committed-field
	// consistency; the independent attestation proves this completed output.
	if err != nil || stage.State != "settled" || stage.UsagePending {
		return empty, false
	}
	if s.candidates != nil {
		return clientPoolNativeCandidatesReceipt(s, producer.UpstreamModel, request, stage, local)
	}
	a, err := clientdualwire.VerifyAttestation(s.token, s.spec.KeyID, s.spec.Key, clientdualwire.Expectation{
		Scope: s.spec.Scope, RequestID: s.spec.RequestID, OfferSHA256: s.prepared.OfferSHA256,
		IngressDeliverySHA256: s.prepared.IngressDeliverySHA256, OutputSHA256: s.providerSHA,
		Pool: clientdualwire.PoolBinding{RequestDigest: request.RequestDigest, PlanRevision: request.PlanRevision, StageIndex: producer.StageIndex, Nonce: stage.Nonce},
	}, time.Now())
	if err != nil || a.Model != producer.UpstreamModel || s.spec.RequireDomain != "" && a.Domain != s.spec.RequireDomain {
		return empty, false
	}
	var body map[string]json.RawMessage
	if common.DecodeJsonStrict(s.commonBody, &body) != nil {
		return empty, false
	}
	input := body["input"]
	if a.Selected == "native" {
		if len(s.nativeInput) == 0 || a.Domain != s.prepared.Claims.ExpectedDomain {
			return empty, false
		}
		input = s.nativeInput
	}
	return ClientHistoryPoolNativeEvidence{RequestID: a.RequestID, OfferSHA: a.OfferSHA256, IngressSHA: a.IngressDeliverySHA256, PhysicalSHA: a.PhysicalDeliverySHA256,
		Domain: a.Domain, Model: a.Model, OutputSHA: clientdualwire.Digest(local), Selected: a.Selected, Input: bytes.Clone(input), ContextManagement: bytes.Clone(body["context_management"])}, true
}
