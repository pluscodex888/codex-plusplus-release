package relayclient

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"answergata/internal/dohresolver"
)

var (
	ErrFirstByteTimeout = fmt.Errorf("relay first byte timeout")
	ErrIdleTimeout      = fmt.Errorf("relay idle timeout")
)

const maxUpstreamErrorBodyBytes = 64 << 10

const (
	initialStreamRetryDelay = 250 * time.Millisecond
	maxStreamRetryDelay     = 2 * time.Second
	defaultHeaderTimeout    = 60 * time.Second
	imageHeaderTimeout      = 10 * time.Minute
)

type UpstreamStatusError struct {
	StatusCode int
	Body       []byte
	RequestID  string
}

func (e *UpstreamStatusError) Error() string {
	return fmt.Sprintf("relay rejected request with status %d", e.StatusCode)
}

type Client struct {
	httpClient       *http.Client
	streamHTTPClient *http.Client
	imageHTTPClient  *http.Client
}

type requestIDContextKey struct{}
type answerSessionIDContextKey struct{}
type registeredEmailContextKey struct{}

// WithRequestID propagates the authenticated gateway request id to the relay
// so downstream usage records can be joined back to session.UserEmail.
func WithRequestID(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, requestIDContextKey{}, strings.TrimSpace(requestID))
}

// WithAnswerSessionID propagates the stable Answer session identity to the
// relay. The session email is indexed once at registration, not per request.
func WithAnswerSessionID(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, answerSessionIDContextKey{}, strings.TrimSpace(sessionID))
}

// WithRegisteredEmail propagates the already-authenticated Answer registration
// email to the relay. It is set from the session created by Answer exchange;
// callers never need to look up the mailbox per request.
func WithRegisteredEmail(ctx context.Context, email string) context.Context {
	return context.WithValue(ctx, registeredEmailContextKey{}, strings.TrimSpace(email))
}

func New() *Client {
	return &Client{
		httpClient: newHTTPClient(defaultHeaderTimeout),
		// Stream owns its first-byte deadline through the request context. A
		// transport-level header timeout would cut a 300-second model request
		// into repeated 60-second upstream generations.
		streamHTTPClient: newHTTPClient(0),
		imageHTTPClient:  newHTTPClient(imageHeaderTimeout),
	}
}

func newHTTPClient(responseHeaderTimeout time.Duration) *http.Client {
	return &http.Client{
		Transport: dohresolver.NewHTTPTransport(&http.Transport{
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   20,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: responseHeaderTimeout,
		}),
		Timeout: 0,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (c *Client) Models(ctx context.Context, baseURL, apiKey, clientVersion string) (int, []byte, error) {
	modelsURL := endpoint(baseURL, "models")
	if strings.TrimSpace(clientVersion) != "" {
		parsed, err := url.Parse(modelsURL)
		if err != nil {
			return 0, nil, err
		}
		query := parsed.Query()
		query.Set("client_version", strings.TrimSpace(clientVersion))
		parsed.RawQuery = query.Encode()
		modelsURL = parsed.String()
	}
	request, err := c.request(ctx, http.MethodGet, modelsURL, apiKey, nil)
	if err != nil {
		return 0, nil, err
	}
	if negotiated, _ := ctx.Value(teamContextCatalogKey{}).(bool); negotiated {
		request.Header.Set("X-AiOpenTool-Team-Protocol", TeamContextCapability)
	}
	response, err := c.httpClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return response.StatusCode, nil, fmt.Errorf("relay rejected request with status %d", response.StatusCode)
	}
	return response.StatusCode, body, err
}

func (c *Client) JSON(ctx context.Context, baseURL, apiKey, method string, body []byte) (int, []byte, error) {
	request, err := c.request(ctx, http.MethodPost, endpoint(baseURL, method), apiKey, body)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return response.StatusCode, nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return response.StatusCode, nil, fmt.Errorf("relay rejected request with status %d", response.StatusCode)
	}
	return response.StatusCode, responseBody, nil
}

