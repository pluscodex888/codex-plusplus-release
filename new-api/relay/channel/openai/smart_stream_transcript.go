package openai

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

// chatStreamTranscriptAccumulator collects the provider-neutral Chat
// Completions message while an SSE response is being forwarded.  The client
// sees deltas, but the next provider needs one complete assistant message,
// including reasoning and split tool-call arguments.
type chatStreamTranscriptAccumulator struct {
	choices map[int]*chatStreamTranscriptChoice
	order   []int
}

type chatStreamTranscriptChoice struct {
	role         string
	content      strings.Builder
	reasoning    strings.Builder
	finishReason string
	toolCalls    map[int]dto.ToolCallResponse
	toolOrder    []int
}

func (a *chatStreamTranscriptAccumulator) add(chunk *dto.ChatCompletionsStreamResponse) {
	if a == nil || chunk == nil {
		return
	}
	if a.choices == nil {
		a.choices = make(map[int]*chatStreamTranscriptChoice)
	}
	for _, responseChoice := range chunk.Choices {
		choice := a.choices[responseChoice.Index]
		if choice == nil {
			choice = &chatStreamTranscriptChoice{toolCalls: make(map[int]dto.ToolCallResponse)}
			a.choices[responseChoice.Index] = choice
			a.order = append(a.order, responseChoice.Index)
		}
		if responseChoice.Delta.Role != "" {
			choice.role = responseChoice.Delta.Role
		}
		if responseChoice.Delta.Content != nil {
			choice.content.WriteString(*responseChoice.Delta.Content)
		}
		if responseChoice.Delta.ReasoningContent != nil {
			choice.reasoning.WriteString(*responseChoice.Delta.ReasoningContent)
		}
		if responseChoice.Delta.Reasoning != nil {
			choice.reasoning.WriteString(*responseChoice.Delta.Reasoning)
		}
		for position, call := range responseChoice.Delta.ToolCalls {
			index := position
			if call.Index != nil {
				index = *call.Index
			}
			current, exists := choice.toolCalls[index]
			if !exists {
				choice.toolOrder = append(choice.toolOrder, index)
				current = dto.ToolCallResponse{Index: call.Index}
			}
			if call.ID != "" {
				current.ID = call.ID
			}
			if call.Type != nil {
				current.Type = call.Type
			}
			if len(call.Custom) > 0 {
				current.Custom = append(current.Custom[:0], call.Custom...)
			}
			if call.Function.Name != "" {
				current.Function.Name = call.Function.Name
			}
			current.Function.Arguments += call.Function.Arguments
			if current.Index == nil {
				current.Index = call.Index
			}
			choice.toolCalls[index] = current
		}
		if responseChoice.FinishReason != nil && *responseChoice.FinishReason != "" {
			choice.finishReason = *responseChoice.FinishReason
		}
	}
}

func (a *chatStreamTranscriptAccumulator) hasOutput() bool {
	if a == nil {
		return false
	}
	for _, index := range a.order {
		choice := a.choices[index]
		if choice.content.Len() > 0 || choice.reasoning.Len() > 0 || len(choice.toolCalls) > 0 || choice.finishReason != "" {
			return true
		}
	}
	return false
}

func (a *chatStreamTranscriptAccumulator) body() ([]byte, error) {
	if a == nil {
		return common.Marshal(map[string]any{"choices": []any{}})
	}
	choices := make([]map[string]any, 0, len(a.order))
	for _, index := range a.order {
		choice := a.choices[index]
		role := choice.role
		if role == "" {
			role = "assistant"
		}
		message := map[string]any{
			"role":    role,
			"content": choice.content.String(),
		}
		if choice.reasoning.Len() > 0 {
			message["reasoning_content"] = choice.reasoning.String()
		}
		if len(choice.toolCalls) > 0 {
			calls := make([]dto.ToolCallResponse, 0, len(choice.toolOrder))
			for _, toolIndex := range choice.toolOrder {
				calls = append(calls, choice.toolCalls[toolIndex])
			}
			message["tool_calls"] = calls
		}
		choices = append(choices, map[string]any{
			"index":         index,
			"message":       message,
			"finish_reason": choice.finishReason,
		})
	}
	return common.Marshal(map[string]any{"choices": choices})
}

func responseStatusIsCompleted(response *dto.OpenAIResponsesResponse) bool {
	if response == nil || len(response.Status) == 0 {
		return false
	}
	var status string
	if err := common.Unmarshal(response.Status, &status); err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(status), "completed")
}
