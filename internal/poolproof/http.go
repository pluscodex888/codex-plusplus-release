package poolproof

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
)

type httpObserver struct {
	base         http.RoundTripper
	binding      Binding
	key, baseURL string
	store        *Store
	record       bool
}

// WrapTransport observes only authenticated generation requests for a supported
// protocol. It preserves every original byte and all Read/Close return values.
func WrapTransport(base http.RoundTripper, binding Binding, key, baseURL string, store *Store) http.RoundTripper {
	if binding.ProviderID == "" || binding.Fingerprint == "" || binding.CredentialID == "" || key == "" {
		return base
	}
	switch binding.Protocol {
	case "openai-chat", "openai-responses", "anthropic", "gemini", "vertex":
	default:
		return base
	}
	if base == nil {
		base = http.DefaultTransport
	}
	if store == nil {
		store = Default
	}
	return &httpObserver{base: base, binding: binding, key: key, baseURL: baseURL, store: store, record: true}
}

// WrapAttemptTransport records only the request-local collector for owned cards.
// It cannot create a channel eligibility proof, even when an owned card succeeds.
func WrapAttemptTransport(base http.RoundTripper, binding Binding, key, baseURL string) http.RoundTripper {
	if binding.CredentialID == "" || key == "" || baseURL == "" {
		return base
	}
	switch binding.Protocol {
	case "openai-chat", "openai-responses", "anthropic", "gemini", "vertex":
	default:
		return base
	}
	if base == nil {
		base = http.DefaultTransport
	}
	return &httpObserver{base: base, binding: binding, key: key, baseURL: baseURL, store: Default}
}

