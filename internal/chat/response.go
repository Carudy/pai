package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/provider"
)

const maxFormatRetries = 3

// ErrTruncatedResponse means the model's output did not contain one complete
// brace-balanced object. The provider's finish reason is what distinguishes a
// token limit from a dropped stream or malformed output; this error only says
// the JSON itself is incomplete.
var ErrTruncatedResponse = errors.New("no complete JSON object in AI response (unbalanced braces, likely truncated)")

// ErrMissingReason is a reply that decoded but carried an empty reason. It is a
// separate error because it is not a JSON problem, the retry can say exactly
// what to add, and a reply that is otherwise valid is worth keeping at the last
// attempt rather than losing the whole run over one field.
var ErrMissingReason = errors.New(`"reason" must not be empty`)

// ErrModelReplyInvalid marks a reply that still could not be parsed into an
// action after the format retries. It is the model's soft failure (not a config
// or transport problem), so a resident service retries it on its own timer.
var ErrModelReplyInvalid = errors.New("model reply was not a usable action")

// ModelReplyError is the exhausted-format-retry failure. Its message keeps the
// historical wording; Is lets callers classify it without parsing the text.
type ModelReplyError struct {
	Attempts int
	Err      error
}

func (e *ModelReplyError) Error() string {
	return fmt.Sprintf("AI failed to produce valid JSON after %d attempts: %v", e.Attempts, e.Err)
}
func (e *ModelReplyError) Unwrap() error { return e.Err }
func (e *ModelReplyError) Is(target error) bool {
	return target == ErrModelReplyInvalid
}

// missingReasonPlaceholder is what a kept reply shows when the model never
// produced a reason. It is visibly not a real reason, so the omission stays
// discoverable instead of looking like the model's own words.
const missingReasonPlaceholder = "(the model gave no reason)"