func (c *Client) ImageGenerations(ctx context.Context, baseURL, apiKey, queueID string, body []byte, imageDeliveryAccept []string) (int, []byte, http.Header, error) {
	request, err := c.request(ctx, http.MethodPost, endpoint(baseURL, "images/generations"), apiKey, body)
	if err != nil {
		return 0, nil, nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Image-Queue-ID", queueID)
	if len(imageDeliveryAccept) > 0 {
		request.Header.Set("X-AIO-Image-Delivery-Accept", strings.Join(imageDeliveryAccept, ","))
	}
	client := c.imageHTTPClient
	if client == nil {
		client = c.httpClient
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, nil, err
	}
	defer response.Body.Close()
	body, err = io.ReadAll(io.LimitReader(response.Body, (16<<20)+1))
	if err != nil {
		return response.StatusCode, nil, response.Header.Clone(), err
	}
	if len(body) > 16<<20 {
		return response.StatusCode, nil, response.Header.Clone(), fmt.Errorf("relay response too large")
	}
	return response.StatusCode, body, response.Header.Clone(), nil
}

func (c *Client) ImageQueue(ctx context.Context, baseURL, apiKey, queueID string) (int, []byte, error) {
	request, err := c.request(ctx, http.MethodGet, endpoint(baseURL, "images/queue/"+url.PathEscape(queueID)), apiKey, nil)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	return c.doJSON(request, 1<<20)
}

func (c *Client) ImageDeliveryProfile(ctx context.Context, baseURL, apiKey string) (int, []byte, error) {
	request, err := c.request(ctx, http.MethodGet, endpoint(baseURL, "image-delivery/profile"), apiKey, nil)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	return c.doJSON(request, 1<<20)
}

func (c *Client) Notice(ctx context.Context, baseURL string) (int, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, relayAPIEndpoint(baseURL, "notice"), nil)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	return c.doJSON(request, 1<<20)
}

func (c *Client) ClaimDeviceReward(ctx context.Context, baseURL, apiKey, ticket, deviceCluster string) (int, []byte, error) {
	timestamp := time.Now().Unix()
	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		return 0, nil, err
	}
	nonce := hex.EncodeToString(nonceBytes)
	mac := hmac.New(sha256.New, []byte(strings.TrimSpace(apiKey)))
	_, _ = mac.Write([]byte(strconv.FormatInt(timestamp, 10) + "\n" + nonce + "\n" + deviceCluster))
	body, err := json.Marshal(map[string]any{
		"device_hash":   deviceCluster,
		"reward_ticket": ticket,
		"timestamp":     timestamp,
		"nonce":         nonce,
		"signature":     hex.EncodeToString(mac.Sum(nil)),
	})
	if err != nil {
		return 0, nil, err
	}
	request, err := c.request(ctx, http.MethodPost, relayAPIEndpoint(baseURL, "reward/device/claim"), apiKey, body)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	return c.doJSON(request, 1<<20)
}

func (c *Client) doJSON(request *http.Request, limit int64) (int, []byte, error) {
	response, err := c.httpClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return response.StatusCode, nil, err
	}
	if int64(len(body)) > limit {
		return response.StatusCode, nil, fmt.Errorf("relay response too large")
	}
	return response.StatusCode, body, nil
}

