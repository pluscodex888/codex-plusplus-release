package channel

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/pkg/requestbody"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type nativeHistoryRequestProofs struct {
	tokens []string
	proofs []*service.NativeHistoryRejectionExpectation
}

// Callback state lives only until this physical request has been assembled.
// Each callback must prove the exact token in its own returned body.
func projectNativeHistoryRequestBody(c *gin.Context, raw []byte, headers http.Header, method, path string, allowGap bool, proofs *nativeHistoryRequestProofs) ([]byte, error) {
	pending := &nativeHistoryRequestProofs{}
	callbacks := []struct{ key, field string }{
		{"codexpp_native_history_projection", "_codexpp_native_history"},
		{"codexpp_native_history_gap_projection", "_codexpp_native_gap"},
	}
	if path == "/v1/server-assistant/responses" {
		callbacks = callbacks[1:] // The older portable token has an ordinary-only path contract.
	}
	for _, callback := range callbacks {
		delete(c.Keys, service.NativeHistoryRejectionExpectationKey)
		if callback.field == "_codexpp_native_gap" && !allowGap {
			continue
		}
		value, exists := c.Get(callback.key)
		project, ok := value.(func([]byte, http.Header, string, string) ([]byte, error))
		if !exists || !ok || project == nil {
			continue
		}
		out, err := project(raw, headers, method, path)
		if err != nil {
			delete(c.Keys, service.NativeHistoryRejectionExpectationKey)
			return nil, err
		}
		if value, exists := c.Get(service.NativeHistoryRejectionExpectationKey); exists {
			if proof, ok := value.(*service.NativeHistoryRejectionExpectation); ok {
				pending.tokens = append(pending.tokens, gjson.GetBytes(out, callback.field+".token").String())
				pending.proofs = append(pending.proofs, proof)
			}
		}
		delete(c.Keys, service.NativeHistoryRejectionExpectationKey)
		raw = out
	}
	// A later callback cannot retain trust for a token it removed or replaced.
	finalTokens := map[string]bool{
		gjson.GetBytes(raw, "_codexpp_native_history.token").String(): true,
		gjson.GetBytes(raw, "_codexpp_native_gap.token").String():     true,
	}
	for i, token := range pending.tokens {
		if token != "" && finalTokens[token] {
			proofs.tokens = append(proofs.tokens, token)
			proofs.proofs = append(proofs.proofs, pending.proofs[i])
		}
	}
	return raw, nil
}

func hasNativeHistoryRequestProjection(c *gin.Context, allowGap bool) bool {
	for _, key := range []string{"codexpp_native_history_projection", "codexpp_native_history_gap_projection"} {
		if key == "codexpp_native_history_gap_projection" && !allowGap {
			continue
		}
		if value, ok := c.Get(key); ok {
			if fn, ok := value.(func([]byte, http.Header, string, string) ([]byte, error)); ok && fn != nil {
				return true
			}
		}
	}
	return false
}

// The new private contract is opt-in only after the exact receiver origin has
// been upgraded. Private-network location alone does not prove support.
func nativeHistoryGapTargetEnabled(req *http.Request) bool {
	if req == nil || req.URL == nil || req.URL.User != nil || req.URL.RawQuery != "" || req.URL.Fragment != "" || req.URL.RawPath != "" || !isInternalCLIProxyTarget(req.URL.String()) {
		return false
	}
	target := strings.ToLower(req.URL.Scheme + "://" + req.URL.Host)
	for _, entry := range strings.Split(os.Getenv("CONTEXT_SUMMARY_NATIVE_GAP_CPA_ORIGINS"), ",") {
		u, err := url.Parse(strings.TrimSpace(entry))
		if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
			continue
		}
		if strings.ToLower(u.Scheme+"://"+u.Host) == target {
			return true
		}
	}
	return false
}

// Resolve the same final URL rewrite as DoApiRequest. An internal hostname or
// BaseURL alone cannot opt a different endpoint into the new private contract.
func NativeHistoryGapCPARoute(target string, info *relaycommon.RelayInfo) (internal, enabled bool) {
	target, err := glmGatewayRequestURL(target, info)
	if err != nil {
		return false, false
	}
	internal = isInternalCLIProxyTarget(target)
	req, err := http.NewRequest(http.MethodPost, target, nil)
	if err != nil || req.URL.Path != "/v1/responses" {
		return internal, false
	}
	return internal, nativeHistoryGapTargetEnabled(req)
}

