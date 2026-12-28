package auth

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/tidwall/gjson"
)

const poolLeafBufferLimit = 2 << 20

// Match the upstream SSE frame allowance. The smaller bootstrap budget must
// not reject complete image results or the terminal response containing them.
const poolLeafFrameLimit = 50 << 20

type poolLeafOutput struct {
	emit                    func(poolrouting.Output) error
	nativeImages            bool
	fragment, pending       []byte
	bootstrap, terminal     [][]byte
	buffered                int
	terminalBytes           int
	committed, terminalSeen bool
	err                     error
	usage                   *poolrouting.Usage
	usageState              poolLeafUsageAccumulator
}

func (o *poolLeafOutput) push(payload []byte) error {
	if len(bytes.TrimSpace(o.fragment)) == 0 && len(bytes.TrimSpace(payload)) == 0 {
		return nil
	}
	// Executors may emit scanner lines (without LF), complete events, or
	// fragmented wire bytes. Keep their event boundary before billing buffers
	// the stream; the HTTP Responses framer runs only after this layer.
	if len(o.fragment) > 0 && !bytes.HasSuffix(o.fragment, []byte{'\n'}) &&
		bytes.HasPrefix(payload, []byte("data:")) && poolLeafOnlySSEFields(o.fragment) {
		o.fragment = append(o.fragment, '\n')
	}
	if len(payload) > poolLeafFrameLimit-len(o.fragment) {
		return errors.New("pool routing: incomplete output frame exceeds bound")
	}
	o.fragment = append(o.fragment, payload...)
	trimmed := bytes.TrimSpace(o.fragment)
	cut := 0
	if json.Valid(trimmed) {
		cut = len(o.fragment)
	} else {
		if i := bytes.LastIndex(o.fragment, []byte("\n\n")); i >= 0 {
			cut = i + 2
		}
		if i := bytes.LastIndex(o.fragment, []byte("\r\n\r\n")); i >= 0 && i+4 > cut {
			cut = i + 4
		}
		if cut == 0 && poolLeafCompleteSSEData(o.fragment) {
			// Add only the missing wire delimiter, never a terminal marker.
			o.fragment = append(bytes.TrimRight(o.fragment, "\r\n"), '\n', '\n')
			cut = len(o.fragment)
		}
	}
	if cut == 0 {
		return nil
	}
	// Transfer the assembled frame to pending; copy only an incomplete tail.
	// Cap the view so a later append cannot overwrite bytes held for the receipt.
	packet := o.fragment[:cut:cut]
	if cut == len(o.fragment) {
		o.fragment = nil
	} else {
		o.fragment = bytes.Clone(o.fragment[cut:])
	}
	if len(o.pending) > 0 {
		if err := o.flushPending(); err != nil {
			return err
		}
	}
	o.pending = packet
	for _, raw := range poolLeafJSONPackets(packet) {
		o.usageState.observe(raw)
	}
	o.usage = o.usageState.result()
	return nil
}

func poolLeafOnlySSEFields(raw []byte) bool {
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte{'\n'}) {
		if !bytes.HasPrefix(line, []byte("event:")) && !bytes.HasPrefix(line, []byte("id:")) &&
			!bytes.HasPrefix(line, []byte("retry:")) && !bytes.HasPrefix(line, []byte(":")) {
			return false
		}
	}
	return len(bytes.TrimSpace(raw)) > 0
}

func poolLeafCompleteSSEData(raw []byte) bool {
	var data []byte
	joined := false
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte{'\n'}) {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if bytes.HasPrefix(line, []byte("data:")) {
			data = poolLeafAppendSSEData(data, bytes.TrimPrefix(bytes.TrimPrefix(line, []byte("data:")), []byte{' '}), &joined)
		} else if !poolLeafOnlySSEFields(line) {
			return false
		}
	}
	return json.Valid(data) || bytes.Equal(data, []byte("[DONE]"))
}

func (o *poolLeafOutput) flushPending() error {
	packet := o.pending
	o.pending = nil
	terminal, business, eventErr := poolLeafPacketClass(packet, o.nativeImages)
	if eventErr != nil && o.err == nil {
		o.err = eventErr
	}
	if terminal || o.terminalSeen {
		// A packet may contain the final marker together with the first
		// business event (for example a text/tool delta followed by
		// response.completed). The packet is withheld until the receipt is
		// accepted, but the business event still commits this route. Without
		// recording that boundary, a late terminal failure can incorrectly
		// advance to another leaf and replay work the upstream already
		// produced.
		if business {
			o.committed = true
		}
		o.terminalSeen = true
		return o.retain(packet, true)
	}
	if !business {
		return o.retain(packet, false)
	}
	for _, bootstrap := range o.bootstrap {
		if err := o.emit(poolrouting.Output{Data: bootstrap}); err != nil {
			return err
		}
	}
	o.bootstrap = nil
	o.buffered = 0
	o.committed = true
	return o.emit(poolrouting.Output{Data: packet, Committed: true})
}

