package chat

import (
	"context"
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/provider"
)

func TestShouldSummarize(t *testing.T) {
	c := config.ContextConfig{SummarizeAfterTokens: 100}

	if ShouldSummarize(c, 99) {
		t.Error("below the budget should not summarize")
	}
	if !ShouldSummarize(c, 100) {
		t.Error("at the budget should summarize")
	}
	if ShouldSummarize(config.ContextConfig{}, 1_000_000) {
		t.Error("a zero budget disables summarization")
	}
}

func TestSplitForSummary(t *testing.T) {
	user := func(s string) provider.Message {
		return provider.Message{Role: provider.RoleUser, Kind: core.KindInput, Content: s}
	}
	result := func(s string) provider.Message {
		return provider.Message{Role: provider.RoleUser, Kind: core.KindToolResult, Content: s}
	}
	// Three turns of two messages each: a user instruction and its tool result.
	msgs := []provider.Message{user("a"), result("oa"), user("b"), result("ob"), user("c"), result("oc")}

	span, recent := SplitForSummary(msgs, 1)
	if len(span) != 4 || len(recent) != 2 {
		t.Fatalf("got span=%d recent=%d, want 4/2", len(span), len(recent))
	}
	if span[0].Content != "a" || recent[0].Content != "c" {
		t.Errorf("split in the wrong place: span[0]=%q recent[0]=%q", span[0].Content, recent[0].Content)
	}

	// Keeping two turns keeps both whole, not a message count.
	if _, recent := SplitForSummary(msgs, 2); len(recent) != 4 {
		t.Errorf("keep 2 turns kept %d messages, want 4", len(recent))
	}

	// Nothing old enough to summarize.
	if span, _ := SplitForSummary(msgs, 3); span != nil {
		t.Errorf("expected an empty span, got %d", len(span))
	}

	// keep 0 keeps no turn, so everything is a candidate for the summary.
	if span, recent := SplitForSummary(msgs, 0); len(span) != 6 || len(recent) != 0 {
		t.Errorf("keep 0: span=%d recent=%d, want 6/0", len(span), len(recent))
	}
}

// The automatic compaction keeps a size floor on top of the turn count, so one huge
// turn cannot shrink the window the current task is working from.
func TestSplitForSummaryBudget(t *testing.T) {
	user := func(s string) provider.Message {
		return provider.Message{Role: provider.RoleUser, Kind: core.KindInput, Content: s}
	}
	out := func(s string) provider.Message {
		return provider.Message{Role: provider.RoleUser, Kind: core.KindToolResult, Content: s}
	}
	// Three turns; the middle one carries a large observation that crosses the
	// budget on its own.
	huge := strings.Repeat("x", 8000) // about 2000 tokens by the estimator
	msgs := []provider.Message{user("a"), out(huge), user("b"), out("ob"), user("c"), out("oc")}

	// Turn counts alone would summarize everything before the last turn.
	span, recent := SplitForSummary(msgs, 1)
	if len(span) != 4 || len(recent) != 2 {
		t.Fatalf("turn-only split = %d/%d, want 4/2", len(span), len(recent))
	}
	// With a token floor the window reaches back whole turns until it is met, so
	// the earlier turns the task depends on are kept.
	span, recent = SplitForSummaryBudget(msgs, 1, 2000)
	if len(span) != 0 || len(recent) != 6 {
		t.Fatalf("budget split = %d/%d, want the whole history kept", len(span), len(recent))
	}
	// A floor that the history can satisfy without swallowing everything still
	// moves the window back by whole turns, never mid-turn.
	msgs = append([]provider.Message{user("a"), out("oa")}, msgs...)
	span, recent = SplitForSummaryBudget(msgs, 1, len(huge)/4)
	if len(recent) == 0 || (len(recent) > 0 && recent[0].Kind != core.KindInput) {
		t.Fatalf("the window must start at a turn boundary: %d kept, first kind %q", len(recent), recent[0].Kind)
	}
	// Zero keeps exactly the turn-based behaviour, which every existing caller and
	// /compact relies on.
	if span, recent := SplitForSummaryBudget(msgs, 1, 0); len(span) != 6 || len(recent) != 2 {
		t.Errorf("zero floor changed the split: span=%d recent=%d", len(span), len(recent))
	}
}