// Only a server-owned callback can attach an independently signed history view.
// The native input stays intact. CPA consumes the private field before logging
// or dispatch, and chooses that copy only at a foreign physical destination.
func applyNativeHistoryRequest(c *gin.Context, req *http.Request) error {
	service.BindNativeHistoryRejectionExpectation(req, "", nil)
	if c != nil {
		delete(c.Keys, service.NativeHistoryRejectionExpectationKey)
		defer delete(c.Keys, service.NativeHistoryRejectionExpectationKey)
	}
	if c == nil || req == nil || req.URL == nil || req.Body == nil || req.Method != http.MethodPost || !isInternalCLIProxyTarget(req.URL.String()) || req.URL.Path != "/v1/responses" || strings.HasPrefix(req.Header.Get("Content-Type"), "multipart/") {
		return nil
	}
	allowGap := nativeHistoryGapTargetEnabled(req)
	if !hasNativeHistoryRequestProjection(c, allowGap) {
		return nil
	}
	// The existing incoming request can be large (images); do not copy an
	// unbounded body merely because the bounded history sidecar is available.
	const limit = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(req.Body, limit+1))
	if err != nil {
		return err
	}
	if len(raw) > limit {
		req.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), req.Body))
		return nil
	}
	_ = req.Body.Close()
	proofs := &nativeHistoryRequestProofs{}
	originalWire := append([]byte(nil), raw...)
	out, err := projectNativeHistoryRequestBody(c, raw, req.Header, req.Method, req.URL.Path, allowGap, proofs)
	if err != nil {
		return err
	}
	service.BindNativeHistoryRejectionExpectations(req, proofs.tokens, proofs.proofs)
	delete(c.Keys, service.NativeHistoryRejectionExpectationKey)
	req.Body = io.NopCloser(bytes.NewReader(out))
	req.ContentLength = int64(len(out))
	req.Header.Del("Content-Length")
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(out)), nil }
	if len(proofs.tokens) > 0 {
		service.BindPoolRecoveryTransportRefresh(req, func(retry *http.Request) error {
			refreshed := &nativeHistoryRequestProofs{}
			body, refreshErr := projectNativeHistoryRequestBody(c, originalWire, retry.Header, retry.Method, retry.URL.Path, allowGap, refreshed)
			if refreshErr != nil {
				return refreshErr
			}
			service.BindNativeHistoryRejectionExpectations(retry, refreshed.tokens, refreshed.proofs)
			retry.Body = io.NopCloser(bytes.NewReader(body))
			retry.ContentLength = int64(len(body))
			retry.Header.Del("Content-Length")
			retry.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
			return nil
		})
	}
	return nil
}

// A private envelope is assembled from independently owned readers, so adding a
// sidecar after identity signing does not parse/rewrite an arbitrary multipart
// upload or mutate the canonical BodyStorage. Large bodies remain streamed.
func applyNativeHistoryEnvelope(c *gin.Context, req *http.Request, envelope *serverAssistantRawEnvelope) error {
	service.BindNativeHistoryRejectionExpectation(req, "", nil)
	if c == nil {
		return nil
	}
	delete(c.Keys, service.NativeHistoryRejectionExpectationKey)
	defer delete(c.Keys, service.NativeHistoryRejectionExpectationKey)
	if req == nil || req.URL == nil || envelope == nil || envelope.reader == nil || req.Method != http.MethodPost || req.URL.Path != "/v1/server-assistant/responses" || !isServerAssistantRawEnvelopeRequest(req) || !nativeHistoryGapTargetEnabled(req) {
		return nil
	}
	value, exists := c.Get("codexpp_native_history_gap_projection")
	project, ok := value.(func([]byte, http.Header, string, string) ([]byte, error))
	readableValue, _ := c.Get("codexpp_native_envelope_readable")
	readable, _ := readableValue.(func([]byte, http.Header, string, string) ([]byte, error))
	streamValue, _ := c.Get("codexpp_native_envelope_stream")
	stream, _ := streamValue.(func(requestbody.Open, int64, http.Header, string, string) (io.ReadCloser, int64, error))
	if (!exists || !ok || project == nil) && readable == nil && stream == nil {
		return nil
	}
	const limit = 8 << 20
	proofs := &nativeHistoryRequestProofs{}
	parts := []struct {
		body io.Reader
		size int64
	}{{envelope.normalBody, envelope.normalSize}, {envelope.rawBody, envelope.rawSize}}
	for i := range parts {
		if i == 0 && parts[i].size > 2<<20 && stream != nil {
			if open, openErr := requestbody.Factory(parts[i].body); openErr == nil {
				derived, size, streamErr := stream(open, parts[i].size, req.Header, req.Method, req.URL.Path)
				if streamErr != nil {
					return streamErr
				}
				if derived != nil {
					parts[i].body, parts[i].size = derived, size
					envelope.reader.owned = append(envelope.reader.owned, derived)
					continue
				}
			}
		}
		if parts[i].size > limit {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(parts[i].body, limit+1))
		if err != nil {
			return err
		}
		if int64(len(raw)) != parts[i].size {
			return fmt.Errorf("native history envelope part length changed")
		}
		if i == 0 && readable != nil {
			raw, err = readable(raw, req.Header, req.Method, req.URL.Path)
			if err != nil {
				return err
			}
		}
		out, err := projectNativeHistoryRequestBody(c, raw, req.Header, req.Method, req.URL.Path, true, proofs)
		if err != nil {
			return err
		}
		parts[i].body, parts[i].size = bytes.NewReader(out), int64(len(out))
	}
	length, err := serverAssistantEnvelopeLength(envelope.prefix, envelope.middle, envelope.suffix, parts[0].size, parts[1].size)
	if err != nil {
		return err
	}
	envelope.reader.reader = io.MultiReader(bytes.NewReader(envelope.prefix), parts[0].body, bytes.NewReader(envelope.middle), parts[1].body, bytes.NewReader(envelope.suffix))
	envelope.normalBody, envelope.rawBody = parts[0].body, parts[1].body
	envelope.normalSize, envelope.rawSize = parts[0].size, parts[1].size
	envelope.contentLength, req.ContentLength = length, length
	req.Header.Del("Content-Length")
	service.BindNativeHistoryRejectionExpectations(req, proofs.tokens, proofs.proofs)
	if len(proofs.tokens) > 0 {
		bindNativeHistoryEnvelopeRecovery(c, req, envelope)
	}
	return nil
}

