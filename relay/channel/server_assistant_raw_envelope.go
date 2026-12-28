package channel

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	common2 "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/requestbody"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
)

const (
	serverAssistantRawEnvelopeTokenEnv   = "ANSWER_RAW_ENVELOPE_TOKEN"
	serverAssistantRawEnvelopeHeader     = "X-Answer-Raw-Envelope-Token"
	serverAssistantRawEnvelopeFailure    = "X-Answer-Raw-Envelope-Failure"
	serverAssistantRawEnvelopeMedia      = "multipart/mixed"
	serverAssistantRawHistoryRecoveryKey = "server_assistant_raw_history_recovery"
)

// WithServerAssistantRawHistoryRecovery binds the canonical history owner to
// this relay attempt without importing relay into channel or replacing the
// original BodyStorage. Provider conversion must never become the raw part.
func WithServerAssistantRawHistoryRecovery(c *gin.Context, recover func([]byte) ([]byte, error)) func() {
	previous, _ := c.Get(serverAssistantRawHistoryRecoveryKey)
	c.Set(serverAssistantRawHistoryRecoveryKey, recover)
	return func() { c.Set(serverAssistantRawHistoryRecoveryKey, previous) }
}

// serverAssistantRawEnvelope is the request body and routing metadata for the
// private CPA extension endpoint. The first part is the body New API would
// ordinarily send to CPA; the second part is canonical inbound JSON with only
// unavailable or invalid historical state recovered by its scoped owner.
// Both readers are consumed exactly once by net/http.
type serverAssistantRawEnvelope struct {
	body                                  io.ReadCloser
	contentType                           string
	contentLength                         int64
	targetURL                             string
	token                                 string
	reader                                *serverAssistantEnvelopeReader
	normalBody, rawBody                   io.Reader
	normalSize, rawSize                   int64
	prefix, middle, suffix                []byte
	nativeNormalFactory, nativeRawFactory requestbody.Open
	nativeNormalSize, nativeRawSize       int64
}

func (e *serverAssistantRawEnvelope) bodyFactory() (requestbody.Open, error) {
	parts := []io.Reader{bytes.NewReader(e.prefix), e.normalBody,
		bytes.NewReader(e.middle), e.rawBody, bytes.NewReader(e.suffix)}
	factories := make([]requestbody.Open, 0, len(parts))
	for _, part := range parts {
		open, err := requestbody.Factory(part)
		if err != nil {
			return nil, err
		}
		factories = append(factories, open)
	}
	return requestbody.Join(factories...), nil
}

func serverAssistantRawEnvelopeToken() string {
	token := strings.TrimSpace(os.Getenv(serverAssistantRawEnvelopeTokenEnv))
	if len(token) < 32 || strings.ContainsAny(token, "\r\n") {
		return ""
	}
	return token
}

func serverAssistantResponsesInboundPath(path string) bool {
	switch path {
	case "/v1/responses", "/backend-api/codex/responses":
		return true
	default:
		return false
	}
}

// rewriteServerAssistantResponsesURL only changes the path. In particular,
// query parameters supplied by the configured CPA channel are retained.
func rewriteServerAssistantResponsesURL(rawURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", err
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", errors.New("server assistant target URL must be absolute")
	}
	if parsed.Path == "/v1/chat/completions" {
		parsed.Path = "/v1/server-assistant/chat/completions"
	} else {
		parsed.Path = "/v1/server-assistant/responses"
	}
	parsed.RawPath = ""
	return parsed.String(), nil
}