func (c *Client) Stream(ctx context.Context, baseURL, apiKey, method string, body []byte, firstByteTimeout, idleTimeout time.Duration, onEvent func([]byte) error) (int, error) {
	firstByteDeadline := time.Now().Add(firstByteTimeout)
	lastStatus := 0
	retryDelay := initialStreamRetryDelay
	for {
		if ctx.Err() != nil {
			return lastStatus, ctx.Err()
		}
		if time.Until(firstByteDeadline) <= 0 {
			return lastStatus, ErrFirstByteTimeout
		}
		status, emitted, err := c.streamAttempt(
			ctx,
			baseURL,
			apiKey,
			method,
			body,
			firstByteDeadline,
			idleTimeout,
			onEvent,
		)
		if status != 0 {
			lastStatus = status
		}
		if single, _ := ctx.Value(teamSingleAttemptKey{}).(bool); single || err == nil || emitted || !isRetryableStreamError(err) {
			return status, err
		}
		if errors.Is(err, ErrFirstByteTimeout) || time.Until(firstByteDeadline) <= 0 {
			return lastStatus, ErrFirstByteTimeout
		}
		wait := retryDelay
		if remaining := time.Until(firstByteDeadline); wait > remaining {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return lastStatus, ctx.Err()
		case <-timer.C:
		}
		if retryDelay < maxStreamRetryDelay {
			retryDelay *= 2
			if retryDelay > maxStreamRetryDelay {
				retryDelay = maxStreamRetryDelay
			}
		}
	}
}

type retryableStreamError struct{ err error }

func (e *retryableStreamError) Error() string { return e.err.Error() }
func (e *retryableStreamError) Unwrap() error { return e.err }

func isRetryableStreamError(err error) bool {
	var retryable *retryableStreamError
	return errors.As(err, &retryable)
}

func isRetryableStreamStatus(status int) bool {
	switch status {
	case http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func (c *Client) streamAttempt(
	ctx context.Context,
	baseURL, apiKey, method string,
	body []byte,
	firstByteDeadline time.Time,
	idleTimeout time.Duration,
	onEvent func([]byte) error,
) (int, bool, error) {
	attemptCtx, cancelAttempt := context.WithCancel(ctx)
	defer cancelAttempt()
	firstByteTimer := time.AfterFunc(time.Until(firstByteDeadline), cancelAttempt)
	stopFirstByteTimer := func() {
		if firstByteTimer != nil {
			firstByteTimer.Stop()
			firstByteTimer = nil
		}
	}
	defer stopFirstByteTimer()

	request, err := c.request(attemptCtx, http.MethodPost, endpoint(baseURL, method), apiKey, body)
	if err != nil {
		return 0, false, err
	}
	request.Header.Set("Accept", "text/event-stream")
	httpClient := c.streamHTTPClient
	if httpClient == nil {
		// Preserve tests and callers that construct Client with a custom
		// transport instead of New().
		httpClient = c.httpClient
	}
	response, err := httpClient.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return 0, false, ctx.Err()
		}
		if time.Until(firstByteDeadline) <= 0 {
			return 0, false, ErrFirstByteTimeout
		}
		return 0, false, &retryableStreamError{err: err}
	}
	defer response.Body.Close()
	observeTeamModelStep(ctx, response.Header.Get("X-AiOpenTool-Team-Step-Id"))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		errorBody, readErr := io.ReadAll(io.LimitReader(response.Body, maxUpstreamErrorBodyBytes+1))
		if ctx.Err() != nil {
			return response.StatusCode, false, ctx.Err()
		}
		if time.Until(firstByteDeadline) <= 0 {
			return response.StatusCode, false, ErrFirstByteTimeout
		}
		if readErr != nil {
			return response.StatusCode, false, &retryableStreamError{err: readErr}
		}
		if len(errorBody) > maxUpstreamErrorBodyBytes {
			errorBody = errorBody[:maxUpstreamErrorBodyBytes]
		}
		statusErr := &UpstreamStatusError{
			StatusCode: response.StatusCode,
			Body:       errorBody,
			RequestID:  response.Header.Get("X-Request-ID"),
		}
		// A structured upstream rejection is a completed business response.
		// Forward it unchanged; the gateway must not reinterpret its code or
		// replay the model request until the first-byte deadline expires.
		var envelope map[string]json.RawMessage
		structuredError := json.Unmarshal(errorBody, &envelope) == nil && len(envelope["error"]) > 0 && string(envelope["error"]) != "null"
		if isRetryableStreamStatus(response.StatusCode) && !structuredError {
			return response.StatusCode, false, &retryableStreamError{err: statusErr}
		}
		return response.StatusCode, false, statusErr
	}
	type result struct {
		data []byte
		err  error
	}
	results := make(chan result, 1)
	go func() {
		defer close(results)
		reader := bufio.NewReaderSize(response.Body, 512<<10)
		for {
			chunk, readErr := reader.ReadSlice('\n')
			if len(chunk) > 0 {
				select {
				case results <- result{data: append([]byte(nil), chunk...)}:
				case <-attemptCtx.Done():
					return
				}
			}
			if readErr == nil || readErr == bufio.ErrBufferFull {
				continue
			}
			if readErr != io.EOF {
				select {
				case results <- result{err: readErr}:
				case <-attemptCtx.Done():
				}
			}
			return
		}
	}()
	timeout := time.Until(firstByteDeadline)
	emitted := false
	for {
		if timeout <= 0 && !emitted {
			_ = response.Body.Close()
			return response.StatusCode, emitted, ErrFirstByteTimeout
		}
		var timer *time.Timer
		var timerC <-chan time.Time
		if timeout > 0 {
			timer = time.NewTimer(timeout)
			timerC = timer.C
		}
		stopTimer := func() {
			if timer != nil {
				timer.Stop()
			}
		}
		select {
		case <-ctx.Done():
			stopTimer()
			return response.StatusCode, emitted, ctx.Err()
		case <-attemptCtx.Done():
			stopTimer()
			if ctx.Err() != nil {
				return response.StatusCode, emitted, ctx.Err()
			}
			return response.StatusCode, emitted, ErrFirstByteTimeout
		case <-timerC:
			_ = response.Body.Close()
			if !emitted {
				return response.StatusCode, false, ErrFirstByteTimeout
			}
			return response.StatusCode, true, ErrIdleTimeout
		case item, ok := <-results:
			stopTimer()
			if !ok {
				if !emitted {
					return response.StatusCode, false, &retryableStreamError{err: io.ErrUnexpectedEOF}
				}
				return response.StatusCode, true, nil
			}
			if item.err != nil {
				if !emitted {
					return response.StatusCode, false, &retryableStreamError{err: item.err}
				}
				return response.StatusCode, true, item.err
			}
			if !emitted {
				emitted = true
				stopFirstByteTimer()
			}
			if err := onEvent(item.data); err != nil {
				return response.StatusCode, true, err
			}
			timeout = idleTimeout
		}
	}
}