// logHead returns the first max runes of s, for a bounded debug line.
func logHead(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// logTail returns the last max runes of s, for a bounded debug line. It never
// splits a UTF-8 sequence.
func logTail(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return "…" + string(r[len(r)-max:])
}

// ReplyMeta is the provider metadata for the content being parsed. It is what
// turns "unbalanced braces" into an explainable diagnosis instead of a guess.
type ReplyMeta struct {
	FinishReason string
	Usage        *provider.Usage
}

// isIncompleteFinish reports provider outcomes where the content may be legitimately
// partial. A length limit is the common case; aborted and resource-interrupted
// responses are not normal stops either.
func isIncompleteFinish(reason string) bool {
	switch reason {
	case provider.FinishReasonLength, provider.FinishReasonMaxTokens, "max_output_tokens",
		provider.FinishReasonAborted, provider.FinishReasonFiltered,
		provider.FinishReasonIncomplete, "insufficient_system_resource":
		return true
	}
	return false
}

// finishReasonExplanation names what the provider said, without assuming it was
// a token limit. The distinction matters: a dropped terminal event, a content
// filter, and a short JSON error call for different fixes.
func finishReasonExplanation(reason string) string {
	switch reason {
	case provider.FinishReasonLength, provider.FinishReasonMaxTokens, "max_output_tokens":
		return "the provider hit its output token limit (finish_reason=" + reason + ")"
	case provider.FinishReasonIncomplete:
		return "the provider stream ended without a terminal event"
	case provider.FinishReasonAborted:
		return "the provider aborted generation (finish_reason=aborted)"
	case "insufficient_system_resource":
		return "the provider ran out of inference resources (finish_reason=insufficient_system_resource)"
	case provider.FinishReasonFiltered:
		return "the provider filtered the output (finish_reason=content_filter)"
	case provider.FinishReasonStop:
		return "the provider reported a normal stop, so the model emitted incomplete JSON"
	case "":
		return "the provider reported no finish_reason"
	default:
		return "the provider stopped for finish_reason=" + reason
	}
}

func incompleteNotice(meta ReplyMeta, attempt int, content string) string {
	tokens := ""
	if meta.Usage != nil && meta.Usage.CompletionTokens > 0 {
		tokens = fmt.Sprintf(", %d output tokens", meta.Usage.CompletionTokens)
		if meta.Usage.ReasoningTokens > 0 {
			tokens += fmt.Sprintf(" (%d reasoning)", meta.Usage.ReasoningTokens)
		}
	}
	notice := fmt.Sprintf("Model response was incomplete (%s; %d bytes%s); omitted it and retrying (%d/%d)",
		finishReasonExplanation(meta.FinishReason), len(content), tokens, attempt, maxFormatRetries)
	if tail := logTail(content, 240); tail != "" {
		notice += "; tail: " + fmt.Sprintf("%q", tail)
	}
	return notice
}

// ToolCallSpec is one call in a batch: the same three fields a single tool reply
// carries, grouped so one reply can describe several calls without nesting an
// object that repeats "action".
type ToolCallSpec struct {
	ToolName string          `json:"toolname"`
	Payload  json.RawMessage `json:"payload"`
	Reason   string          `json:"reason,omitempty"`
}

// Response is one agent response: a single JSON object with an action, a payload,
// and a short reason.
type Response struct {
	Action ActionType `json:"action"`
	// ToolName names the tool to run, for the "tool" action. It sits at the top
	// level beside "payload" rather than nested inside it: "tool" was the only
	// multi-level shape, and models miscounted its braces.
	ToolName string          `json:"toolname,omitempty"`
	Payload  json.RawMessage `json:"payload"`
	Reason   string          `json:"reason"`
	// Calls is the batch form of the tool action: several independent calls in one
	// reply, executed in order. It is a field of the same single object rather than
	// a stream of objects, because "one reply, one JSON object" is what keeps the
	// contract checkable — and a batch is one decision to act, not several.
	Calls []ToolCallSpec `json:"calls,omitempty"`
}

// ToolCalls returns the calls this response asks for: the batch when it names one,
// otherwise the single call. An empty result means the response is not a tool
// action, or names no call at all.
//
// A call that carries no reason of its own inherits the reply's. The reply's reason
// is what the model was required to give, and it describes the decision to act —
// which for a batch is the decision all the calls belong to. Leaving them empty put
// `[TOOL 💬]` lines with no text under the second and third call of a batch, in the
// terminal and in the web card, for 54% of one session's batched calls.
func (r *Response) ToolCalls() []ToolCallSpec {
	calls := r.Calls
	if len(calls) == 0 {
		if r.ToolName == "" {
			return nil
		}
		calls = []ToolCallSpec{{ToolName: r.ToolName, Payload: r.Payload, Reason: r.Reason}}
	}
	out := make([]ToolCallSpec, len(calls))
	for i, c := range calls {
		if strings.TrimSpace(c.Reason) == "" {
			c.Reason = r.Reason
		}
		out[i] = c
	}
	return out
}

// GetPayload decodes the JSON-encoded payload string into a plain Go string.
func (r *Response) GetPayload() string {
	var s string
	if err := json.Unmarshal(r.Payload, &s); err == nil {
		return strings.TrimRight(strings.TrimSpace(s), "\n")
	}

	var v any
	if err := json.Unmarshal(r.Payload, &v); err != nil {
		return strings.TrimRight(string(r.Payload), "\n")
	}

	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return strings.TrimRight(string(r.Payload), "\n")
	}

	return string(b)
}

// Validate checks the response conforms to the chat schema.
func (r *Response) Validate() error {
	return r.ValidateFor(ChatActions())
}

