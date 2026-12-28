package responsescompat

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// PrepareImageGenerationForProtocol translates only a selected image turn. The
// provider receives the user's image prompt and image options, never the chat
// history, tool catalog, account metadata, or system prompt.
func PrepareImageGenerationForProtocol(body []byte, upstreamModel, protocol string) ([]byte, error) {
	if protocol == "openai-response" || protocol == "codex" {
		return PrepareImageGeneration(body, upstreamModel)
	}
	if protocol != "claude" && protocol != "openai" {
		return nil, fmt.Errorf("unsupported image request protocol %q", protocol)
	}
	if err := validateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, err
	}
	root := gjson.ParseBytes(body)
	for key, value := range root.Map() {
		switch key {
		case "model", "messages", "tools", "tool_choice", "stream":
		// Text sampling and tool parallelism have no effect on a forced,
		// image-only turn. Local user and billing metadata stay at the gateway.
		case "max_tokens", "max_completion_tokens", "temperature", "top_p", "top_k", "parallel_tool_calls", "metadata", "user", "service_tier":
		case "system":
			if value.Type != gjson.Null && value.Raw != `""` && value.Raw != "[]" {
				return nil, fmt.Errorf("the Images API cannot apply conversation-level system instructions")
			}
		case "stream_options":
			if !value.IsObject() || len(value.Map()) != 1 || !value.Get("include_usage").IsBool() {
				return nil, fmt.Errorf("unsupported image stream options")
			}
		case "n":
			if value.Type != gjson.Number || value.Raw != "1" {
				return nil, fmt.Errorf("the Images API cannot preserve multiple chat choices")
			}
		default:
			return nil, fmt.Errorf("the Images API cannot preserve %s option %q", protocol, key)
		}
	}
	input, err := imageMessagesPrompt(root.Get("messages"), "text")
	if err != nil {
		return nil, err
	}
	tools := root.Get("tools")
	choice := root.Get("tool_choice")
	projection := map[string]any{"input": input, "tools": json.RawMessage(tools.Raw), "tool_choice": json.RawMessage(choice.Raw)}
	if protocol == "claude" && choice.IsObject() && (choice.Get("type").Str == "tool" || choice.Get("type").Str == "any") {
		if !tools.IsArray() {
			return nil, fmt.Errorf("Claude tool choices require a tool list")
		}
		items := tools.Array()
		name := choice.Get("name").Str
		selected := -1
		matches := 0
		for i, tool := range items {
			if choice.Get("type").Str == "any" && len(items) == 1 || choice.Get("type").Str == "tool" && name != "" && tool.Get("name").Str == name {
				matches++
				if tool.Get("type").Str == "image_generation" {
					selected = i
				}
			}
		}
		if selected < 0 || matches != 1 {
			return nil, fmt.Errorf("Claude tool choice must uniquely select builtin image generation")
		}
		selectedTool := items[selected].Map()
		delete(selectedTool, "name")
		params := make(map[string]json.RawMessage, len(selectedTool))
		for key, value := range selectedTool {
			params[key] = json.RawMessage(value.Raw)
		}
		projection["tools"] = []map[string]json.RawMessage{params}
		projection["tool_choice"] = "required"
	}
	canonical, err := json.Marshal(projection)
	if err != nil {
		return nil, fmt.Errorf("incomplete image tool controls: %w", err)
	}
	physical, err := PrepareImageGeneration(canonical, upstreamModel)
	if err == nil && protocol == "openai" && root.Get("n").Exists() {
		// Top-level n was validated as exactly one above. Propagate the
		// client's explicit one-result budget to the physical Images call.
		physical, err = sjson.SetBytes(physical, "n", 1)
	}
	return physical, err
}