func (o *poolLeafOutput) retain(packet []byte, terminal bool) error {
	if terminal {
		if len(packet) > poolLeafFrameLimit-o.terminalBytes {
			return errors.New("pool routing: terminal output exceeds bound")
		}
		o.terminalBytes += len(packet)
		o.terminal = append(o.terminal, packet)
	} else {
		if len(packet) > poolLeafBufferLimit-o.buffered {
			return errors.New("pool routing: bootstrap output exceeds bound")
		}
		o.buffered += len(packet)
		o.bootstrap = append(o.bootstrap, packet)
	}
	return nil
}

func (o *poolLeafOutput) finish() [][]byte {
	// Always retain the final packet, even when it also contains business text.
	// The caller sends it only after the receipt has been accepted.
	if len(o.pending) > 0 {
		terminal, business, eventErr := poolLeafPacketClass(o.pending, o.nativeImages)
		o.terminalSeen = o.terminalSeen || terminal
		if eventErr != nil && o.err == nil {
			o.err = eventErr
		}
		if business {
			o.committed = true
		}
		if err := o.retain(o.pending, true); err != nil && o.err == nil {
			o.err = err
		}
		o.pending = nil
	}
	if len(bytes.TrimSpace(o.fragment)) > 0 {
		if o.err == nil {
			o.err = errors.New("pool routing: output ended in an incomplete frame")
		}
		_ = o.retain(o.fragment, true)
		o.fragment = nil
	}
	if !o.terminalSeen && o.err == nil {
		o.err = poolrouting.ErrIncomplete
	}
	final := append(o.bootstrap, o.terminal...)
	o.bootstrap, o.terminal = nil, nil
	o.buffered, o.terminalBytes = 0, 0
	return final
}

// Classify protocol terminals and replay boundaries. Unknown events are
// conservatively business data; observer capability guesses do not gate output.
func poolLeafPacketClass(packet []byte, nativeImages ...bool) (terminal, business bool, eventErr error) {
	packets := poolLeafJSONPackets(packet)
	if len(packets) == 0 {
		return false, len(bytes.TrimSpace(packet)) > 0, nil
	}
	for _, raw := range packets {
		if bytes.Equal(raw, []byte("[DONE]")) {
			terminal = true
			continue
		}
		if !json.Valid(raw) {
			business = true
			continue
		}
		v := gjson.ParseBytes(raw)
		kind := v.Get("type").String()
		if v.Get("error").Exists() && v.Get("error").Type != gjson.Null || kind == "error" || kind == "response.failed" || kind == "response.incomplete" {
			terminal = true
			if eventErr == nil {
				eventErr = &Error{Code: v.Get("error.code").String(), Message: string(raw), HTTPStatus: int(v.Get("error.status").Int())}
			}
			continue
		}
		switch kind {
		case "image_generation.completed", "image_edit.completed":
			// The Images executor releases these frames only after verified upstream EOF.
			if len(nativeImages) != 0 && nativeImages[0] {
				terminal, business = true, true
				continue
			}
		case "response.completed", "response.done", "message_stop":
			terminal = true
			continue
		case "response.created", "response.in_progress", "ping", "keepalive", "message_start":
			continue
		case "response.metadata":
			if poolLeafResponseMetadataOnly(v) {
				continue
			}
		case "response.upstream_event":
			if poolLeafRoleBootstrapOnly(v) {
				continue
			}
		case "message_delta":
			if v.Get("delta.stop_reason").Exists() {
				terminal = true
				continue
			}
		case "response.output_item.added":
			if v.Get("item.type").String() == "message" && len(v.Get("item.content").Array()) == 0 {
				continue
			}
		}
		if choices := v.Get("choices"); choices.IsArray() {
			for _, choice := range choices.Array() {
				if reason := choice.Get("finish_reason"); reason.Exists() && reason.Type != gjson.Null && reason.String() != "" {
					terminal = true
				}
				delta := choice.Get("delta")
				if delta.Get("content").String() != "" || delta.Get("reasoning_content").String() != "" || delta.Get("reasoning").String() != "" || len(delta.Get("tool_calls").Array()) > 0 || delta.Get("function_call").Exists() {
					business = true
				}
			}
			continue
		}
		if candidates := v.Get("candidates"); candidates.IsArray() {
			for _, candidate := range candidates.Array() {
				if candidate.Get("finishReason").String() != "" {
					terminal = true
				}
				if len(candidate.Get("content.parts").Array()) > 0 {
					business = true
				}
			}
			continue
		}
		if kind == "" && v.Get("usage").Exists() {
			continue
		}
		business = true
	}
	return
}