// ValidateFor checks the response against a mode's action set. Parsing accepts
// every known action so a service reply is not mistaken for junk; this is the
// capability boundary that rejects an action the current mode does not allow.
func (r *Response) ValidateFor(actions ActionSet) error {
	set := actions.orChat()
	if !set.Has(r.Action) {
		valid := set.Enum()
		if r.Action == "" {
			return fmt.Errorf(`missing "action" field; must be one of: %s`, valid)
		}
		if isKnownAction(r.Action) {
			return fmt.Errorf(`action %q is not available in this mode; must be one of: %s`, r.Action, valid)
		}
		return fmt.Errorf(`invalid action %q; must be one of: %s`, r.Action, valid)
	}
	// A tool batch has no payload of its own — the calls carry theirs — so the
	// generic payload requirement applies to every other shape.
	batch := r.Action == ActionTool && len(r.Calls) > 0
	p := strings.TrimSpace(string(r.Payload))
	if !batch && (p == "" || p == "null" || p == `""`) {
		return fmt.Errorf(`"payload" must not be empty for action %q`, r.Action)
	}

	// "tool" must name the tool to run: either one call at the top level, or a
	// batch that names each call. A batch is capped so one reply cannot become an
	// unattended script; the caller's limit is applied in ValidateLimitFor.
	if r.Action == ActionTool {
		calls := r.ToolCalls()
		if len(calls) == 0 {
			return fmt.Errorf(`"tool" needs a top-level "toolname", a batch in "calls", e.g. %s`, ToolExample())
		}
		if len(r.Calls) > 0 {
			if r.ToolName != "" {
				return fmt.Errorf(`"tool" takes either "toolname" or "calls", not both`)
			}
			for i, call := range calls {
				if strings.TrimSpace(call.ToolName) == "" {
					return fmt.Errorf(`calls[%d] needs a "toolname"`, i)
				}
				if p := strings.TrimSpace(string(call.Payload)); p == "" || p == "null" {
					return fmt.Errorf(`calls[%d] (%s) needs a "payload"`, i, call.ToolName)
				}
			}
		}
	}

	// Every reply must say why. The schema marks reason required, but a model
	// behind json_object (or one ignoring the schema) drops it: 5.5% of single
	// tool calls in one install had no reason at all and rendered as a card with
	// no explanation. Empty is rejected so the format-retry path asks for it,
	// rather than the reader discovering the omission later.
	if strings.TrimSpace(r.Reason) == "" {
		return fmt.Errorf("%w; explain why you chose this action", ErrMissingReason)
	}

	return nil
}

// ValidateLimitFor is ValidateFor with the configured batch ceiling. It is a
// separate method so validation stays a pure function of the response for every
// caller that has no configuration to hand.
func (r *Response) ValidateLimitFor(actions ActionSet, maxCalls int) error {
	if err := r.ValidateFor(actions); err != nil {
		return err
	}
	if maxCalls > 0 && len(r.Calls) > maxCalls {
		return fmt.Errorf(`"calls" has %d entries; at most %d per reply (tool.max_tool_calls)`, len(r.Calls), maxCalls)
	}
	return nil
}

// repairJSONControls escapes raw control characters inside JSON string
// literals. Models routinely write a literal newline or tab inside a prose
// payload; that is invalid JSON, but it is unambiguous and preserving the text
// is better than retrying the whole request. Outside strings nothing changes.
func repairJSONControls(s string) (string, bool) {
	var b strings.Builder
	b.Grow(len(s))
	inStr, esc, changed := false, false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !inStr {
			b.WriteByte(c)
			if c == '"' {
				inStr = true
			}
			continue
		}
		if esc {
			b.WriteByte(c)
			esc = false
			continue
		}
		switch c {
		case '\\':
			b.WriteByte(c)
			esc = true
		case '"':
			b.WriteByte(c)
			inStr = false
		default:
			if c >= 0x20 {
				b.WriteByte(c)
				continue
			}
			changed = true
			switch c {
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			case '\b':
				b.WriteString(`\b`)
			case '\f':
				b.WriteString(`\f`)
			default:
				fmt.Fprintf(&b, `\u%04x`, c)
			}
		}
	}
	return b.String(), changed
}

// jsonPunctuation is the full-width punctuation a model writing Chinese may
// use where JSON syntax expects ASCII. It is applied only outside string
// literals, so Chinese text inside a payload is never rewritten.
var jsonPunctuation = []struct{ old, new string }{
	{"\uFF0C", ","},  // ，
	{"\uFF1A", ":"},  // ：
	{"\u3000", " "},  // ideographic space
	{"\u201C", "\""}, // “
	{"\u201D", "\""}, // ”
	{"\uFF5B", "{"},  // ｛
	{"\uFF5D", "}"},  // ｝
	{"\uFF3B", "["},  // ［
	{"\uFF3D", "]"},  // ］
}