func (t *httpObserver) RoundTrip(request *http.Request) (*http.Response, error) {
	model, protocol := t.requestIdentity(request)
	if model == "" {
		return t.base.RoundTrip(request)
	}
	if err := BeginAttempt(request.Context()); err != nil {
		return nil, err
	}
	sequence := t.store.sequence.Add(1)
	collector := CollectorFromContext(request.Context())
	collector.begin(t.binding, model, sequence)
	var imageResult *ImageValidation
	if protocol == imageGeneration || protocol == imageEdit {
		imageResult = bindImageValidation(request.Context(), protocol, sequence)
	}
	stream := false
	var observedParser *parser
	finish := func(caps []string, complete bool, status int) {
		imageResult.observed(sequence, complete, stream)
		if t.record {
			if complete {
				t.store.finish(t.binding, model, sequence, caps, true)
			} else {
				t.store.RecordFailure(t.binding, model, sequence, status)
			}
		}
		var images []DeliveredImage
		if complete && observedParser != nil {
			images = observedParser.images
		}
		collector.finish(sequence, caps, complete, images...)
	}
	response, err := t.base.RoundTrip(request)
	if err != nil || response == nil || response.StatusCode < 200 || response.StatusCode >= 300 || response.Body == nil {
		status := 0
		if response != nil {
			status = response.StatusCode
		}
		finish(nil, false, status)
		return response, err
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	stream = strings.Contains(contentType, "text/event-stream")
	// Native Codex responses can omit Content-Type. Its explicit Accept
	// contract still identifies SSE; success continues to require original
	// terminal evidence, not merely the requested stream or an HTTP 200.
	if contentType == "" && strings.Contains(strings.ToLower(request.Header.Get("Accept")), "text/event-stream") {
		stream = true
	}
	observedParser = newParser(protocol, stream)
	if imageResult != nil {
		observedParser.imageLimit = imageResult.parser.imageLimit
	}
	response.Body = &observedBody{body: response.Body, ctx: request.Context(), parser: observedParser, finish: finish}
	return response, err
}

func (t *httpObserver) requestIdentity(r *http.Request) (string, string) {
	if r == nil || r.Method != http.MethodPost || r.URL == nil {
		return "", ""
	}
	var basePath string
	if t.baseURL != "" {
		base, err := url.Parse(t.baseURL)
		if err != nil || !strings.EqualFold(base.Host, r.URL.Host) || base.Scheme != r.URL.Scheme || !strings.HasPrefix(r.URL.Path, strings.TrimRight(base.Path, "/")+"/") {
			return "", ""
		}
		basePath = strings.TrimRight(base.EscapedPath(), "/")
	}
	authenticated := r.Header.Get("Authorization") == "Bearer "+t.key || r.Header.Get("x-api-key") == t.key || r.Header.Get("x-goog-api-key") == t.key
	if t.binding.Protocol == "gemini" || t.binding.Protocol == "vertex" {
		authenticated = authenticated || r.URL.Query().Get("key") == t.key
	}
	if !authenticated {
		return "", ""
	}
	protocol := t.binding.Protocol
	validation, _ := r.Context().Value(imageValidationKey{}).(*ImageValidation)
	if validation != nil && t.baseURL != "" && (protocol == "openai-chat" || protocol == "openai-responses") {
		switch r.URL.EscapedPath() {
		case basePath + "/images/generations":
			if validation.parser.protocol == imageGeneration {
				return ImageRequestModel(r), imageGeneration
			}
		case basePath + "/images/edits":
			if validation.parser.protocol == imageEdit {
				return ImageRequestModel(r), imageEdit
			}
		}
	}
	if protocol == "gemini" || protocol == "vertex" {
		path := r.URL.Path
		i := strings.LastIndex(path, "/models/")
		if i < 0 {
			return "", ""
		}
		rest := path[i+len("/models/"):]
		for _, suffix := range []string{":generateContent", ":streamGenerateContent"} {
			if strings.HasSuffix(rest, suffix) {
				return strings.TrimSuffix(rest, suffix), "gemini"
			}
		}
		return "", ""
	}
	path := strings.TrimRight(r.URL.Path, "/")
	switch {
	case protocol == "openai-chat" && strings.HasSuffix(path, "/chat/completions"):
	case protocol == "openai-responses" && strings.HasSuffix(path, "/responses"):
	case protocol == "anthropic" && strings.HasSuffix(path, "/messages"):
	default:
		return "", ""
	}
	// Reading an independent GetBody never consumes or replaces the real request.
	if r.GetBody == nil || r.ContentLength > 2<<20 {
		return "", ""
	}
	body, err := r.GetBody()
	if err != nil {
		return "", ""
	}
	raw, err := io.ReadAll(io.LimitReader(body, (2<<20)+1))
	_ = body.Close()
	if err != nil || len(raw) > 2<<20 {
		return "", ""
	}
	var envelope struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Model == "" || strings.TrimSpace(envelope.Model) != envelope.Model {
		return "", ""
	}
	return envelope.Model, protocol
}

type observedBody struct {
	body   io.ReadCloser
	ctx    context.Context
	mu     sync.Mutex
	parser *parser
	done   bool
	finish func([]string, bool, int)
}

func (b *observedBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.done {
		b.parser.consume(p[:n])
		if err != nil {
			b.done = true
			caps, valid := b.parser.result()
			status := b.parser.failureStatus
			if status == -1 && (b.ctx.Err() != nil || err != io.EOF) {
				status = 0
			}
			b.finish(caps, err == io.EOF && b.ctx.Err() == nil && valid, status)
		}
	}
	return n, err
}

func (b *observedBody) Close() error {
	err := b.body.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.done {
		b.done = true
		b.finish(nil, false, -1)
	}
	return err
}

// Parser buffers are bounded and short-lived. They never enter proof records.
type parser struct {
	imageLimit                   int
	protocol                     string
	stream                       bool
	buffer, event                []byte
	failed, terminal, doneMarker bool
	seen                         map[int]bool
	finished                     map[int]bool
	caps                         map[string]bool
	antStop                      bool
	allowResponseDone            bool
	failureStatus                int
	images                       []DeliveredImage
	seenImageFrames              map[string][32]byte
}

func newParser(protocol string, stream bool) *parser {
	return &parser{protocol: protocol, stream: stream, seen: map[int]bool{}, finished: map[int]bool{}, caps: map[string]bool{}, failureStatus: -1}
}

func (p *parser) consume(chunk []byte) {
	if p.failed {
		return
	}
	p.buffer = append(p.buffer, chunk...)
	limit := 2 << 20
	if p.protocol == imageGeneration || p.protocol == imageEdit {
		limit = maxImageEnvelope
	}
	if len(p.buffer) > limit {
		p.failed = true
		p.buffer = nil
		p.event = nil
		return
	}
	if !p.stream {
		return
	}
	for {
		i := bytes.IndexByte(p.buffer, '\n')
		if i < 0 {
			break
		}
		line := bytes.TrimSuffix(p.buffer[:i], []byte{'\r'})
		if len(line) == 0 {
			if len(p.event) > 0 {
				p.parseEvent(bytes.TrimSuffix(p.event, []byte{'\n'}))
				p.event = nil
			}
		} else if bytes.HasPrefix(line, []byte("data:")) {
			data := bytes.TrimPrefix(line, []byte("data:"))
			data = bytes.TrimPrefix(data, []byte(" "))
			p.event = append(p.event, data...)
			p.event = append(p.event, '\n')
			if len(p.event) > limit {
				p.failed = true
				p.event = nil
				p.buffer = nil
				return
			}
		}
		p.buffer = p.buffer[i+1:]
		if p.failed {
			p.buffer = nil
			p.event = nil
			return
		}
	}
}

func (p *parser) result() ([]string, bool) {
	if p.failed {
		return nil, false
	}
	if p.stream {
		// A partial SSE frame is never silently treated as a complete event.
		if len(bytes.TrimSpace(p.buffer)) > 0 || len(p.event) > 0 {
			return nil, false
		}
	} else {
		p.parseEvent(p.buffer)
		p.buffer = nil
	}
	if p.failed || !p.terminal {
		return nil, false
	}
	if p.protocol == "openai-chat" && p.stream && !p.doneMarker {
		return nil, false
	}
	for choice := range p.seen {
		if !p.finished[choice] {
			return nil, false
		}
	}
	caps := []string{}
	for capability := range p.caps {
		caps = append(caps, capability)
	}
	sort.Strings(caps)
	return caps, len(caps) > 0
}

type nativePart struct {
	Text         string          `json:"text"`
	FunctionCall json.RawMessage `json:"functionCall"`
}
type nativeBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Name string `json:"name"`
	ID   string `json:"id"`
}
type nativeOutput struct {
	Type    string        `json:"type"`
	Status  string        `json:"status"`
	Content []nativeBlock `json:"content"`
}
type nativeChoice struct {
	Index        int    `json:"index"`
	FinishReason string `json:"finish_reason"`
	GeminiFinish string `json:"finishReason"`
	Message      struct {
		Content      json.RawMessage   `json:"content"`
		ToolCalls    []json.RawMessage `json:"tool_calls"`
		FunctionCall json.RawMessage   `json:"function_call"`
	} `json:"message"`
	Delta struct {
		Content   string            `json:"content"`
		ToolCalls []json.RawMessage `json:"tool_calls"`
	} `json:"delta"`
	Content struct {
		Parts []nativePart `json:"parts"`
	} `json:"content"`
}

