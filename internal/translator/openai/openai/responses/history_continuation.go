package responses

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Chat has no message phase. Keep the boundary in the local conversion copy
// until continuation grouping is finished; never turn it into model-visible
// prose. preserveResponsesChatContinuation removes this private field before
// the request leaves the adapter.
func preserveResponsesMessagePhase(message []byte, phase gjson.Result) []byte {
	if phase.Type != gjson.String || phase.String() == "" {
		return message
	}
	message, _ = sjson.SetBytes(message, "_codexpp_responses_phase", phase.String())
	return message
}

const responsesChatTurnContract = "\n\nTool transport contract: In Chat Completions, a response with no tool_calls ends the current turn. Progress text does not schedule another model response. If the authorized task has a next tool action, include that actual tool call in this response, alongside any brief progress text. Give a text-only final answer when the task is complete, when user input is needed, or when a real blocker prevents further authorized work. Preserve completed tool results; never replay completed actions, invent tool results, or continue after cancellation."

func preserveResponsesChatContinuation(body []byte) []byte {
	input := gjson.GetBytes(body, "messages").Array()
	output := make([]json.RawMessage, 0, len(input))
	for _, message := range input {
		// One Responses output separates reasoning, text and function items;
		// Chat represents the text/reasoning and calls as one assistant message.
		// Merge only an immediately adjacent text -> calls pair. A tool result,
		// user/system instruction or explicit final message is a hard boundary.
		if len(output) > 0 && message.Get("role").String() == "assistant" && len(message.Get("tool_calls").Array()) > 0 && !message.Get("content").Exists() {
			previous := gjson.ParseBytes(output[len(output)-1])
			if previous.Get("role").String() == "assistant" && !previous.Get("tool_calls").Exists() && previous.Get("_codexpp_responses_phase").String() != "final_answer" {
				merged, _ := sjson.SetRawBytes(output[len(output)-1], "tool_calls", []byte(message.Get("tool_calls").Raw))
				if reasoning := message.Get("reasoning_content"); reasoning.Exists() {
					merged, _ = sjson.SetBytes(merged, "reasoning_content", previous.Get("reasoning_content").String()+reasoning.String())
				}
				output[len(output)-1] = merged
				continue
			}
		}
		output = append(output, json.RawMessage(message.Raw))
	}
	// Only adapt an existing instruction-bearing Responses agent request with
	// usable tools. Do not force tool_choice or create an internal retry loop.
	if len(output) > 0 && len(gjson.GetBytes(body, "tools").Array()) > 0 && gjson.GetBytes(body, "tool_choice").String() != "none" {
		first := gjson.ParseBytes(output[0])
		if first.Get("role").String() == "system" && first.Get("content").Type == gjson.String && first.Get("content").String() != "" {
			text := first.Get("content").String()
			if !strings.Contains(text, responsesChatTurnContract) {
				output[0], _ = sjson.SetBytes(output[0], "content", text+responsesChatTurnContract)
			}
		}
	}
	for i, message := range output {
		output[i], _ = sjson.DeleteBytes(message, "_codexpp_responses_phase")
	}
	body, _ = sjson.SetBytes(body, "messages", output)
	return body
}