func serverAssistantRawEnvelopeEnabled(c *gin.Context, info *relaycommon.RelayInfo, targetURL string) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil || info == nil {
		return false
	}
	if info.IsChannelTest || (info.RelayMode != constant.RelayModeResponses && info.RelayMode != constant.RelayModeChatCompletions) {
		return false
	}
	// Pool billing binds the complete multipart wire envelope. The ordinary
	// part is validated for pricing, and the original part reaches assistant cards.
	// Old CLI releases cannot authenticate multipart pool requests. Enable this
	// only from the signed manifest so New API can be upgraded first safely.
	if info.PoolRoutingActive && !info.PoolAssistantEnvelope {
		return false
	}
	if serverAssistantRawEnvelopeToken() == "" || !isInternalCLIProxyTarget(targetURL) {
		return false
	}
	// Keep the ordinary part and its handler in the same public protocol.
	// Converted and provider-private routes retain their existing contract.
	target, err := url.Parse(targetURL)
	if err != nil {
		return false
	}
	if info.RelayMode == constant.RelayModeChatCompletions {
		return c.Request.URL.Path == "/v1/chat/completions" && target.Path == "/v1/chat/completions"
	}
	if target.Path != "/v1/responses" {
		return false
	}
	return serverAssistantResponsesInboundPath(c.Request.URL.Path)
}

func serverAssistantMultipartBoundary() (string, error) {
	// multipart.Writer supplies a standards-compliant random boundary. We only
	// use its boundary value; the actual body is streamed with io.MultiReader.
	writer := multipart.NewWriter(io.Discard)
	boundary := writer.Boundary()
	if err := writer.Close(); err != nil {
		return "", err
	}
	return boundary, nil
}

func checkedAddInt64(total *int64, value int64) error {
	if value < 0 || *total > math.MaxInt64-value {
		return errors.New("server assistant envelope length overflow")
	}
	*total += value
	return nil
}

func serverAssistantPartHeader(boundary, name string) []byte {
	return []byte(fmt.Sprintf("--%s\r\nContent-Disposition: form-data; name=\"%s\"\r\nContent-Type: application/json\r\n\r\n", boundary, name))
}

func serverAssistantEnvelopeLength(prefix, middle, suffix []byte, normalSize, rawSize int64) (int64, error) {
	if normalSize < 0 || rawSize < 0 {
		return 0, errors.New("server assistant envelope body size is unknown")
	}
	total := int64(0)
	for _, n := range []int64{int64(len(prefix)), normalSize, int64(len(middle)), rawSize, int64(len(suffix))} {
		if err := checkedAddInt64(&total, n); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// serverAssistantEnvelopeReader restores the original storage cursor when the
// transport closes the body. BodyStorage is shared with the normal relay
// path, so this prevents the raw side channel from leaving it at EOF.
type serverAssistantEnvelopeReader struct {
	reader     io.Reader
	rawStorage common2.BodyStorage
	rawOffset  int64
	mu         sync.Mutex
	closed     bool
	owned      []io.Closer // only derived normal-part readers, never raw storage
}

func (r *serverAssistantEnvelopeReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return 0, common2.ErrStorageClosed
	}
	n, err := r.reader.Read(p)
	if err == io.EOF {
		_ = r.restore()
	}
	return n, err
}

func (r *serverAssistantEnvelopeReader) restore() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.restoreLocked()
}

func (r *serverAssistantEnvelopeReader) restoreLocked() error {
	if r.rawStorage == nil {
		return nil
	}
	_, err := r.rawStorage.Seek(r.rawOffset, io.SeekStart)
	return err
}

func (r *serverAssistantEnvelopeReader) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	r.mu.Unlock()
	err := r.restore()
	for _, reader := range r.owned {
		err = errors.Join(err, reader.Close())
	}
	return err
}