// repairJSONPunctuation replaces full-width syntax punctuation with its ASCII
// equivalent outside JSON strings. A model writing in Chinese routinely uses
// ，or ： between members; the intent is unambiguous, and retrying the whole
// request is wasteful when a byte-level substitution fixes it.
func repairJSONPunctuation(s string) (string, bool) {
	var b strings.Builder
	b.Grow(len(s))
	inStr, esc, changed := false, false, false
	for i := 0; i < len(s); {
		c := s[i]
		if inStr {
			b.WriteByte(c)
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			i++
			continue
		}
		if c == '"' {
			inStr = true
			b.WriteByte(c)
			i++
			continue
		}
		replaced := false
		for _, pair := range jsonPunctuation {
			if !strings.HasPrefix(s[i:], pair.old) {
				continue
			}
			b.WriteString(pair.new)
			if pair.new == "\"" {
				// A curly quote opens or closes the string it just became.
				inStr = pair.old == "\u201C"
			}
			i += len(pair.old)
			changed, replaced = true, true
			break
		}
		if replaced {
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String(), changed
}

// salvageObject recovers the complete members that precede a syntax error.
// Models sometimes finish a key:value pair and then continue in prose inside
// the object (often Chinese). The action and payload are already complete at
// that point, so cutting at the offending byte and closing the delimiters keeps
// the answer instead of spending a model call on a retry. The cut is refused
// inside a string: that is truncation, not trailing prose.
func salvageObject(c string) (string, bool) {
	var probe any
	err := json.Unmarshal([]byte(c), &probe)
	var syn *json.SyntaxError
	if !errors.As(err, &syn) || syn.Offset <= 1 || int(syn.Offset) > len(c) {
		return "", false
	}
	prefix := strings.TrimRight(c[:int(syn.Offset)-1], " \t\r\n")
	if prefix == "" {
		return "", false
	}
	if strings.HasSuffix(prefix, ",") {
		prefix = strings.TrimRight(strings.TrimSuffix(prefix, ","), " \t\r\n")
	}
	closers, ok := closingDelimiters(prefix)
	if !ok || closers == "" {
		return "", false
	}
	return prefix + closers, true
}

// closingDelimiters scans a truncated prefix and returns the braces needed to
// close it. ok is false when the prefix is already mismatched or ends inside an
// unterminated string, which a salvage must never paper over.
func closingDelimiters(prefix string) (string, bool) {
	var stack []byte
	inStr, esc := false, false
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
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
		case '{', '[':
			stack = append(stack, c)
		case '}', ']':
			if len(stack) == 0 {
				return "", false
			}
			open := stack[len(stack)-1]
			if (c == '}' && open != '{') || (c == ']' && open != '[') {
				return "", false
			}
			stack = stack[:len(stack)-1]
		}
	}
	if inStr {
		return "", false
	}
	var b strings.Builder
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == '{' {
			b.WriteByte('}')
		} else {
			b.WriteByte(']')
		}
	}
	return b.String(), true
}

// ParseResponse extracts and decodes the agent response from raw model output.
//
// Models wrap the object in prose or emit stray braces, so we scan for
// brace-balanced candidates and take the first that is a *recognized* action;
// failing that, the first that decodes at all — field-level complaints stay with
// Validate, which is where the retry loop expects them. Repairs are narrow and
// only accepted when the result decodes: escaping raw control characters in a
// payload, normalizing full-width punctuation outside strings, and cutting
// trailing prose that was written inside the object after a complete member.
func ParseResponse(content string) (*Response, error) {
	resp, _, err := parseResponse(content)
	return resp, err
}

// parseResponse is ParseResponse with the repair it applied. An empty repair
// means the object decoded as written; the retry loop logs a non-empty one so a
// recurring model mistake is visible instead of silently masked.
func parseResponse(content string) (*Response, string, error) {
	candidates := jsonCandidates(content)
	if len(candidates) == 0 {
		return nil, "", fmt.Errorf("%w (%d bytes)", ErrTruncatedResponse, len(content))
	}

	var (
		fallback *Response
		lastErr  error
	)
	for _, c := range candidates {
		resp, repair, err := decodeCandidate(c)
		if err != nil {
			lastErr = err
			continue
		}
		if isKnownAction(resp.Action) {
			return resp, repair, nil
		}
		if fallback == nil {
			fallback = resp
			lastErr = nil
		}
	}
	if fallback != nil {
		return fallback, "", nil
	}
	return nil, "", fmt.Errorf("failed to parse agent JSON: %w\nraw: %s", lastErr, candidates[0])
}

// decodeCandidate decodes one extracted object, trying repairs in increasing
// order of risk. Each attempt starts from an empty Response so a partial decode
// cannot leak a field into the repaired one.
func decodeCandidate(c string) (*Response, string, error) {
	var resp Response
	origErr := json.Unmarshal([]byte(c), &resp)
	if origErr == nil {
		return &resp, "", nil
	}
	if fixed, changed := repairJSONControls(c); changed {
		resp = Response{}
		if err := json.Unmarshal([]byte(fixed), &resp); err == nil {
			return &resp, "escaped raw control characters", nil
		}
	}
	if fixed, changed := repairJSONPunctuation(c); changed {
		resp = Response{}
		if err := json.Unmarshal([]byte(fixed), &resp); err == nil {
			return &resp, "normalized full-width punctuation", nil
		}
	}
	if fixed, ok := salvageObject(c); ok {
		resp = Response{}
		if err := json.Unmarshal([]byte(fixed), &resp); err == nil {
			return &resp, "cut prose written inside the object", nil
		}
	}
	return nil, "", origErr
}