func TestEstimateTokens(t *testing.T) {
	msgs := []provider.Message{{Content: strings.Repeat("x", 400)}}
	if got := EstimateTokens(msgs); got != 100 {
		t.Errorf("EstimateTokens = %d, want 100", got)
	}

	// Tokens are not bytes: the estimate has to see CJK and other non-ASCII text, which
	// a flat four-bytes-per-token rule undercounted by about half. A three-byte
	// character counts as 1.5 tokens here; the exact figure depends on the tokenizer,
	// and erring high is the safe side for a budget.
	cjk := []provider.Message{{Content: strings.Repeat("中", 300)}} // 900 bytes
	if got := EstimateTokens(cjk); got < 400 || got > 500 {
		t.Errorf("EstimateTokens(CJK) = %d, want ~450", got)
	}

	// Mixed text is counted per byte class, so neither half is lost.
	mixed := []provider.Message{{Content: strings.Repeat("x", 400) + strings.Repeat("中", 300)}}
	if got := EstimateTokens(mixed); got != 550 {
		t.Errorf("EstimateTokens(mixed) = %d, want 550", got)
	}
}

// The scale converts an estimate into the provider's accounting, and the elision trigger
// back the other way, so a calibrated session trims at the size it asked for.
func TestScaleTokensAndContext(t *testing.T) {
	for _, scale := range []float64{0, 1} {
		if got := ScaleTokens(1000, scale); got != 1000 {
			t.Errorf("ScaleTokens(1000, %v) = %d, want the estimate itself", scale, got)
		}
	}
	if got := ScaleTokens(1000, 0.8); got != 800 {
		t.Errorf("ScaleTokens(1000, 0.8) = %d, want 800", got)
	}

	direct := config.ContextConfig{ElideAfterTokens: 256000}
	if got := ScaledContext(direct, 1).ElideAfterTokens; got != 256000 {
		t.Errorf("an uncalibrated context moved: %d", got)
	}
	if got := ScaledContext(direct, 0.8).ElideAfterTokens; got != 320000 {
		t.Errorf("trigger = %d, want 320000 (256k real at 0.8 estimate/real)", got)
	}
	// A derived trigger is materialized, so the conversion survives the derivation.
	derived := config.ContextConfig{SummarizeAfterTokens: 512000}
	if got := ScaledContext(derived, 0.5).ElideAfterTokens; got != 512000 {
		t.Errorf("derived trigger = %d, want 512000", got)
	}
}

func TestSummaryMessage(t *testing.T) {
	m := SummaryMessage("  did the thing  ", SummaryDirectives{})
	if m.Role != provider.RoleSystem {
		t.Errorf("role = %q, want system", m.Role)
	}
	if m.Kind != core.KindSummary {
		t.Errorf("kind = %q, want summary", m.Kind)
	}
	if !strings.HasPrefix(m.Content, "[conversation summary so far]") {
		t.Errorf("missing header: %q", m.Content)
	}
	if !strings.Contains(m.Content, "did the thing") {
		t.Errorf("summary body missing: %q", m.Content)
	}
	// With nothing seeded the checkpoint is exactly the model's prose under the
	// header, so a span without user words is unchanged by the seeding feature.
	if m.Content != "[conversation summary so far]\ndid the thing" {
		t.Errorf("unseeded checkpoint changed shape: %q", m.Content)
	}
}

