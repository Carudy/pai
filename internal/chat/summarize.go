package chat

import (
	"context"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/provider"
)

// This file is the second compression layer: when the conversation outgrows a
// token budget, the oldest span is summarized by the model into a single message
// and the recent turns are kept verbatim. It is separate from CompactHistory
// (context.go), which deterministically elides old observations and always runs.

// ShouldSummarize reports whether the last prompt exceeded the budget. A zero
// budget disables summarization, so it is opt-in (it costs an extra model call).
func ShouldSummarize(c config.ContextConfig, promptTokens int) bool {
	return c.SummarizeAfterTokens > 0 && promptTokens >= c.SummarizeAfterTokens
}

// SplitForSummary divides history into the span to summarize and the recent
// messages to keep, keeping the last keepTurns user turns verbatim (a whole turn,
// not a message count, so a long single turn is not truncated mid-task). An empty
// span means there is nothing old enough.
func SplitForSummary(history []provider.Message, keepTurns int) (span, recent []provider.Message) {
	return SplitForSummaryBudget(history, keepTurns, 0)
}

// SplitForSummaryBudget is SplitForSummary with a size floor on the verbatim tail:
// recent is at least minTokens where the history allows it, so a compaction caused
// by one huge turn does not take the context its successors are working from. The
// loop passes the budget of the window it means to keep; a caller that only has
// turn counts passes zero and gets turn-based splitting exactly as before.
func SplitForSummaryBudget(history []provider.Message, keepTurns, minTokens int) (span, recent []provider.Message) {
	cut := keepFromBudget(history, keepTurns, minTokens)
	if cut <= 0 {
		return nil, history
	}
	return history[:cut], history[cut:]
}

// EstimateTokens is a rough size for a message list, used when the provider has not
// reported real usage (on resume, the panel before a first call, or a stream without
// usage) and to gate the replay-time edits.
//
// Tokens are not bytes, and the difference matters most for exactly the text PAI
// handles: prose runs about four bytes per token, while CJK text and dense code are
// closer to two. Counting ASCII at four bytes and every other byte at two keeps the
// number near the truth for mixed text, and it errs high for accented Latin — the
// safe direction for a budget, which then compacts or elides slightly early rather
// than after the window is gone.
func EstimateTokens(msgs []provider.Message) int {
	total := 0
	for _, m := range msgs {
		total += estimateText(m.Content)
	}
	return total
}

// estimateText is EstimateTokens for one string: ASCII at four bytes per token,
// everything else at two (so a three-byte CJK character counts as 1.5).
func estimateText(s string) int {
	ascii := 0
	for i := 0; i < len(s); i++ {
		if s[i] < utf8.RuneSelf {
			ascii++
		}
	}
	wide := len(s) - ascii
	return (ascii+3)/4 + (wide+1)/2
}

// ScaleTokens converts an estimate into the provider's accounting, using the factor a
// session recorded from its last request (1 when it has none). Every place that
// compares an estimate against a budget stated in real tokens goes through this.
func ScaleTokens(estimate int, scale float64) int {
	if scale <= 0 || scale == 1 {
		return estimate
	}
	return int(math.Round(float64(estimate) * scale))
}

// summaryHeader introduces a checkpoint. It is deliberately short and constant:
// the body below it is the summary, and every reader (the loop, conn, the web)
// keys on this exact line to separate the two.
const summaryHeader = "[conversation summary so far]"

// SummaryDirectives are the user's own words that a summarized span no longer
// carries but a later turn needs: the instructions it was given and the decisions
// it accepted. They are kept verbatim, outside the model-written prose, so a terse
// summary cannot quietly paraphrase away what the user actually asked for.
type SummaryDirectives struct {
	Requests  []string // user instructions and answers from the span
	Decisions []string // the model's short reason when the user accepted its action
}

// Empty reports whether there is nothing to seed. An empty set leaves the
// checkpoint exactly as the model wrote it.
func (d SummaryDirectives) Empty() bool { return len(d.Requests) == 0 && len(d.Decisions) == 0 }