// ParseResponseWithRetry parses and validates a Response from the AI's output.
// On failure it feeds a descriptive correction message back to the AI and
// retries up to maxFormatRetries times before giving up.
func ParseResponseWithRetry(
	ctx context.Context,
	cfg *config.UserConfig,
	rp *RolePrompt,
	p Ports,
	content string,
	history []provider.Message,
) (*Response, []provider.Message, error) {
	return ParseResponseWithRetryMeta(ctx, cfg, rp, p, content, ReplyMeta{}, history)
}

// ParseResponseWithRetryMeta is ParseResponseWithRetry with the provider's finish
// reason and usage. Those fields are the difference between reporting the real
// cause of an incomplete response and guessing at a token limit.
func ParseResponseWithRetryMeta(
	ctx context.Context,
	cfg *config.UserConfig,
	rp *RolePrompt,
	p Ports,
	content string,
	meta ReplyMeta,
	history []provider.Message,
) (*Response, []provider.Message, error) {
	var (
		resp   *Response
		repair string
		err    error
	)
	for attempt := 0; attempt < maxFormatRetries; attempt++ {
		resp, repair, err = parseResponse(content)
		if err == nil {
			err = resp.ValidateLimitFor(rp.actionSet(), cfg.MaxToolCallsFor())
		}
		if err == nil {
			if repair != "" && p.Logger != nil {
				p.Logger.Debugf("[Format Repair] recovered the response: %s\n", repair)
			}
			return resp, history, nil
		}

		truncated := errors.Is(err, ErrTruncatedResponse) || isIncompleteFinish(meta.FinishReason)
		if p.Logger != nil {
			completion, reasoning := 0, 0
			if meta.Usage != nil {
				completion, reasoning = meta.Usage.CompletionTokens, meta.Usage.ReasoningTokens
			}
			p.Logger.Debugf("[Format Error attempt %d/%d] bytes=%d finish_reason=%q completion_tokens=%d reasoning_tokens=%d truncated=%v: %v\n",
				attempt+1, maxFormatRetries, len(content), meta.FinishReason, completion, reasoning, truncated, err)
			p.Logger.Debugf("[Format Error head]: %s\n", logHead(content, 400))
			p.Logger.Debugf("[Format Error tail]: %s\n", logTail(content, 400))
		}

		if attempt == maxFormatRetries-1 {
			// The last attempt failed. A reply that is valid except for its reason is
			// kept with a visible placeholder rather than throwing away the run: the
			// card still says what happened and the omission stays in the transcript.
			if resp != nil && errors.Is(err, ErrMissingReason) {
				resp.Reason = missingReasonPlaceholder
				p.Observer.Notice("the reply was accepted without a reason; its card shows a placeholder")
				return resp, history, nil
			}
			break
		}
		if truncated {
			// A cut-off response is large and cannot be completed by editing it. Sending
			// it back makes the retry prompt bigger and slower, and invites the model to
			// continue the truncated text. Replace it with a short marker instead of
			// dropping it, so the conversation keeps alternating user/assistant turns.
			// The stored transcript never had this turn: recording happens only after
			// parsing succeeds.
			if n := len(history); n > 0 && history[n-1].Role == provider.RoleAssistant {
				if p.Logger != nil {
					p.Logger.Debugf("[Format Retry] omitting incomplete assistant turn (%d bytes)\n", len(history[n-1].Content))
				}
				history[n-1].Content = "[previous response was incomplete and omitted]"
			}
			p.Observer.Notice(incompleteNotice(meta, attempt+1, content))
		} else {
			p.Observer.Notice(fmt.Sprintf("Response format error, retrying (%d/%d): %v", attempt+1, maxFormatRetries, err))
		}
		feedback := formatRetryMessage(attempt, err, truncated, meta, rp.actionSet())
		if p.Logger != nil {
			// The correction is what the model is told next; logging it makes a run
			// of format failures diagnosable from the host log alone.
			p.Logger.Debugf("[Format Feedback %d/%d]:\n%s\n", attempt+1, maxFormatRetries, feedback)
		}
		history = append(history, provider.Message{Role: provider.RoleUser, Content: feedback})

		retryStart := time.Now()
		result, err := Chat(ctx, cfg, rp, p, history)
		content, history, meta.FinishReason, meta.Usage = result.Content, result.History, result.FinishReason, result.Usage
		if p.Logger != nil {
			p.Logger.Debugf("[Format Retry %d] request took %s\n", attempt+1, time.Since(retryStart))
		}
		if err != nil {
			return nil, history, err
		}
		if p.Logger != nil {
			p.Logger.Debugf("[AI Retry Output]:\n%s\n", content)
		}
	}
	return nil, history, &ModelReplyError{Attempts: maxFormatRetries, Err: err}
}