func TestSummaryMessageSeedsUserWords(t *testing.T) {
	d := SummaryDirectives{
		Requests:  []string{"fix the login bug", "also add tests"},
		Decisions: []string{"chose the table-driven test"},
	}
	m := SummaryMessage("the model's prose", d)
	// The user's words come first and verbatim: they are ground truth, and a
	// summary that contradicts them is the summary that is wrong.
	if !strings.Contains(m.Content, "USER REQUESTS (verbatim, oldest first):\n- fix the login bug\n- also add tests") {
		t.Errorf("requests not seeded verbatim: %q", m.Content)
	}
	if !strings.Contains(m.Content, "ACCEPTED DECISIONS") || !strings.Contains(m.Content, "- chose the table-driven test") {
		t.Errorf("decisions not seeded: %q", m.Content)
	}
	if !strings.HasSuffix(m.Content, "the model's prose") {
		t.Errorf("model prose should come last: %q", m.Content)
	}
	if strings.Index(m.Content, "fix the login bug") > strings.Index(m.Content, "the model's prose") {
		t.Error("seeded requests must precede the model's prose")
	}
}

func TestSeedDirectives(t *testing.T) {
	span := []provider.Message{
		{Role: provider.RoleUser, Kind: core.KindInput, Content: "do the thing"},
		{Role: provider.RoleAssistant, Kind: core.KindOutput, Content: `{"action":"tool","toolname":"execute","payload":"ls","reason":"see what is there"}`},
		{Role: provider.RoleUser, Kind: core.KindToolResult, Content: "[execute result]: ok"},
		{Role: provider.RoleUser, Kind: core.KindUserAnswer, Content: "yes, use postgres"},
		{Role: provider.RoleUser, Kind: core.KindMail, Content: "[Mail from peer]\nhello"},
		{Role: provider.RoleAssistant, Kind: core.KindOutput, Content: "free prose, not an action"},
	}
	d := SeedDirectives(span)
	if len(d.Requests) != 2 || d.Requests[0] != "do the thing" || d.Requests[1] != "yes, use postgres" {
		t.Errorf("requests = %q", d.Requests)
	}
	// Only the accepted action's own reason is a decision: a tool result, a peer
	// message, and free prose are not.
	// A tool step's narration is progress, not a decision; only the action that
	// ended the turn counts.
	if len(d.Decisions) != 0 {
		t.Errorf("decisions = %q", d.Decisions)
	}
	ending := SeedDirectives([]provider.Message{
		{Role: provider.RoleAssistant, Kind: core.KindOutput, Content: `{"action":"done","payload":"shipped","reason":"refactored the loader and verified the build"}`},
	})
	if len(ending.Decisions) != 1 || ending.Decisions[0] != "refactored the loader and verified the build" {
		t.Errorf("turn-ending decisions = %q", ending.Decisions)
	}
	if (SummaryDirectives{}).Empty() != true || d.Empty() {
		t.Error("Empty is wrong")
	}
}

func TestSummaryCheckpointRendersArchive(t *testing.T) {
	c := SummaryCheckpoint{
		Summary:    "the note",
		Directives: SummaryDirectives{Requests: []string{"do it"}},
		Archive:    &SummaryArchive{Path: "/data/pai/context-archive/s/compact-1-42.txt", Turns: 2, Bytes: 42},
	}
	m := c.Message()
	if m.Kind != core.KindSummary || m.Role != provider.RoleSystem {
		t.Errorf("checkpoint kind/role = %q/%q", m.Kind, m.Role)
	}
	for _, want := range []string{"do it", "the note", "ARCHIVE: ", "/compact-1-42.txt", "2 turn(s)", "42 bytes", "read that file"} {
		if !strings.Contains(m.Content, want) {
			t.Errorf("checkpoint missing %q:\n%s", want, m.Content)
		}
	}
	// The archive line comes after the prose: it is a pointer for a later step, not
	// part of the note.
	if strings.Index(m.Content, "the note") > strings.Index(m.Content, "ARCHIVE: ") {
		t.Error("the archive reference must follow the note")
	}
	// Without an archive the checkpoint is byte-identical to the plain message.
	plain := (SummaryCheckpoint{Summary: "n", Directives: c.Directives}).Message().Content
	if want := SummaryMessage("n", c.Directives).Content; plain != want {
		t.Errorf("no-archive checkpoint changed: %q vs %q", plain, want)
	}
}