// Repeated copies of an identical user prompt can occur on retry. Only the
// explicit current prompt is sent. A distinct earlier turn may be referenced
// by the current user and cannot be disclosed or dropped implicitly.
func imageMessagesPrompt(messages gjson.Result, partType string) (string, error) {
	items := messages.Array()
	if !messages.IsArray() || len(items) == 0 || items[len(items)-1].Get("role").Str != "user" {
		return "", fmt.Errorf("image generation requires a current user prompt")
	}
	var previous []string
	for i, message := range items {
		role := message.Get("role").Str
		if !message.IsObject() || len(message.Map()) != 2 || (role != "user" && role != "assistant" && role != "system" && role != "developer") {
			return "", fmt.Errorf("image generation cannot preserve additional message fields")
		}
		content := message.Get("content")
		var txt string
		switch {
		case content.Type == gjson.String:
			txt = content.Str
		case content.IsArray():
			var parts []string
			for _, part := range content.Array() {
				if part.Get("type").Str != partType || part.Get("text").Type != gjson.String || len(part.Map()) != 2 {
					return "", fmt.Errorf("image generation requires text input and cannot edit attached media")
				}
				parts = append(parts, part.Get("text").Str)
			}
			txt = strings.Join(parts, "\n")
		default:
			return "", fmt.Errorf("image generation requires text input")
		}
		if i == len(items)-1 {
			for _, earlier := range previous {
				if earlier != txt {
					return "", fmt.Errorf("a separate image prompt is required for a conversation with earlier context")
				}
			}
			return txt, nil
		}
		if strings.TrimSpace(txt) != "" {
			if role != "user" {
				return "", fmt.Errorf("the Images API cannot preserve earlier conversation instructions or replies")
			}
			previous = append(previous, txt)
		}
	}
	return "", fmt.Errorf("missing image prompt")
}

// PrepareImageGeneration projects an explicit, self-contained generation turn
// onto the configured Images API. Only the caller selects the physical model.
func PrepareImageGeneration(body []byte, upstreamModel string) ([]byte, error) {
	if err := validateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, fmt.Errorf("invalid image generation request: %w", err)
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() || strings.TrimSpace(upstreamModel) == "" {
		return nil, fmt.Errorf("image generation requires a request object and a configured model")
	}
	for key, value := range root.Map() {
		switch key {
		case "input", "tools", "tool_choice", "model", "stream", "parallel_tool_calls", "user":
		case "instructions", "previous_response_id":
			if value.Type != gjson.Null && (value.Type != gjson.String || value.Str != "") {
				return nil, fmt.Errorf("Images API cannot preserve Responses %s", key)
			}
		case "store":
			if value.Type != gjson.False {
				return nil, fmt.Errorf("Images API cannot store a Responses conversation")
			}
		case "metadata":
			if value.Type != gjson.Null && (!value.IsObject() || len(value.Map()) != 0) {
				return nil, fmt.Errorf("Images API cannot retain Responses metadata")
			}
		case "include":
			if value.Type != gjson.Null && (!value.IsArray() || len(value.Array()) != 0) {
				return nil, fmt.Errorf("Images API cannot return additional Responses fields")
			}
		default:
			return nil, fmt.Errorf("Images API cannot preserve Responses option %q", key)
		}
	}
	tools := root.Get("tools")
	var selected gjson.Result
	for _, tool := range tools.Array() {
		if tool.Get("type").String() == "image_generation" {
			if selected.Exists() {
				return nil, fmt.Errorf("multiple image_generation definitions are ambiguous")
			}
			selected = tool
		}
	}
	choice := root.Get("tool_choice")
	forced := choice.IsObject() && len(choice.Map()) == 1 && choice.Get("type").String() == "image_generation"
	onlyRequired := choice.Type == gjson.String && choice.Str == "required" && len(tools.Array()) == 1
	if !tools.IsArray() || !selected.Exists() || (!forced && !onlyRequired) {
		return nil, fmt.Errorf("Images API requires an explicitly selected image_generation tool")
	}
	prompt, err := imageGenerationPrompt(root.Get("input"))
	if err != nil {
		return nil, err
	}
	out := map[string]any{"model": upstreamModel, "prompt": prompt}
	if user := root.Get("user"); user.Exists() {
		if user.Type != gjson.String {
			return nil, fmt.Errorf("invalid image generation user")
		}
		out["user"] = user.Str
	}
	for key, value := range selected.Map() {
		switch key {
		case "type":
		case "action":
			if value.Str != "generate" && value.Str != "auto" {
				return nil, fmt.Errorf("Images generation cannot perform tool action %q", value.String())
			}
		case "model":
			if value.Str != upstreamModel && !(value.Str == "gpt-image-2" && upstreamModel == "gpt-image-2-4k") {
				return nil, fmt.Errorf("requested image tool model is unavailable on the configured route")
			}
		case "output_format":
			if value.Str != "png" && value.Str != "jpeg" {
				return nil, fmt.Errorf("unsupported image output_format %q", value.String())
			}
			out[key] = value.Str
		case "size", "quality", "background", "moderation":
			if value.Type != gjson.String {
				return nil, fmt.Errorf("invalid image tool option %q", key)
			}
			out[key] = value.Str
		case "output_compression":
			if value.Type != gjson.Number {
				return nil, fmt.Errorf("invalid image tool option %q", key)
			}
			out[key] = json.RawMessage(value.Raw)
		case "partial_images":
			if value.Type != gjson.Number || value.Raw != "0" {
				return nil, fmt.Errorf("partial image generation is unavailable on this route")
			}
		default:
			return nil, fmt.Errorf("Images API cannot preserve image tool option %q", key)
		}
	}
	return json.Marshal(out)
}