func (p *parser) parseEvent(raw []byte) {
	if p.protocol == imageGeneration || p.protocol == imageEdit {
		p.parseImage(raw)
		return
	}
	if status := nativeFailureStatus(raw); status != -1 {
		p.failureStatus = status
	}
	if bytes.Equal(raw, []byte("[DONE]")) {
		if p.protocol != "openai-chat" || !p.stream || p.doneMarker {
			p.failed = true
			return
		}
		p.doneMarker = true
		return
	}
	var v struct {
		Type         string          `json:"type"`
		Status       string          `json:"status"`
		Error        json.RawMessage `json:"error"`
		Choices      []nativeChoice  `json:"choices"`
		Candidates   []nativeChoice  `json:"candidates"`
		StopReason   string          `json:"stop_reason"`
		Content      []nativeBlock   `json:"content"`
		ContentBlock nativeBlock     `json:"content_block"`
		Delta        json.RawMessage `json:"delta"`
		Response     *struct {
			Status string          `json:"status"`
			Error  json.RawMessage `json:"error"`
			Output []nativeOutput  `json:"output"`
		} `json:"response"`
		Output []nativeOutput `json:"output"`
		Item   *nativeOutput  `json:"item"`
	}
	if json.Unmarshal(raw, &v) != nil || present(v.Error) || v.Type == "error" || v.Type == "response.failed" || v.Type == "response.incomplete" {
		p.failed = true
		return
	}
	switch p.protocol {
	case "openai-chat":
		if p.doneMarker && len(v.Choices) > 0 {
			p.failed = true
			return
		}
		for _, choice := range v.Choices {
			p.seen[choice.Index] = true
			if choice.FinishReason != "" {
				if choice.FinishReason != "stop" && choice.FinishReason != "tool_calls" && choice.FinishReason != "function_call" {
					p.failed = true
					return
				}
				p.finished[choice.Index] = true
				p.terminal = true
			}
			if choice.Delta.Content != "" || nonemptyText(choice.Message.Content) {
				p.caps["text"] = true
			}
			if len(choice.Delta.ToolCalls) > 0 || len(choice.Message.ToolCalls) > 0 || present(choice.Message.FunctionCall) {
				p.caps["tools"] = true
			}
		}
	case "openai-responses":
		if p.stream {
			if v.Type == "response.output_item.done" && v.Item != nil {
				if v.Item.Status != "" && v.Item.Status != "completed" {
					p.failed = true
					return
				}
				p.responseCaps(*v.Item)
			}
			if v.Type != "response.completed" && !(p.allowResponseDone && v.Type == "response.done") {
				return
			}
			if v.Response == nil || v.Response.Status != "completed" || present(v.Response.Error) {
				p.failed = true
				return
			}
			v.Status = v.Response.Status
			v.Output = v.Response.Output
		}
		if v.Status != "completed" {
			p.failed = true
			return
		}
		p.terminal = true
		for _, output := range v.Output {
			if output.Status != "" && output.Status != "completed" {
				p.failed = true
				return
			}
			p.responseCaps(output)
		}
	case "anthropic":
		if p.stream {
			var delta struct {
				Type       string `json:"type"`
				Text       string `json:"text"`
				StopReason string `json:"stop_reason"`
			}
			if present(v.Delta) && json.Unmarshal(v.Delta, &delta) != nil {
				p.failed = true
				return
			}
			if v.Type == "content_block_delta" && delta.Type == "text_delta" && delta.Text != "" {
				p.caps["text"] = true
			}
			if v.Type == "content_block_start" {
				p.anthropicCaps([]nativeBlock{v.ContentBlock})
			}
			if v.Type == "message_delta" {
				p.antStop = validAnthropicStop(delta.StopReason)
				if !p.antStop {
					p.failed = true
				}
			}
			if v.Type == "message_stop" {
				p.terminal = p.antStop
			}
		} else {
			if v.Type != "message" || !validAnthropicStop(v.StopReason) {
				p.failed = true
				return
			}
			p.anthropicCaps(v.Content)
			p.terminal = true
		}
	case "gemini":
		for _, candidate := range v.Candidates {
			p.seen[candidate.Index] = true
			if candidate.GeminiFinish != "" {
				if candidate.GeminiFinish != "STOP" {
					p.failed = true
					return
				}
				p.finished[candidate.Index] = true
				p.terminal = true
			}
			for _, part := range candidate.Content.Parts {
				if part.Text != "" {
					p.caps["text"] = true
				}
				if present(part.FunctionCall) {
					p.caps["tools"] = true
				}
			}
		}
	default:
		p.failed = true
	}
}

func present(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }
func nonemptyText(raw json.RawMessage) bool {
	var text string
	return json.Unmarshal(raw, &text) == nil && text != ""
}
func validAnthropicStop(reason string) bool {
	return reason == "end_turn" || reason == "tool_use" || reason == "stop_sequence"
}
func (p *parser) anthropicCaps(blocks []nativeBlock) {
	for _, block := range blocks {
		if block.Type == "text" && block.Text != "" {
			p.caps["text"] = true
		}
		if block.Type == "tool_use" && block.ID != "" && block.Name != "" {
			p.caps["tools"] = true
		}
	}
}
func (p *parser) responseCaps(output nativeOutput) {
	if output.Type == "function_call" {
		p.caps["tools"] = true
	}
	for _, content := range output.Content {
		if content.Type == "output_text" && content.Text != "" {
			p.caps["text"] = true
		}
	}
}