// formatRetryMessage is the correction fed back after a reply failed parsing or
// validation. It names the failure precisely — an empty reason is not a JSON
// error — shows the shape that satisfies it, and escalates on the last retry,
// where the wording is the only lever left before the run ends with an error.
func formatRetryMessage(attempt int, err error, truncated bool, meta ReplyMeta, actions ActionSet) string {
	var b strings.Builder
	if attempt >= maxFormatRetries-2 {
		fmt.Fprintf(&b, "[system] FINAL ATTEMPT (%d/%d): one more invalid reply ends this run with an error.\n",
			attempt+2, maxFormatRetries)
	} else {
		fmt.Fprintf(&b, "[system] Retry %d/%d.\n", attempt+2, maxFormatRetries)
	}
	switch {
	case truncated:
		fmt.Fprintf(&b, "Your previous response was incomplete (%s). Do not repeat the truncated text; keep this reply short — one small complete JSON object. If a file or report is too large, split it into several smaller write/edit calls.\n",
			finishReasonExplanation(meta.FinishReason))
	case errors.Is(err, ErrMissingReason):
		b.WriteString("Your previous reply was valid JSON but its \"reason\" was empty. EVERY reply (tool, done, ask, terminate, inform, yield) must carry a non-empty top-level \"reason\" string saying why you chose the action.\n")
		b.WriteString(`Example: {"action":"done","payload":"Deployed.","reason":"task complete"}` + "\n")
	case isJSONSyntax(err):
		fmt.Fprintf(&b, "Your previous response was not valid JSON: %v\nWrite exactly ONE balanced JSON object: no prose before, after, or between its fields, no code fences, and no raw line breaks inside strings (use \\n).\n", err)
	default:
		fmt.Fprintf(&b, "Your previous reply did not pass validation: %v\n", err)
	}
	b.WriteString("A tool action looks like:\n")
	b.WriteString(ToolExample())
	b.WriteString("\nThe other actions take a string payload: {\"action\":\"done\",\"payload\":\"<string>\",\"reason\":\"<why>\"}. Valid actions here: ")
	b.WriteString(actions.orChat().Enum())
	if attempt >= maxFormatRetries-2 {
		b.WriteString("\n")
		b.WriteString(finalAttemptExample(err))
	}
	return b.String()
}

// finalAttemptExample is the last correction's worked example: the wrong form
// beside the right one, plus the framing rules that most often break a reply
// (prose around or inside the object). Only the final attempt pays for it.
func finalAttemptExample(err error) string {
	if errors.Is(err, ErrMissingReason) {
		return `Wrong: {"action":"done","payload":"ok","reason":""}
Right: {"action":"done","payload":"ok","reason":"the task is complete"}
Every action — tool, done, ask, terminate, inform, yield — needs that non-empty "reason".`
	}
	return `Wrong: Here is my reply:\n{"action":"done"}\nHope this helps.
Right: {"action":"done","payload":"Finished the task.","reason":"the work is complete"}
A tool call looks like: {"action":"tool","toolname":"execute","payload":"ls -la","reason":"list the working directory"}
Output only the single JSON object: no text before or after it, no code fences, and no sentence inside it after the last field.`
}

// isJSONSyntax reports whether err is the decoder rejecting the text itself,
// as opposed to a decoded object failing validation.
func isJSONSyntax(err error) bool {
	var syntax *json.SyntaxError
	var mismatch *json.UnmarshalTypeError
	return errors.As(err, &syntax) || errors.As(err, &mismatch)
}
