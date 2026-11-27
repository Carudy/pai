package chat

import (
	"context"
	"errors"
	"strings"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/provider"
)

// Ports are the host capabilities chat needs. chat deliberately does not depend
// on any presentation or storage package — only on these ports.
type Ports struct {
	Provider provider.Provider
	Observer core.Observer
	Logger   core.Logger
}

// ---------------------------------------------------------------------------
// Core chat
// ---------------------------------------------------------------------------

// ChatResult is one model reply plus the metadata PAI needs to explain an
// incomplete response. FinishReason is the provider's own value, or a sentinel
// such as provider.FinishReasonIncomplete when the stream ended without one.
type ChatResult struct {
	Content        string
	History        []provider.Message
	Usage          *provider.Usage
	PromptEstimate int
	FinishReason   string
}

// chat sends messages to the LLM and returns the assistant's content as a JSON
// string plus token usage. It requests JSON output (json_object, or a JSON
// Schema when the operator opted in); the caller parses with ParseResponse.
//
// history holds only conversation turns; the role prompt is composed around it
// at send time (see RolePrompt.Messages).
func chat(
	ctx context.Context,
	cfg *config.UserConfig,
	rp *RolePrompt,
	p Ports,
	history []provider.Message,
	stream bool,
) (ChatResult, error) {

	params := provider.CompletionParams{
		Model:           cfg.Model,
		Messages:        rp.Messages(ServedHistory(history, cfg.Context)),
		Stream:          stream,
		ResponseFormat:  responseFormat(rp.actionSet(), cfg.JSONSchema),
		ReasoningEffort: cfg.ReasoningEffort,
		MaxTokens:       cfg.MaxOutputTokens,
	}
	// The estimate travels back with the response so the caller can pair it with the
	// reported prompt size: their ratio is what calibrates later estimates.
	promptEstimate := EstimateTokens(params.Messages)
	var (
		content      string
		usage        *provider.Usage
		finishReason string
		err          error
	)
	showReasoning := cfg.ReasoningEffort != provider.ReasoningEffortNone
	if stream {
		content, usage, finishReason, err = doStream(ctx, p, params, showReasoning)
	} else {
		var resp *provider.ChatCompletion
		resp, err = p.Provider.Completion(ctx, params)
		if err == nil && resp != nil {
			if len(resp.Choices) > 0 {
				finishReason = resp.Choices[0].FinishReason
			}
			if p.Logger != nil && finishReason != "" {
				p.Logger.Debugf("[Provider] finish_reason=%q\n", finishReason)
			}
			content, usage = extractCompletion(resp, showReasoning, p.Observer)
		}
	}
	if err != nil {
		return ChatResult{}, err
	}

	return ChatResult{
		Content:        content,
		History:        append(history, provider.Message{Role: provider.RoleAssistant, Content: content, Kind: core.KindOutput}),
		Usage:          usage,
		PromptEstimate: promptEstimate,
		FinishReason:   finishReason,
	}, nil
}

// extractCompletion unpacks a non-streaming response, streaming any reasoning
// content to the observer, and returns content + usage.
func extractCompletion(resp *provider.ChatCompletion, showReasoning bool, obs core.Observer) (string, *provider.Usage) {
	if len(resp.Choices) == 0 {
		return "", resp.Usage
	}
	choice := resp.Choices[0]
	if showReasoning && choice.Reasoning != nil && choice.Reasoning.Content != "" {
		obs.Reasoning(choice.Reasoning.Content)
	}
	return choice.Message.Content, resp.Usage
}

// Chat sends the conversation and returns the complete result, including the
// provider's finish reason. Callers that only need the text use ChatStr.
func Chat(ctx context.Context, cfg *config.UserConfig, rp *RolePrompt, p Ports, history []provider.Message) (ChatResult, error) {
	return chat(ctx, cfg, rp, p, history, cfg.Streaming)
}

// ChatStr sends the conversation and returns the assistant's raw JSON string, plus the
// estimated token size of the prompt it sent.
func ChatStr(ctx context.Context, cfg *config.UserConfig, rp *RolePrompt, p Ports, history []provider.Message) (string, []provider.Message, *provider.Usage, int, error) {
	result, err := Chat(ctx, cfg, rp, p, history)
	return result.Content, result.History, result.Usage, result.PromptEstimate, err
}

// ---------------------------------------------------------------------------
// Streaming implementation
// ---------------------------------------------------------------------------