func buildServerAssistantRawEnvelope(c *gin.Context, info *relaycommon.RelayInfo, targetURL string, normalBody io.Reader) (*serverAssistantRawEnvelope, error) {
	if !serverAssistantRawEnvelopeEnabled(c, info, targetURL) {
		return nil, nil
	}
	token := serverAssistantRawEnvelopeToken()
	storage, err := common2.GetBodyStorage(c)
	if err != nil {
		return nil, fmt.Errorf("load original body for server assistant envelope: %w", err)
	}
	rawOffset, err := storage.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, fmt.Errorf("save original body position: %w", err)
	}
	if _, err = storage.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewind original body: %w", err)
	}
	var rawBody io.Reader = storage
	rawSize := storage.Size()
	if info.RelayMode == constant.RelayModeChatCompletions {
		raw, readErr := storage.Bytes()
		if readErr != nil {
			_, _ = storage.Seek(rawOffset, io.SeekStart)
			return nil, readErr
		}
		adapted, adaptErr := serverAssistantChatContext(raw, canonicalSessionHeader(c), info.RequestId)
		if adaptErr != nil {
			_, _ = storage.Seek(rawOffset, io.SeekStart)
			// The selected card is not yet known here. An unsupported canonical
			// projection must not reject an otherwise valid ordinary Chat request.
			// Preserve the original route; assistant cards still fail closed at
			// their existing missing-envelope guard, without fabricated history.
			return nil, nil
		}
		rawBody, rawSize = bytes.NewReader(adapted), int64(len(adapted))
	}
	if value, exists := c.Get(serverAssistantRawHistoryRecoveryKey); exists {
		if recover, ok := value.(func([]byte) ([]byte, error)); ok && recover != nil {
			raw, readErr := storage.Bytes()
			if readErr != nil {
				_, _ = storage.Seek(rawOffset, io.SeekStart)
				return nil, fmt.Errorf("read original body for history recovery: %w", readErr)
			}
			recovered, recoverErr := recover(raw)
			if recoverErr != nil {
				_, _ = storage.Seek(rawOffset, io.SeekStart)
				return nil, fmt.Errorf("recover original history for server assistant: %w", recoverErr)
			}
			rawBody = bytes.NewReader(recovered)
			rawSize = int64(len(recovered))
		}
	}
	boundary, err := serverAssistantMultipartBoundary()
	if err != nil {
		_, _ = storage.Seek(rawOffset, io.SeekStart)
		return nil, fmt.Errorf("create server assistant multipart boundary: %w", err)
	}
	prefix := serverAssistantPartHeader(boundary, "request")
	middle := []byte(fmt.Sprintf("\r\n--%s\r\nContent-Disposition: form-data; name=\"raw_request\"\r\nContent-Type: application/json\r\n\r\n", boundary))
	suffix := []byte(fmt.Sprintf("\r\n--%s--\r\n", boundary))
	normalSize := int64(0)
	if info != nil {
		normalSize = info.UpstreamRequestBodySize
	}
	contentLength, err := serverAssistantEnvelopeLength(prefix, middle, suffix, normalSize, rawSize)
	if err != nil {
		_, _ = storage.Seek(rawOffset, io.SeekStart)
		return nil, err
	}
	reader := &serverAssistantEnvelopeReader{
		reader:     io.MultiReader(bytes.NewReader(prefix), normalBody, bytes.NewReader(middle), rawBody, bytes.NewReader(suffix)),
		rawStorage: storage,
		rawOffset:  rawOffset,
	}
	nativeNormalFactory, _ := requestbody.Factory(normalBody)
	nativeRawFactory, _ := requestbody.Factory(rawBody)
	rewrittenURL, err := rewriteServerAssistantResponsesURL(targetURL)
	if err != nil {
		_ = reader.Close()
		return nil, fmt.Errorf("rewrite server assistant target URL: %w", err)
	}
	return &serverAssistantRawEnvelope{
		body:          reader,
		contentType:   fmt.Sprintf("%s; boundary=%s", serverAssistantRawEnvelopeMedia, boundary),
		contentLength: contentLength,
		targetURL:     rewrittenURL,
		token:         token,
		reader:        reader, normalBody: normalBody, rawBody: rawBody,
		normalSize: normalSize, rawSize: rawSize, prefix: prefix, middle: middle, suffix: suffix,
		nativeNormalFactory: nativeNormalFactory, nativeRawFactory: nativeRawFactory,
		nativeNormalSize: normalSize, nativeRawSize: rawSize,
	}, nil
}

func isServerAssistantRawEnvelopeRequest(req *http.Request) bool {
	return req != nil && strings.TrimSpace(req.Header.Get(serverAssistantRawEnvelopeHeader)) != "" &&
		isInternalCLIProxyTarget(req.URL.String()) && (req.URL.Path == "/v1/server-assistant/responses" || req.URL.Path == "/v1/server-assistant/chat/completions")
}