// seedLabel renders one directive group under its label. Oldest first: a later
// instruction that replaced an earlier one stays later, which is how the model
// reads a change of mind.
func seedLabel(label string, lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(label)
	b.WriteString(":\n")
	for _, line := range lines {
		b.WriteString("- ")
		// A request can be several lines (a pasted error, a numbered list). Keep
		// them under the same bullet so the entry stays one instruction instead of
		// looking like several, and so it reads back as one.
		b.WriteString(strings.ReplaceAll(strings.TrimSpace(line), "\n", "\n  "))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// endsTurn reports whether an action ends the model's turn, which is what makes
// its reason a decision the user saw and went along with, rather than narration
// of a step still in progress.
func endsTurn(a ActionType) bool {
	switch a {
	case ActionDone, ActionTerminate, ActionAsk, ActionInform:
		return true
	}
	return false
}

// maxSeedBytes bounds one seeded directive line: a short instruction is carried
// whole while a pasted megabyte is not, because the point is the instruction.
const maxSeedBytes = 2000

// SeedDirectives collects the user's words for a checkpoint from the summarized
// span: every user instruction and answer, and the model's reason when the user
// accepted its action — an acceptance is a decision the conversation cannot
// otherwise recover. Mail is excluded: a peer's message is data, not the reader's
// instruction. An over-long line is cut rather than dropped.
func SeedDirectives(span []provider.Message) SummaryDirectives {
	var d SummaryDirectives
	for _, m := range span {
		// A checkpoint being folded into a newer one already carries the words of
		// the turns before it: carry them forward verbatim, or a second compaction
		// would drop the first one's user requests and leave only the model's
		// paraphrase of them.
		if m.Kind == core.KindSummary {
			prior := seededDirectives(m.Content)
			d.Requests = append(d.Requests, prior.Requests...)
			d.Decisions = append(d.Decisions, prior.Decisions...)
			continue
		}
		line := ""
		switch m.Kind {
		case core.KindInput, core.KindUserAnswer:
			line = m.Content
		case core.KindOutput:
			// Only the action that ENDED the model's turn is a decision: it is what the
			// user read and responded to. A step's tool narration ("read the fallback
			// path") is progress, not a decision — seeding those would bury three real
			// decisions under a hundred lines of "now I will look at X".
			if resp, err := ParseResponse(m.Content); err == nil && endsTurn(resp.Action) {
				line = resp.Reason
			}
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(line) > maxSeedBytes {
			line = cutBytes(line, maxSeedBytes) + " …"
		}
		if m.Kind == core.KindOutput {
			d.Decisions = append(d.Decisions, line)
		} else {
			d.Requests = append(d.Requests, line)
		}
	}
	return d
}

// seededDirectives reads the directives a prior checkpoint already carries, so a
// later compaction can carry them forward instead of re-deriving only the new
// span. It recognizes the exact labels SummaryMessage writes; anything else is
// ignored, which is what keeps an older or hand-written summary intact.
func seededDirectives(content string) SummaryDirectives {
	var d SummaryDirectives
	section := ""
	for _, line := range strings.Split(content, "\n") {
		switch {
		case strings.HasPrefix(line, "USER REQUESTS"):
			section = "requests"
			continue
		case strings.HasPrefix(line, "ACCEPTED DECISIONS"):
			section = "decisions"
			continue
		case strings.HasPrefix(line, "[conversation summary so far]") || line == "":
			section = ""
			continue
		}
		if section == "" {
			continue
		}
		// A continuation line is indented under its bullet. Joining it back to the
		// entry it belongs to keeps a multi-line instruction whole across a second
		// compaction instead of splitting it into a list of sentences.
		if strings.HasPrefix(line, "  ") {
			if entry := d.last(section); entry != "" || d.has(section) {
				d.setLast(section, entry+"\n"+strings.TrimSpace(line))
			}
			continue
		}
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		d.add(section, strings.TrimPrefix(line, "- "))
	}
	return d
}

// add appends one entry to the named group, which is how the reader and the
// forwarder agree on where an entry belongs.
func (d *SummaryDirectives) add(section, entry string) {
	if section == "requests" {
		d.Requests = append(d.Requests, entry)
		return
	}
	d.Decisions = append(d.Decisions, entry)
}

func (d *SummaryDirectives) list(section string) []string {
	if section == "requests" {
		return d.Requests
	}
	return d.Decisions
}

func (d *SummaryDirectives) has(section string) bool { return len(d.list(section)) > 0 }

func (d *SummaryDirectives) last(section string) string {
	l := d.list(section)
	if len(l) == 0 {
		return ""
	}
	return l[len(l)-1]
}

func (d *SummaryDirectives) setLast(section, value string) {
	if section == "requests" {
		d.Requests[len(d.Requests)-1] = value
		return
	}
	if len(d.Decisions) > 0 {
		d.Decisions[len(d.Decisions)-1] = value
	}
}

// SummaryArchive points at the verbatim copy of a summarized span kept on disk.
//
// A summary is lossy by construction, and the turns it stands in for are exactly
// the ones a later step may turn out to need in full. The archive makes the
// compression reversible without costing the model a single token: the checkpoint
// names the file, and the conversation can be reopened when a detail matters.
type SummaryArchive struct {
	Path  string // absolute path of the archived transcript
	Turns int    // how many user turns it holds
	Bytes int    // its size, so the reader knows what it is asking for
}

// SummaryCheckpoint is everything a compaction checkpoint carries.
type SummaryCheckpoint struct {
	Summary    string
	Directives SummaryDirectives
	// Archive is nil when nothing was written, which is the case for an
	// ephemeral or read-only session.
	Archive *SummaryArchive
}

// Message renders the checkpoint. The seeded directives sit before the model's
// prose — the user's instructions are ground truth, and a summary that contradicts
// them is the summary that is wrong — and the archive reference sits after it,
// last, because it is a pointer for a later step rather than part of the note.
func (c SummaryCheckpoint) Message() provider.Message {
	var b strings.Builder
	b.WriteString(summaryHeader)
	b.WriteString("\n")
	if requests := seedLabel("USER REQUESTS (verbatim, oldest first)", c.Directives.Requests); requests != "" {
		b.WriteString(requests)
		b.WriteString("\n\n")
	}
	if decisions := seedLabel("ACCEPTED DECISIONS (the model's own reason, kept because the user accepted it)", c.Directives.Decisions); decisions != "" {
		b.WriteString(decisions)
		b.WriteString("\n\n")
	}
	b.WriteString(strings.TrimSpace(c.Summary))
	if a := c.Archive; a != nil && a.Path != "" {
		b.WriteString("\n\nARCHIVE: the turns this note stands in for were kept verbatim at ")
		b.WriteString(a.Path)
		b.WriteString(fmt.Sprintf(" (%d turn(s), %d bytes). If a detail here is missing or too compressed to act on, read that file instead of guessing or re-running work.", a.Turns, a.Bytes))
	}
	return provider.Message{Role: provider.RoleSystem, Kind: core.KindSummary, Content: b.String()}
}

// SummaryMessage is the checkpoint without an archive, for callers that only have
// the note and the seeded words.
func SummaryMessage(summary string, d SummaryDirectives) provider.Message {
	return SummaryCheckpoint{Summary: summary, Directives: d}.Message()
}

// summarySystemPrompt is the instruction for the summarizer call. The span it
// receives is the older part of a conversation whose most recent turns are kept
// verbatim, so the result is background for a continuing conversation rather than
// a statement of the latest state — and it is weighted by recency, so an old task
// is never presented as the current one. It deliberately does not ask for the
// environment facts the role prompt already carries (OS, shell, user, date,
// working directory): repeating them would spend tokens and could contradict a
// session whose working directory changed since.
const summarySystemPrompt = `You are writing a HANDOFF NOTE for another agent that will continue this work.
The messages you receive are the older part of the conversation. The most recent
exchanges are kept verbatim elsewhere and are NOT part of your input; the new agent
reads those directly. Write the background it lacks, not a retelling of the latest
state it already has.

The input is chronological and its END matters far more than its start:
- The task in flight at the end of the span is the current one: say exactly what it
  is and exactly how far it got.
- Finished or abandoned work is history: one line each, and only where later work
  still leans on it.
- If direction changed, or a goal was dropped, say so plainly. Never present a dead
  or finished goal as the current one.

Your top priority is the knowledge a successor cannot re-derive cheaply: the user's
constraints, the decisions already made and why, the identifiers (paths, hosts,
versions, commands, error text), and what has been verified versus what is still a
guess. A later agent can re-run a command; it cannot re-read a decision that was
never written down.

Messages marked ESSENTIAL (the transcript says "[ESSENTIAL — preserve this content in
full]") were flagged by the user. Carry their facts, numbers and wording across
completely; when space is tight, drop something non-essential first.

Answer with these labels, in this order, omitting a label only when the span truly
has nothing for it:
GOAL: what the user ultimately wants, in one or two sentences.
CURRENT: the task in flight at the end of the span, and its state: done, partial,
  blocked, or waiting on the user.
DECISIONS: choices already made and the reason for each - architecture, approach,
  tradeoffs accepted, alternatives rejected. Compress the justification to a clause,
  but never drop the fact that a choice was made.
STATE: identifiers a later turn cannot guess - file paths, remote hosts, hostnames,
  versions, exact command lines, error messages, config keys, branch names. Keep
  each verbatim; never paraphrase an identifier. This machine's OS, shell, user,
  date and working directory are given elsewhere, so do not restate them, and say
  nothing about the session environment that could go stale.
CONSTRAINTS: what the user required, forbade, or cared about, in their own terms:
  naming, style, scope, and things they explicitly rejected.
PROBLEMS: errors hit and how they were fixed, plus anything diagnosed but not yet
  fixed. Include the exact error text for an unresolved one.
OPEN: what is unfinished, unverified, or waiting on the user.
EARLIER: one line per finished task, most recent first; omit any that no longer
  matter.

The USER REQUESTS list and the accepted-decision lines are copied verbatim from the
conversation: do not repeat them, refer to them and add what they omit.

Write in the language of the most recent user turns, even when the span is in
another language, and keep identifiers exactly as they appear whatever their
language.
Be dense: short bullets, no nesting, no pleasantries, no pasted command output
beyond a few decisive lines. Report only what the span says, never invent details,
and fall well short of the size of the input. Plain text only: no JSON, no code
fences, no preamble.`

// Summarize asks the model to compress a transcript. It deliberately does not
// stream, does not request reasoning, and does not ask for JSON: this is a
// mechanical task where that machinery only adds cost and latency.
func Summarize(ctx context.Context, cfg *config.UserConfig, p Ports, span []provider.Message) (string, SummaryDirectives, error) {
	directives := SeedDirectives(span)
	params := provider.CompletionParams{
		Model: cfg.Model,
		Messages: []provider.Message{
			{Role: provider.RoleSystem, Content: summarySystemPrompt},
			{Role: provider.RoleUser, Content: summaryRequest(span)},
		},
		ReasoningEffort: provider.ReasoningEffortNone,
	}

	resp, err := p.Provider.Completion(ctx, params)
	if err != nil {
		return "", SummaryDirectives{}, fmt.Errorf("summarize: %w", err)
	}
	if resp == nil || len(resp.Choices) == 0 {
		return "", SummaryDirectives{}, fmt.Errorf("summarize: empty response")
	}
	out := strings.TrimSpace(resp.Choices[0].Message.Content)
	if out == "" {
		return "", SummaryDirectives{}, fmt.Errorf("summarize: empty summary")
	}

	// One continuation, and only for a length cut: the alternative is a checkpoint
	// that stops mid-sentence, which reads as a complete answer to the next model.
	// The span is resent, so the continuation is grounded in the same input rather
	// than invented from the partial note alone.
	if isLengthFinish(resp.Choices[0].FinishReason) {
		contParams := provider.CompletionParams{
			Model: cfg.Model,
			Messages: []provider.Message{
				{Role: provider.RoleSystem, Content: summarySystemPrompt},
				{Role: provider.RoleUser, Content: summaryRequest(span)},
				{Role: provider.RoleAssistant, Content: out},
				{Role: provider.RoleUser, Content: "Your note was cut off. Continue it from exactly where it stopped, using the same input. Do not repeat any part already written."},
			},
			ReasoningEffort: provider.ReasoningEffortNone,
		}
		if cont, err := p.Provider.Completion(ctx, contParams); err == nil && cont != nil && len(cont.Choices) > 0 {
			if tail := strings.TrimSpace(cont.Choices[0].Message.Content); tail != "" {
				out += "\n" + tail
			}
		}
	}
	return out, directives, nil
}

// isLengthFinish reports the provider outcomes that mean "the answer was cut at
// the output limit" rather than "the model finished".
func isLengthFinish(reason string) bool {
	switch reason {
	case provider.FinishReasonLength, provider.FinishReasonMaxTokens, "max_output_tokens":
		return true
	}
	return false
}

// summaryBudget bounds the handoff note itself: a quarter of the span it replaces,
// clamped so a tiny span is not asked for two sentences and a huge one cannot
// answer with another huge prompt. A summary nearly the size of its input is not
// compaction.
func summaryBudget(span []provider.Message) int {
	tokens := EstimateTokens(span) / 4
	if tokens < 400 {
		return 400
	}
	if tokens > 4000 {
		return 4000
	}
	return tokens
}

// summaryRequest renders the user turn for the summarizer: the transcript, then
// the size target, so the model knows the shape it is writing to.
func summaryRequest(span []provider.Message) string {
	return fmt.Sprintf("Write the handoff note for this conversation span.\n"+
		"Keep it under about %d words.\n\n"+
		"--- conversation span begins ---\n%s\n--- conversation span ends ---",
		summaryBudget(span), RenderTranscript(span))
}

// RenderTranscript flattens messages into a labelled transcript for the
// summarizer, so it can tell user requests, model replies and tool results apart.
func RenderTranscript(msgs []provider.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(messageLabel(m))
		if m.Essential {
			b.WriteString(" [ESSENTIAL — preserve this content in full]")
		}
		b.WriteString(": ")
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

func messageLabel(m provider.Message) string {
	switch m.Kind {
	case core.KindToolResult:
		return "TOOL RESULT"
	case core.KindUserAnswer:
		return "USER ANSWER"
	case core.KindOutput:
		return "ASSISTANT"
	case core.KindSummary:
		return "PRIOR SUMMARY"
	case core.KindInput:
		return "USER"
	case core.KindMail:
		return "PEER MAIL"
	}
	if m.Role == provider.RoleAssistant {
		return "ASSISTANT"
	}
	return "USER"
}