// Pool recovery refreshes the level-wire nonce before its single retry. Reuse
// the immutable unprojected parts to mint a new native-gap token for that
// nonce; replaying the already projected multipart body would make CPA reject
// the retry as a native history contract violation.
func bindNativeHistoryEnvelopeRecovery(c *gin.Context, req *http.Request, envelope *serverAssistantRawEnvelope) {
	if !service.HasNativeHistoryRequestProof(req) {
		return
	}
	service.BindPoolRecoveryTransportRefresh(req, func(retry *http.Request) error {
		if envelope == nil || envelope.nativeNormalFactory == nil || envelope.nativeRawFactory == nil {
			return fmt.Errorf("native history retry body is not independently reopenable")
		}
		normal, err := envelope.nativeNormalFactory()
		if err != nil {
			return err
		}
		raw, err := envelope.nativeRawFactory()
		if err != nil {
			_ = normal.Close()
			return err
		}
		candidate := *envelope
		readerCopy := *envelope.reader
		readerCopy.owned = append([]io.Closer(nil), envelope.reader.owned...)
		candidate.reader = &readerCopy
		candidate.normalBody, candidate.rawBody = normal, raw
		candidate.normalSize, candidate.rawSize = envelope.nativeNormalSize, envelope.nativeRawSize
		if err := applyNativeHistoryEnvelope(c, retry, &candidate); err != nil {
			_ = normal.Close()
			_ = raw.Close()
			return err
		}
		open, err := candidate.bodyFactory()
		if err != nil {
			return err
		}
		body, err := open()
		if err != nil {
			return err
		}
		retry.Body = body
		retry.GetBody = func() (io.ReadCloser, error) {
			factory, factoryErr := candidate.bodyFactory()
			if factoryErr != nil {
				return nil, factoryErr
			}
			return factory()
		}
		retry.ContentLength = candidate.contentLength
		retry.Header.Del("Content-Length")
		return nil
	})
}

func authenticateNativeHistoryResponse(req *http.Request, resp *http.Response) {
	if resp == nil {
		return
	}
	if req == nil || req.URL == nil || resp.Request == nil || resp.Request.URL == nil || resp.Request.Response != nil || req.Method != http.MethodPost || (req.URL.Path != "/v1/responses" && !(req.URL.Path == "/v1/server-assistant/responses" && isServerAssistantRawEnvelopeRequest(req))) || !isInternalCLIProxyTarget(req.URL.String()) || resp.Request.URL.String() != req.URL.String() {
		service.AuthenticateNativeHistoryRejection(nil, resp)
		return
	}
	service.AuthenticateNativeHistoryRejection(req, resp)
}