// A second compaction must carry the first checkpoint's seeded words forward: it
// is the only copy of the oldest instructions, and re-deriving from the new span
// would keep the model's paraphrase and lose the user's own words.
func TestSeedDirectivesCarriesForwardAPriorCheckpoint(t *testing.T) {
	prior := SummaryMessage("older background", SummaryDirectives{
		Requests:  []string{"build the importer"},
		Decisions: []string{"used a table test"},
	})
	d := SeedDirectives([]provider.Message{
		{Role: prior.Role, Kind: prior.Kind, Content: prior.Content},
		{Role: provider.RoleUser, Kind: core.KindInput, Content: "now speed it up"},
	})
	want := []string{"build the importer", "now speed it up"}
	if strings.Join(d.Requests, "|") != strings.Join(want, "|") {
		t.Errorf("requests = %q, want %q", d.Requests, want)
	}
	if len(d.Decisions) != 1 || d.Decisions[0] != "used a table test" {
		t.Errorf("decisions = %q", d.Decisions)
	}
	// Round trip: the carried set re-renders identically, so repeated compaction is
	// stable rather than slowly losing entries.
	again := seededDirectives(SummaryMessage("x", d).Content)
	if strings.Join(again.Requests, "|") != strings.Join(d.Requests, "|") || len(again.Decisions) != len(d.Decisions) {
		t.Errorf("round trip lost entries: %+v", again)
	}
}

// A request is often several lines (a pasted error, a numbered list). It must stay
// one instruction across re-rendering, or a second compaction turns it into a list
// of unrelated-looking sentences.
func TestSummaryDirectivesPreserveMultiLine(t *testing.T) {
	d := SummaryDirectives{Requests: []string{"fix these:\n- login 500\n- logout 404"}}
	rendered := SummaryMessage("note", d).Content
	if !strings.Contains(rendered, "- fix these:\n  - login 500\n  - logout 404") {
		t.Fatalf("multi-line request not kept under one bullet:\n%s", rendered)
	}
	again := seededDirectives(rendered)
	if len(again.Requests) != 1 || again.Requests[0] != d.Requests[0] {
		t.Fatalf("carry-forward split the request: %#v", again.Requests)
	}
}

func TestSeedDirectivesBoundsLongLines(t *testing.T) {
	d := SeedDirectives([]provider.Message{{Role: provider.RoleUser, Kind: core.KindInput, Content: strings.Repeat("x", maxSeedBytes+500)}})
	if len(d.Requests) != 1 || len(d.Requests[0]) > maxSeedBytes+8 {
		t.Errorf("a long directive was not bounded: %d bytes", len(d.Requests[0]))
	}
	if !strings.HasSuffix(d.Requests[0], " …") {
		t.Errorf("a cut directive should be marked: %q", d.Requests[0][len(d.Requests[0])-8:])
	}
}

func TestRenderTranscriptLabels(t *testing.T) {
	got := RenderTranscript([]provider.Message{
		{Role: provider.RoleUser, Kind: core.KindInput, Content: "do it"},
		{Role: provider.RoleAssistant, Kind: core.KindOutput, Content: "ok"},
		{Role: provider.RoleUser, Kind: core.KindToolResult, Content: "out"},
	})
	for _, want := range []string{"USER: do it", "ASSISTANT: ok", "TOOL RESULT: out"} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript missing %q:\n%s", want, got)
		}
	}
}