func imageGenerationPrompt(input gjson.Result) (string, error) {
	if input.IsArray() {
		items := input.Array()
		if len(items) != 1 || items[0].Get("role").String() != "user" {
			return "", fmt.Errorf("Images API requires one user message without previous turns")
		}
		msg := items[0]
		if typ := msg.Get("type"); typ.Exists() && typ.String() != "message" {
			return "", fmt.Errorf("unsupported image generation input item")
		}
		input = msg.Get("content")
		if input.IsArray() {
			parts := input.Array()
			if len(parts) != 1 || parts[0].Get("type").String() != "input_text" {
				return "", fmt.Errorf("Images generation requires one text prompt; multipart or image editing requires another endpoint")
			}
			input = parts[0].Get("text")
		}
	}
	if input.Type != gjson.String || strings.TrimSpace(input.Str) == "" {
		return "", fmt.Errorf("image generation requires a nonempty text prompt")
	}
	return input.Str, nil
}

// CompleteImageGeneration creates a Responses result only from actual images.
// IDs derive from the response identity and output position, so repeated SSE
// appearances of an item carry the same ID for callback and billing consumers.
func CompleteImageGeneration(imageBody []byte, publicModel, responseID string, createdAt int64) ([]byte, error) {
	if ValidateImageProjectionJSON(imageBody) != nil || !strings.HasPrefix(responseID, "resp_") || len(responseID) <= len("resp_") || publicModel == "" {
		return nil, fmt.Errorf("missing image response identity or invalid upstream JSON")
	}
	root := gjson.ParseBytes(imageBody)
	if failure := root.Get("error"); failure.Exists() && failure.Type != gjson.Null {
		return nil, fmt.Errorf("image upstream returned an error: %s", failure.Get("message").String())
	}
	data := root.Get("data")
	if !data.IsArray() || len(data.Array()) == 0 {
		return nil, fmt.Errorf("image upstream returned no images")
	}
	output := make([]map[string]any, 0, len(data.Array()))
	for i, item := range data.Array() {
		encoded := item.Get("b64_json")
		format, size, err := ReturnedImageFormat(encoded.Str)
		if err != nil {
			return nil, fmt.Errorf("upstream image %d: %w", i, err)
		}
		key := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", responseID, i)))
		out := map[string]any{"id": fmt.Sprintf("ig_%x", key[:16]), "type": "image_generation_call",
			"status": "completed", "result": encoded.Str, "output_format": format, "size": size}
		for _, key := range []string{"quality", "background", "revised_prompt"} {
			value := item.Get(key)
			if !value.Exists() && key != "revised_prompt" {
				value = root.Get(key)
			}
			if value.Type == gjson.String && value.Str != "" {
				out[key] = value.Str
			}
		}
		output = append(output, out)
	}
	if upstreamTime := root.Get("created"); upstreamTime.Type == gjson.Number && upstreamTime.Int() > 0 {
		createdAt = upstreamTime.Int()
	}
	response := map[string]any{"id": responseID, "object": "response", "created_at": createdAt,
		"model": publicModel, "status": "completed", "output": output}
	if usage := root.Get("usage"); usage.IsObject() {
		response["usage"] = json.RawMessage(usage.Raw)
	}
	return json.Marshal(response)
}