// doStream reads streaming chunks, forwards reasoning tokens to the observer,
// collects content tokens, and tracks usage. A stall before anything was rendered
// is retried once: the reader saw nothing, so resending is invisible — the same
// thing they would do by hand after giving up on a silent request.
func doStream(
	ctx context.Context,
	p Ports,
	params provider.CompletionParams,
	showReasoning bool,
) (string, *provider.Usage, string, error) {
	for attempt := 1; ; attempt++ {
		content, usage, finishReason, shown, err := streamOnce(ctx, p, params, showReasoning)
		if err == nil {
			return content, usage, finishReason, nil
		}
		if shown || attempt >= 2 || !errors.Is(err, provider.ErrStalled) || ctx.Err() != nil {
			return "", nil, "", err
		}
		p.Observer.Notice("model stream stalled before any output; retrying once")
	}
}

// streamOnce performs one streaming request. shown reports whether anything was
// rendered to the reader (reasoning is displayed live; content is not), which is
// what makes a retry safe or not.
func streamOnce(
	ctx context.Context,
	p Ports,
	params provider.CompletionParams,
	showReasoning bool,
) (content string, usage *provider.Usage, finishReason string, shown bool, err error) {
	chunkChan, errChan := p.Provider.CompletionStream(ctx, params)

	var fullContent strings.Builder
	for chunk := range chunkChan {
		// Usage typically arrives in the final chunk.
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != "" {
				finishReason = choice.FinishReason
			}
			if showReasoning && choice.Delta.Reasoning != nil && choice.Delta.Reasoning.Content != "" {
				p.Observer.Reasoning(choice.Delta.Reasoning.Content)
				shown = true
			}
			if token := choice.Delta.Content; token != "" {
				fullContent.WriteString(token)
			}
		}
	}

	if err := <-errChan; err != nil {
		return "", nil, "", shown, err
	}
	if p.Logger != nil && finishReason != "" {
		p.Logger.Debugf("[Provider] finish_reason=%q\n", finishReason)
	}
	return fullContent.String(), usage, finishReason, shown, nil
}

// ---------------------------------------------------------------------------
// JSON helpers
// ---------------------------------------------------------------------------

// jsonCandidates returns the brace-balanced top-level {...} spans of content, in
// order. Braces inside JSON strings are ignored (quotes and escapes honoured), so
// prose or a string value like "use {} for maps" can't derail it.
//
// A regexp can't do this: RE2 has no recursion, so it can't match balanced
// braces — greedy swallows everything to the last }, non-greedy truncates the
// nested payload object that our protocol relies on.
//
// An unmatched '{' is usually a truncated response, but it can also be a stray
// brace in prose before the real object. The scan continues in that case (never
// returning the partial span), unless the unmatched text already looks like the
// response itself; otherwise a truncated response could be "recovered" from one
// of its nested objects.
func jsonCandidates(content string) []string {
	var out []string
	for i := 0; i < len(content); {
		if content[i] != '{' {
			i++
			continue
		}
		end, ok := matchingBrace(content, i)
		if !ok {
			if looksLikeResponseStart(content, i) {
				break
			}
			i++
			continue
		}
		out = append(out, content[i:end+1])
		i = end + 1
	}
	return out
}

// looksLikeResponseStart reports whether the object at start looks like the
// agent's response rather than an incidental brace in prose. The response's first
// key is one of the protocol fields; prose after a stray '{' is not. Keeping the
// scan stopped in this case avoids mistaking a truncated response's nested
// object for the answer, while a prose brace followed by a real object still
// lets the scan continue.
func looksLikeResponseStart(content string, start int) bool {
	rest := strings.TrimLeft(content[start:], " \t\r\n")
	if !strings.HasPrefix(rest, "{") {
		return false
	}
	after := strings.TrimLeft(rest[1:], " \t\r\n")
	for _, key := range []string{`"action"`, `"toolname"`, `"payload"`, `"reason"`} {
		if strings.HasPrefix(after, key) {
			return true
		}
	}
	return false
}

// matchingBrace returns the index of the '}' closing the '{' at start, counting
// only braces outside string literals. ok is false when they never balance.
func matchingBrace(s string, start int) (int, bool) {
	depth := 0
	inStr := false
	esc := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

// cutBytes, CompactHistory and the Truncate policy live in context.go.