// Responses metadata describes the attempt, not generated output. Keep it
// buffered with bootstrap events so a pre-output error can use the existing
// retry path. Unknown shapes remain committed, as do actual text/tool events.
func poolLeafResponseMetadataOnly(v gjson.Result) bool {
	if !v.IsObject() || !v.Get("metadata").IsObject() {
		return false
	}
	valid := true
	seen := make(map[string]bool, 4)
	v.ForEach(func(key, value gjson.Result) bool {
		name := key.String()
		if seen[name] {
			valid = false
			return false
		}
		seen[name] = true
		switch name {
		case "type":
			valid = value.Type == gjson.String && value.String() == "response.metadata"
		case "response_id":
			valid = value.Type == gjson.String
		case "sequence_number":
			valid = value.Type == gjson.Number && value.Num >= 0 && value.Num == float64(value.Int())
		case "metadata":
			valid = value.IsObject()
		default:
			valid = false
		}
		return valid
	})
	return valid
}

// The Chat-to-Responses adapter retains otherwise untranslated chunks in an
// informational wrapper. An exact assistant-role bootstrap is not generated
// output. Validate both copies conservatively; unknown fields or mismatched
// provenance must still commit. This classification never rewrites wire bytes.
func poolLeafRoleBootstrapOnly(v gjson.Result) bool {
	if !poolLeafOnlyObjectKeys(v, "type", "upstream", "upstream_sse", "sequence_number") ||
		v.Get("type").String() != "response.upstream_event" || v.Get("upstream_sse").Type != gjson.String {
		return false
	}
	if sequence := v.Get("sequence_number"); sequence.Exists() &&
		(sequence.Type != gjson.Number || sequence.Num < 0 || sequence.Num != float64(sequence.Int())) {
		return false
	}
	upstream := v.Get("upstream")
	if !poolLeafOnlyObjectKeys(upstream, "id", "object", "created", "model", "choices", "service_tier", "system_fingerprint") ||
		upstream.Get("id").Type != gjson.String || upstream.Get("object").String() != "chat.completion.chunk" ||
		upstream.Get("model").Type != gjson.String {
		return false
	}
	created := upstream.Get("created")
	if created.Type != gjson.Number || created.Num < 0 || created.Num != float64(created.Int()) {
		return false
	}
	for _, name := range []string{"service_tier", "system_fingerprint"} {
		if value := upstream.Get(name); value.Exists() && value.Type != gjson.String && value.Type != gjson.Null {
			return false
		}
	}
	choices := upstream.Get("choices")
	if !choices.IsArray() || len(choices.Array()) != 1 {
		return false
	}
	choice := choices.Array()[0]
	index, finish := choice.Get("index"), choice.Get("finish_reason")
	if !poolLeafOnlyObjectKeys(choice, "index", "delta", "finish_reason", "logprobs") ||
		index.Type != gjson.Number || index.Num != 0 || !finish.Exists() || finish.Type != gjson.Null {
		return false
	}
	if logprobs := choice.Get("logprobs"); logprobs.Exists() && logprobs.Type != gjson.Null {
		return false
	}
	delta := choice.Get("delta")
	if !poolLeafOnlyObjectKeys(delta, "role") || delta.Get("role").Type != gjson.String || delta.Get("role").String() != "assistant" {
		return false
	}
	original := []byte(v.Get("upstream_sse").String())
	if !json.Valid(bytes.TrimSpace(original)) && !poolLeafCompleteSSEData(original) {
		return false
	}
	packets := poolLeafJSONPackets(append(bytes.Clone(original), '\n', '\n'))
	if len(packets) != 1 {
		return false
	}
	var retained, source bytes.Buffer
	if json.Compact(&retained, []byte(upstream.Raw)) != nil || json.Compact(&source, packets[0]) != nil {
		return false
	}
	return bytes.Equal(retained.Bytes(), source.Bytes())
}

func poolLeafOnlyObjectKeys(v gjson.Result, names ...string) bool {
	if !v.IsObject() {
		return false
	}
	valid := true
	seen := make(map[string]bool, len(names))
	v.ForEach(func(key, _ gjson.Result) bool {
		name := key.String()
		if seen[name] {
			valid = false
			return false
		}
		seen[name] = true
		for _, allowed := range names {
			if name == allowed {
				return true
			}
		}
		valid = false
		return false
	})
	return valid
}