func (c *Client) request(ctx context.Context, method, url, apiKey string, body []byte) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	request.Header.Set("Content-Type", "application/json")
	if sessionID, _ := ctx.Value(codexSessionIDContextKey{}).(string); sessionID != "" {
		request.Header.Set("Session_id", sessionID)
	}
	if requestID, _ := ctx.Value(requestIDContextKey{}).(string); len(requestID) >= 8 && len(requestID) <= 128 {
		request.Header.Set("X-Request-ID", requestID)
	}
	if sessionID, _ := ctx.Value(answerSessionIDContextKey{}).(string); len(sessionID) >= 8 && len(sessionID) <= 128 {
		request.Header.Set("X-Answer-Session-ID", sessionID)
	}
	if email, _ := ctx.Value(registeredEmailContextKey{}).(string); len(email) >= 3 && len(email) <= 320 && strings.Contains(email, "@") && !strings.ContainsAny(email, "\r\n") {
		request.Header.Set("X-Answer-Registered-Email", email)
	}
	return request, nil
}

func endpoint(baseURL, method string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !strings.HasSuffix(strings.ToLower(base), "/v1") {
		base += "/v1"
	}
	return base + "/" + strings.TrimLeft(method, "/")
}

func relayAPIEndpoint(baseURL, method string) string {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	parsed.Path = "/api/" + strings.TrimLeft(method, "/")
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}
