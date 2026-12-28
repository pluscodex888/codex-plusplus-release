package canonical

import (
	"encoding/json"
	"fmt"
	"strings"
)

// WireFormat is the request representation at a provider boundary.
type WireFormat string

const (
	FormatChat      WireFormat = "chat"
	FormatResponses WireFormat = "responses"
)

// Document is the provider-neutral request snapshot used by the fallback
// hierarchy. Native provider state is kept explicit and is never silently
// forwarded to another vendor.
type Document struct {
	Model      string           `json:"model"`
	Turns      []CanonicalTurn  `json:"turns"`
	Tools      []ToolDefinition `json:"tools,omitempty"`
	Generation Generation       `json:"generation,omitempty"`
	Metadata   map[string]any   `json:"metadata,omitempty"`
	Native     *NativeState     `json:"native,omitempty"`
}

type CanonicalTurn struct {
	Role  string `json:"role"`
	Name  string `json:"name,omitempty"`
	Parts []Part `json:"parts"`
}

type PartKind string

const (
	PartText       PartKind = "text"
	PartSummary    PartKind = "summary"
	PartReasoning  PartKind = "reasoning"
	PartImage      PartKind = "image"
	PartFile       PartKind = "file"
	PartToolCall   PartKind = "tool_call"
	PartToolResult PartKind = "tool_result"
)

type Part struct {
	Kind      PartKind `json:"kind"`
	Text      string   `json:"text,omitempty"`
	URL       string   `json:"url,omitempty"`
	Ref       string   `json:"ref,omitempty"`
	Name      string   `json:"name,omitempty"`
	CallID    string   `json:"call_id,omitempty"`
	ToolName  string   `json:"tool_name,omitempty"`
	Namespace string   `json:"namespace,omitempty"`
	Arguments string   `json:"arguments,omitempty"`
	Output    string   `json:"output,omitempty"`
	// Typed Responses tool results must not become text during a chain step.
	OutputContent string `json:"output_content,omitempty"`
}

type ToolDefinition struct {
	Type                 string          `json:"type,omitempty"`
	RawDeclaration       json.RawMessage `json:"raw_declaration,omitempty"`
	Name                 string          `json:"name"`
	Namespace            string          `json:"namespace,omitempty"`
	NamespaceDescription string          `json:"namespace_description,omitempty"`
	Description          string          `json:"description,omitempty"`
	Parameters           map[string]any  `json:"parameters,omitempty"`
}

type Generation struct {
	Temperature         *float64 `json:"temperature,omitempty"`
	TopP                *float64 `json:"top_p,omitempty"`
	MaxOutputTokens     *int     `json:"max_output_tokens,omitempty"`
	MaxTokens           *int     `json:"max_tokens,omitempty"`
	Stream              bool     `json:"stream,omitempty"`
	StreamIncludeUsage  *bool    `json:"stream_include_usage,omitempty"`
	ParallelToolCalls   *bool    `json:"parallel_tool_calls,omitempty"`
	ReasoningEffort     string   `json:"reasoning_effort,omitempty"`
	ReasoningSummary    string   `json:"reasoning_summary,omitempty"`
	ToolChoice          string   `json:"tool_choice,omitempty"`
	ToolChoiceName      string   `json:"tool_choice_name,omitempty"`
	ToolChoiceNamespace string   `json:"tool_choice_namespace,omitempty"`
}

type NativeState struct {
	Provider string         `json:"provider"`
	Fields   map[string]any `json:"fields"`
}

type LossItem struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	Fatal   bool   `json:"fatal"`
}

type LossReport struct {
	Items []LossItem `json:"items,omitempty"`
}

func (r *LossReport) Add(path, code, message string, fatal bool) {
	if r == nil {
		return
	}
	r.Items = append(r.Items, LossItem{Path: path, Code: code, Message: message, Fatal: fatal})
}

func (r LossReport) HasFatal() bool {
	for _, item := range r.Items {
		if item.Fatal {
			return true
		}
	}
	return false
}

func (r LossReport) Error() error {
	if !r.HasFatal() {
		return nil
	}
	parts := make([]string, 0, len(r.Items))
	for _, item := range r.Items {
		if item.Fatal && item.Path != "" {
			parts = append(parts, item.Path)
		}
	}
	if len(parts) == 0 {
		return fmt.Errorf("canonical_context_unavailable")
	}
	return fmt.Errorf("canonical_context_unavailable: %s", strings.Join(parts, ", "))
}

type ProviderProfile struct {
	Name              string
	Format            WireFormat
	SupportsTools     bool
	SupportsImages    bool
	SupportsFiles     bool
	SupportsReasoning bool
}

func ChatProfile(name string) ProviderProfile {
	return ProviderProfile{Name: name, Format: FormatChat, SupportsTools: true, SupportsImages: true, SupportsFiles: true, SupportsReasoning: true}
}

func ResponsesProfile(name string) ProviderProfile {
	return ProviderProfile{Name: name, Format: FormatResponses, SupportsTools: true, SupportsImages: true, SupportsFiles: true, SupportsReasoning: true}
}