func poolLeafJSONPackets(packet []byte) [][]byte {
	trimmed := bytes.TrimSpace(packet)
	if json.Valid(trimmed) {
		return [][]byte{trimmed}
	}
	out := [][]byte{}
	var event []byte
	joined := false
	for _, line := range bytes.Split(packet, []byte{'\n'}) {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 {
			if len(event) > 0 {
				out = append(out, event)
				event = nil
				joined = false
			}
			continue
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			data := bytes.TrimPrefix(line, []byte("data:"))
			data = bytes.TrimPrefix(data, []byte(" "))
			event = poolLeafAppendSSEData(event, data, &joined)
		}
	}
	return out
}

// A single data line can borrow the immutable frame. Multiline data needs a
// joined copy; never append into the original wire bytes.
func poolLeafAppendSSEData(event, data []byte, joined *bool) []byte {
	if event == nil {
		return data
	}
	if !*joined {
		event = bytes.Clone(event)
		*joined = true
	}
	event = append(event, '\n')
	return append(event, data...)
}

type poolLeafUsageAccumulator struct {
	value                    poolrouting.Usage
	imageBilling             bool
	input, output, anthropic bool
	toolSeen                 map[string]bool
	searchPreview            bool
	imageQuality, imageSize  string
	imageIndexes             map[string]int
}

func (a *poolLeafUsageAccumulator) observe(raw []byte) {
	if !json.Valid(raw) {
		return
	}
	root := gjson.ParseBytes(raw)
	a.observeTools(root)
	node := root.Get("response.usage")
	if !node.IsObject() {
		node = root.Get("usage")
	}
	if !node.IsObject() {
		node = root.Get("message.usage")
	}
	if node.IsObject() {
		if root.Get("type").String() == "message_start" || root.Get("type").String() == "message_delta" || root.Get("type").String() == "message" {
			a.anthropic = true
		}
		set := func(paths []string, target *int64, known *bool) {
			for _, path := range paths {
				v := node.Get(path)
				if v.Type == gjson.Number && v.Int() >= 0 {
					*target = v.Int()
					if known != nil {
						*known = true
					}
					return
				}
			}
		}
		set([]string{"input_tokens", "prompt_tokens"}, &a.value.Input, &a.input)
		set([]string{"output_tokens", "completion_tokens"}, &a.value.Output, &a.output)
		set([]string{"input_tokens_details.cached_tokens", "prompt_tokens_details.cached_tokens", "cache_read_input_tokens", "prompt_cache_hit_tokens"}, &a.value.CacheRead, nil)
		set([]string{"cache_creation_input_tokens", "input_tokens_details.cache_creation_tokens", "prompt_tokens_details.cache_creation_tokens"}, &a.value.CacheWrite, nil)
		return
	}
	node = root.Get("usageMetadata")
	if !node.IsObject() {
		node = root.Get("usage_metadata")
	}
	if !node.IsObject() {
		return
	}
	if v := node.Get("promptTokenCount"); v.Type == gjson.Number && v.Int() >= 0 {
		a.value.Input = v.Int()
		a.input = true
	}
	if v := node.Get("candidatesTokenCount"); v.Type == gjson.Number && v.Int() >= 0 {
		a.value.Output = v.Int()
		a.output = true
		if thought := node.Get("thoughtsTokenCount"); thought.Type == gjson.Number && thought.Int() >= 0 {
			a.value.Output += thought.Int()
		}
	}
	if v := node.Get("cachedContentTokenCount"); v.Type == gjson.Number && v.Int() >= 0 {
		a.value.CacheRead = v.Int()
	}
}

func (a *poolLeafUsageAccumulator) result() *poolrouting.Usage {
	if (!a.input || !a.output) && !(a.imageBilling && len(a.value.Images) > 0) {
		return nil
	}
	value := a.value
	value.Images = append([]poolrouting.ImageUsage(nil), a.value.Images...)
	// Normalize Anthropic's uncached input count to the inclusive input-token
	// convention used by OpenAI billing, while retaining each cache component.
	if a.anthropic {
		value.Input += value.CacheRead + value.CacheWrite
	}
	return &value
}

func poolLeafUsage(payload []byte, previous *poolrouting.Usage, request ...[]byte) *poolrouting.Usage {
	var accumulator poolLeafUsageAccumulator
	if len(request) == 1 {
		accumulator.observeImageRequest(request[0])
	}
	if previous != nil {
		accumulator.value = *previous
		accumulator.input, accumulator.output = true, true
	}
	for _, raw := range poolLeafJSONPackets(payload) {
		accumulator.observe(raw)
	}
	return accumulator.result()
}