// fakeProvider captures the summarizer request so the test can assert it is a
// plain, non-streaming, non-reasoning call. replies, when set, are returned in
// order so a continuation call can be exercised; finish is the first call's
// finish reason.
type fakeProvider struct {
	reply   string
	replies []string
	finish  string
	got     provider.CompletionParams
	calls   int
}

func (f *fakeProvider) Completion(_ context.Context, p provider.CompletionParams) (*provider.ChatCompletion, error) {
	f.calls++
	f.got = p
	content := f.reply
	if n := f.calls - 1; n < len(f.replies) {
		content = f.replies[n]
	}
	finish := ""
	if f.calls == 1 {
		finish = f.finish
	}
	return &provider.ChatCompletion{Choices: []provider.Choice{
		{Message: provider.Message{Role: provider.RoleAssistant, Content: content}, FinishReason: finish},
	}}, nil
}

func (f *fakeProvider) CompletionStream(context.Context, provider.CompletionParams) (<-chan provider.ChatCompletionChunk, <-chan error) {
	return nil, nil
}

func TestSummarizeUsesAPlainCall(t *testing.T) {
	fp := &fakeProvider{reply: "  a summary  "}
	ports := Ports{Provider: fp}
	span := []provider.Message{{Role: provider.RoleUser, Kind: core.KindInput, Content: "hi"}}

	got, directives, err := Summarize(context.Background(), &config.UserConfig{Model: "m"}, ports, span)
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if got != "a summary" {
		t.Errorf("summary = %q, want trimmed", got)
	}
	// The span's user words are seeded beside the model's prose, not left to it.
	if len(directives.Requests) != 1 || directives.Requests[0] != "hi" {
		t.Errorf("directives = %q", directives.Requests)
	}
	if fp.got.ReasoningEffort != provider.ReasoningEffortNone {
		t.Errorf("reasoning = %q, want none", fp.got.ReasoningEffort)
	}
	if fp.got.Stream {
		t.Error("summarizer must not stream")
	}
	if fp.got.ResponseFormat != nil {
		t.Error("summarizer must not request JSON mode")
	}
	if len(fp.got.Messages) != 2 || !strings.Contains(fp.got.Messages[1].Content, "USER: hi") {
		t.Errorf("unexpected messages: %+v", fp.got.Messages)
	}
	// The request names a size target, so the model cannot answer with an input-sized
	// summary; the budget is bounded at both ends.
	if !strings.Contains(fp.got.Messages[1].Content, "Keep it under about 400 words") {
		t.Errorf("no size target: %q", fp.got.Messages[1].Content)
	}
}

func TestSummarizeContinuesATruncatedNote(t *testing.T) {
	fp := &fakeProvider{replies: []string{"GOAL: ship it\nCURRENT: mid-", "sentence that was cut"}, finish: provider.FinishReasonLength}
	got, _, err := Summarize(context.Background(), &config.UserConfig{Model: "m"}, Ports{Provider: fp}, []provider.Message{{Role: provider.RoleUser, Kind: core.KindInput, Content: "x"}})
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if fp.calls != 2 {
		t.Fatalf("calls = %d, want a continuation", fp.calls)
	}
	if !strings.Contains(got, "mid-") || !strings.Contains(got, "sentence that was cut") {
		t.Errorf("continuation not joined: %q", got)
	}

	// A normal stop is not continued.
	fp = &fakeProvider{reply: "complete", finish: provider.FinishReasonStop}
	if _, _, err := Summarize(context.Background(), &config.UserConfig{Model: "m"}, Ports{Provider: fp}, nil); err != nil || fp.calls != 1 {
		t.Errorf("a normal stop was continued: calls=%d err=%v", fp.calls, err)
	}
}

func TestSummarizeEmptyIsError(t *testing.T) {
	if _, _, err := Summarize(context.Background(), &config.UserConfig{}, Ports{Provider: &fakeProvider{reply: "  "}}, nil); err == nil {
		t.Error("expected an error for an empty summary")
	}
}