// CompleteImageMessage wraps the actual pixels in ordinary Messages text
// blocks. Image blocks are an input type in that protocol.
func CompleteImageMessage(completed []byte) ([]byte, error) {
	if !json.Valid(completed) {
		return nil, fmt.Errorf("invalid completed image response")
	}
	r := gjson.ParseBytes(completed)
	items := r.Get("output")
	if r.Get("status").Str != "completed" || r.Get("model").Str == "" || !strings.HasPrefix(r.Get("id").Str, "resp_") || !items.IsArray() || len(items.Array()) == 0 {
		return nil, fmt.Errorf("incomplete image response")
	}
	blocks := make([]map[string]string, 0, len(items.Array()))
	for _, item := range items.Array() {
		format := item.Get("output_format").Str
		if item.Get("type").Str != "image_generation_call" || item.Get("status").Str != "completed" ||
			(format != "png" && format != "jpeg") || item.Get("result").Str == "" {
			return nil, fmt.Errorf("image result is incomplete")
		}
		// CompleteImageGeneration has already decoded these exact bytes.
		blocks = append(blocks, map[string]string{"type": "text", "text": "data:image/" + format + ";base64," + item.Get("result").Str})
	}
	msg := map[string]any{"id": "msg_" + strings.TrimPrefix(r.Get("id").Str, "resp_"), "type": "message", "role": "assistant",
		"model": r.Get("model").Str, "content": blocks, "stop_reason": "end_turn", "stop_sequence": nil}
	usage := map[string]json.RawMessage{}
	for _, name := range []string{"input_tokens", "output_tokens"} {
		if value := r.Get("usage." + name); value.Type == gjson.Number {
			usage[name] = json.RawMessage(value.Raw)
		}
	}
	if len(usage) != 0 {
		msg["usage"] = usage
	}
	return json.Marshal(msg)
}

// ImageMessageEvents emits Messages JSON payloads in wire order. Data URI
// text is sent in bounded deltas to avoid oversized individual SSE events.
func ImageMessageEvents(message []byte) ([][]byte, error) {
	var start map[string]json.RawMessage
	root := gjson.ParseBytes(message)
	items := root.Get("content")
	if json.Unmarshal(message, &start) != nil || root.Get("type").Str != "message" || root.Get("stop_reason").Str != "end_turn" || !items.IsArray() || len(items.Array()) == 0 {
		return nil, fmt.Errorf("invalid terminal image message")
	}
	start["content"] = json.RawMessage("[]")
	start["stop_reason"] = json.RawMessage("null")
	// Token totals remain cumulative. Output usage belongs to the closing
	// event, after every block has been delivered to the client.
	delete(start, "usage")
	if input := root.Get("usage.input_tokens"); input.Type == gjson.Number {
		start["usage"] = json.RawMessage(`{"input_tokens":` + input.Raw + `}`)
	}
	var events [][]byte
	appendEvent := func(e map[string]any) error {
		raw, err := json.Marshal(e)
		if err == nil {
			events = append(events, raw)
		}
		return err
	}
	if err := appendEvent(map[string]any{"type": "message_start", "message": start}); err != nil {
		return nil, err
	}
	for i, item := range items.Array() {
		s := item.Get("text").Str
		if item.Get("type").Str != "text" || !(strings.HasPrefix(s, "data:image/png;base64,") || strings.HasPrefix(s, "data:image/jpeg;base64,")) {
			return nil, fmt.Errorf("invalid image message content")
		}
		_ = appendEvent(map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]string{"type": "text", "text": ""}})
		for len(s) > 0 {
			end := min(len(s), 64*1024)
			_ = appendEvent(map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]string{"type": "text_delta", "text": s[:end]}})
			s = s[end:]
		}
		_ = appendEvent(map[string]any{"type": "content_block_stop", "index": i})
	}
	delta := map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}}
	if value := root.Get("usage.output_tokens"); value.Type == gjson.Number {
		delta["usage"] = map[string]json.RawMessage{"output_tokens": json.RawMessage(value.Raw)}
	}
	if err := appendEvent(delta); err != nil {
		return nil, err
	}
	_ = appendEvent(map[string]any{"type": "message_stop"})
	return events, nil
}

