package provider

import (
	"context"
	"fmt"
)

// Message roles
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
)

// ReasoningEffort levels for extended thinking.
type ReasoningEffort string

const (
	ReasoningEffortLow    ReasoningEffort = "low"
	ReasoningEffortMedium ReasoningEffort = "medium"
	ReasoningEffortHigh   ReasoningEffort = "high"
	ReasoningEffortNone   ReasoningEffort = "none"
)

// Finish reasons PAI distinguishes. The chat-completions values are the
// provider's own; FinishReasonIncompleteStream is synthesized when a stream ends
// without its terminal event, because that is not a normal completion.
const (
	FinishReasonStop       = "stop"
	FinishReasonLength     = "length"
	FinishReasonMaxTokens  = "max_tokens"
	FinishReasonAborted    = "aborted"
	FinishReasonFiltered   = "content_filter"
	FinishReasonIncomplete = "incomplete_stream"
)

// Message in a chat conversation.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// Kind is PAI-internal conversation metadata (see core.Kind*): it lets context
	// compaction tell a stale tool observation from the user's own words. The json
	// tag keeps it off the wire — providers only ever see role and content.
	Kind string `json:"-"`
	// Essential mirrors core.Turn.Essential for context edits: elision skips these
	// messages and the transcript marks them for the summarizer. Off the wire.
	Essential bool `json:"-"`
}

// ResponseFormat specifies the expected response format.
// ResponseFormat requests provider-side shaping of the reply. Type is
// "json_object" or "json_schema"; JSONSchema is set only for the latter and is
// ignored by providers that do not support structured outputs.
type ResponseFormat struct {
	Type       string          `json:"type"`
	JSONSchema *JSONSchemaSpec `json:"json_schema,omitempty"`
}

// JSONSchemaSpec is the OpenAI-compatible structured-output descriptor. Strict
// is left off for PAI's protocol: payload must admit arbitrary tool arguments,
// which a strict schema cannot express, so the envelope is constrained and the
// payload stays free-form.
type JSONSchemaSpec struct {
	Name   string `json:"name"`
	Schema any    `json:"schema"`
	Strict bool   `json:"strict,omitempty"`
}

// CompletionParams for chat completion requests.
type CompletionParams struct {
	Model           string          `json:"model"`
	Messages        []Message       `json:"messages"`
	Stream          bool            `json:"stream,omitempty"`
	ReasoningEffort ReasoningEffort `json:"reasoning_effort,omitempty"`
	ResponseFormat  *ResponseFormat `json:"response_format,omitempty"`
	// MaxTokens is an optional cap on generated tokens. Zero omits the field and
	// leaves the provider default in place. The chat transport maps it to
	// max_tokens and the Responses transport to max_output_tokens.
	MaxTokens int `json:"-"`
}

// ChatCompletion for blocking responses.
type ChatCompletion struct {
	ID      string   `json:"id"`
	Choices []Choice `json:"choices"`
	Usage   *Usage   `json:"usage,omitempty"`
}

// Choice in a blocking response.
type Choice struct {
	Index        int        `json:"index"`
	Message      Message    `json:"message"`
	FinishReason string     `json:"finish_reason,omitempty"`
	Reasoning    *Reasoning `json:"reasoning,omitempty"`
}

// ChatCompletionChunk for streaming responses.
type ChatCompletionChunk struct {
	ID      string        `json:"id"`
	Choices []ChunkChoice `json:"choices"`
	Usage   *Usage        `json:"usage,omitempty"`
}

// ChunkChoice in a streaming chunk.
type ChunkChoice struct {
	Index        int        `json:"index"`
	Delta        ChunkDelta `json:"delta"`
	FinishReason string     `json:"finish_reason,omitempty"`
}

// ChunkDelta in a streaming chunk.
type ChunkDelta struct {
	Role      string     `json:"role,omitempty"`
	Content   string     `json:"content,omitempty"`
	Reasoning *Reasoning `json:"reasoning,omitempty"`
}

// Reasoning content from the model.
type Reasoning struct {
	Content string `json:"content"`
}

// Usage token counts. CachedPromptTokens is the part of PromptTokens the provider
// served from its prefix cache, which is how a caller can see whether a stable
// prompt head is actually paying off. It is 0 when the server reports no cache
// accounting at all, so treat 0 as "unknown" rather than as a cache miss.
type Usage struct {
	PromptTokens       int `json:"prompt_tokens"`
	CompletionTokens   int `json:"completion_tokens"`
	TotalTokens        int `json:"total_tokens"`
	ReasoningTokens    int `json:"reasoning_tokens,omitempty"`
	CachedPromptTokens int `json:"cached_tokens,omitempty"`
}

// Total returns the total token count: uses the API-reported TotalTokens if
// non-zero; otherwise falls back to PromptTokens + CompletionTokens.
func (u *Usage) Total() int {
	if u.TotalTokens > 0 {
		return u.TotalTokens
	}
	return u.PromptTokens + u.CompletionTokens
}

// FormatTokens returns a human-readable token count (e.g. "42", "1.2K", "12K", "1.5M").
func FormatTokens(n int) string {
	switch {
	case n >= 1_000_000:
		v := float64(n) / 1_000_000
		if v >= 10 {
			return fmt.Sprintf("%.0fM", v)
		}
		return fmt.Sprintf("%.1fM", v)
	case n >= 10_000:
		return fmt.Sprintf("%.0fK", float64(n)/1000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// Provider is the interface that all LLM providers must implement.
type Provider interface {
	Completion(ctx context.Context, params CompletionParams) (*ChatCompletion, error)
	CompletionStream(ctx context.Context, params CompletionParams) (<-chan ChatCompletionChunk, <-chan error)
}