// ValidateImageProjectionJSON checks that both delivery and billing see one unambiguous JSON value.
func ValidateImageProjectionJSON(body []byte) error { return validateImageProjectionJSON(body) }

// ReturnedImageFormat validates the upstream base64 and complete pixels and
// returns the actual format and dimensions for delivery and usage accounting.
func ReturnedImageFormat(encoded string) (string, string, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return "", "", fmt.Errorf("missing or invalid b64_json")
	}
	conf, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "png" && format != "jpeg") || conf.Width <= 0 || conf.Height <= 0 {
		return "", "", fmt.Errorf("unrecognized or invalid image data")
	}
	// A small compressed file may claim a huge raster. Bound allocation before
	// validating the complete pixels, while allowing the provider's 4K output.
	if int64(conf.Width) > (32<<20)/int64(conf.Height) {
		return "", "", fmt.Errorf("image dimensions exceed the decoding limit")
	}
	if _, _, err = image.Decode(bytes.NewReader(raw)); err != nil {
		return "", "", fmt.Errorf("incomplete or invalid image pixels")
	}
	return format, fmt.Sprintf("%dx%d", conf.Width, conf.Height), nil
}

// ImageGenerationEvents returns JSON data payloads in Responses event order.
// The caller writes the SSE framing. No partial image or token usage is inferred.
func ImageGenerationEvents(completed []byte) ([][]byte, error) {
	var response map[string]json.RawMessage
	if json.Unmarshal(completed, &response) != nil || gjson.GetBytes(completed, "status").Str != "completed" {
		return nil, fmt.Errorf("invalid completed image response")
	}
	items := gjson.GetBytes(completed, "output")
	if !items.IsArray() || len(items.Array()) == 0 {
		return nil, fmt.Errorf("missing completed image output")
	}
	response["status"] = json.RawMessage(`"in_progress"`)
	response["output"] = json.RawMessage("[]")
	delete(response, "usage")
	events := []map[string]any{{"type": "response.created", "response": response}, {"type": "response.in_progress", "response": response}}
	for i, item := range items.Array() {
		id := item.Get("id").Str
		if id == "" || item.Get("type").Str != "image_generation_call" || item.Get("status").Str != "completed" || item.Get("result").Str == "" {
			return nil, fmt.Errorf("invalid completed image item")
		}
		added := map[string]any{"id": id, "type": "image_generation_call", "status": "in_progress", "result": nil}
		events = append(events,
			map[string]any{"type": "response.output_item.added", "output_index": i, "item": added},
			map[string]any{"type": "response.image_generation_call.completed", "output_index": i, "item_id": id},
			map[string]any{"type": "response.output_item.done", "output_index": i, "item": json.RawMessage(item.Raw)})
	}
	events = append(events, map[string]any{"type": "response.completed", "response": json.RawMessage(completed)})
	encoded := make([][]byte, 0, len(events))
	for i, event := range events {
		event["sequence_number"] = i
		line, err := json.Marshal(event)
		if err != nil {
			return nil, err
		}
		encoded = append(encoded, line)
	}
	return encoded, nil
}
