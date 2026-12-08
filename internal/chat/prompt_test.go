package chat

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/hostinfo"
	"github.com/Carudy/pai/internal/provider"
)

// testHostInfo stands in for the probed host block, so head composition is
// deterministic in tests.
const testHostInfo = "OS: test (linux amd64)\nShell: sh User: tester\nWorking Dir: /work\nSession started: 2026-01-01 00:00:00\n"

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The nearest directory wins, so running from a subdirectory still finds the
// repository's instructions rather than nothing.
func TestFindContextFileNearestWins(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "a", "b")
	write(t, filepath.Join(root, "AGENTS.md"), "root instructions")
	write(t, filepath.Join(root, "a", "AGENTS.md"), "nearer instructions")

	content, path := findContextFile(sub, []string{"AGENTS.md", "CLAUDE.md"})
	if content != "nearer instructions" {
		t.Errorf("content = %q, want the nearest file's", content)
	}
	if want := filepath.Join(root, "a", "AGENTS.md"); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
}

// Names are tried in order within a directory.
func TestFindContextFileNameOrder(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "CLAUDE.md"), "claude instructions")
	write(t, filepath.Join(dir, "AGENTS.md"), "agents instructions")

	content, path := findContextFile(dir, []string{"AGENTS.md", "CLAUDE.md"})
	if content != "agents instructions" {
		t.Errorf("content = %q, want AGENTS.md to win", content)
	}
	if filepath.Base(path) != "AGENTS.md" {
		t.Errorf("path = %q", path)
	}

	// With CLAUDE.md preferred, that one wins instead.
	if _, path := findContextFile(dir, []string{"CLAUDE.md", "AGENTS.md"}); filepath.Base(path) != "CLAUDE.md" {
		t.Errorf("path = %q, want CLAUDE.md", path)
	}
}

func TestFindContextFileAbsent(t *testing.T) {
	// A name that cannot exist keeps this independent of whatever lives in the
	// ancestors of the temp directory.
	content, path := findContextFile(t.TempDir(), []string{"PAI-test-not-present.md"})
	if content != "" || path != "" {
		t.Errorf("got (%q, %q), want empty", content, path)
	}
}

func TestCapContext(t *testing.T) {
	short := capContext("  hello  \n")
	if short != "hello" {
		t.Errorf("short content = %q, want trimmed", short)
	}

	long := capContext(strings.Repeat("x", maxContextFileBytes+100))
	if !strings.Contains(long, "[truncated 100 bytes") {
		t.Errorf("long content should be marked as truncated")
	}
	if len(long) > maxContextFileBytes+80 {
		t.Errorf("long content not actually capped: %d bytes", len(long))
	}
}

// Project instructions belong after the role's own guidance but before the tool
// reference, and must be marked as subordinate.
func TestComposeHeadPlacesProjectContext(t *testing.T) {
	rp := &RolePrompt{
		Name:           "coder",
		Intro:          "You are a coder.",
		Tools:          []ToolSpec{{Name: "execute", Description: "run a command"}},
		ProjectContext: "Always run make fmt.",
		ContextSource:  "/repo/AGENTS.md",
	}
	head := composeHead(rp, testHostInfo)

	if !strings.Contains(head, "## Project instructions (from AGENTS.md)") {
		t.Errorf("head is missing the labelled context section:\n%s", head)
	}
	if !strings.Contains(head, "Always run make fmt.") {
		t.Error("head is missing the context contents")
	}
	if !strings.Contains(head, "never override") {
		t.Error("context must be marked as subordinate to the rules")
	}

	intro := strings.Index(head, "You are a coder.")
	ctx := strings.Index(head, "## Project instructions")
	tool := strings.Index(head, "## Tool: execute")
	if !(intro < ctx && ctx < tool) {
		t.Errorf("wrong ordering: intro=%d context=%d tool=%d", intro, ctx, tool)
	}
}

// A service's standing goal sits after the role and project guidance and before
// the tool reference, so it is present on every wake and never compacted.
func TestComposeHeadPlacesServiceGoal(t *testing.T) {
	rp := &RolePrompt{
		Name:           "devops",
		Intro:          "You are an SRE.",
		ProjectContext: "Always run make fmt.",
		ContextSource:  "/repo/AGENTS.md",
		Tools:          []ToolSpec{{Name: "execute", Description: "run a command"}},
		standing:       "Watch the river and report a flood.",
	}
	head := composeHead(rp, testHostInfo)

	if !strings.Contains(head, "## Service goal") || !strings.Contains(head, "Watch the river") {
		t.Fatalf("head is missing the service goal:\n%s", head)
	}
	intro := strings.Index(head, "You are an SRE.")
	ctx := strings.Index(head, "## Project instructions")
	goal := strings.Index(head, "## Service goal")
	tool := strings.Index(head, "## Tool: execute")
	if !(intro < ctx && ctx < goal && goal < tool) {
		t.Errorf("wrong ordering: intro=%d context=%d goal=%d tool=%d", intro, ctx, goal, tool)
	}
	if strings.Index(head, "## Response format") < tool {
		t.Error("the output contract must stay after the tool reference")
	}
}

// No standing text means no section, and no stray heading.
func TestComposeHeadWithoutServiceGoal(t *testing.T) {
	rp := &RolePrompt{Name: "devops", Intro: "You are an SRE."}
	if head := composeHead(rp, testHostInfo); strings.Contains(head, "Service goal") {
		t.Errorf("unexpected service goal section:\n%s", head)
	}
}

// No context file means no section, and no stray heading.
func TestComposeHeadWithoutProjectContext(t *testing.T) {
	rp := &RolePrompt{Name: "devops", Intro: "You are an SRE."}
	if head := composeHead(rp, testHostInfo); strings.Contains(head, "Project instructions") {
		t.Errorf("unexpected context section:\n%s", head)
	}
}

// The role declaration is honoured: whatever the coder role resolves at the
// current working directory is what lands in the prompt.
func TestLoadRolePromptWiresContextFiles(t *testing.T) {
	rp, err := LoadRolePrompt("coder", "")
	if err != nil {
		t.Fatalf("load coder: %v", err)
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	wantContent, wantPath := findContextFile(wd, []string{"AGENTS.md", "CLAUDE.md"})
	if rp.ContextSource != wantPath || rp.ProjectContext != wantContent {
		t.Errorf("context = (%q, %q), want (%q, %q)", rp.ContextSource, rp.ProjectContext, wantPath, wantContent)
	}
}

// The full output contract belongs in the head, after the tool specs; the tail
// carries only the short per-turn nudge plus the tool list.
func TestOutputContractPlacement(t *testing.T) {
	rp := &RolePrompt{
		Name:  "devops",
		Intro: "You are an SRE.",
		// A real tool always carries a shape now, and the tail restates it.
		Tools: []ToolSpec{{Name: "execute", Brief: "run a shell command", Shape: `"<command>"`}},
	}
	head := composeHead(rp, testHostInfo)

	tool := strings.Index(head, "## Tool: execute")
	guide := strings.Index(head, "## Response format")
	if tool < 0 || guide < 0 || guide < tool {
		t.Errorf("guide should follow the tool specs: tool=%d guide=%d", tool, guide)
	}
	// The detailed contract, with an example per action, lives in the head.
	for _, want := range []string{`"action":"ask"`, `"action":"done"`, `"action":"terminate"`, ToolExample(), ToolObjectExample()} {
		if !strings.Contains(head, want) {
			t.Errorf("head is missing %q", want)
		}
	}

	tail := rp.tail()
	if !strings.Contains(tail, OutputReminder()) {
		t.Errorf("tail is missing the reminder: %q", tail)
	}
	// The tail names every tool and restates its one-line payload shape: the head's
	// full schema is paid once, and by the time a long session has grown it is far
	// from the model's attention. A forgotten shape costs a whole rejected turn.
	if !strings.Contains(tail, "- execute — ") {
		t.Errorf("tail is missing the tool list: %q", tail)
	}
	if !strings.Contains(tail, "payload: ") {
		t.Errorf("tail is missing a payload shape: %q", tail)
	}
	// The tail must stay short: the detailed contract is not repeated there.
	if strings.Contains(tail, `"action":"terminate"`) {
		t.Errorf("tail repeats the detailed contract: %q", tail)
	}
	// The batch form is restated here as a reminder, without a number: the cap is a
	// config value and the form is what a model forgets.
	if !strings.Contains(tail, `"calls":[`) {
		t.Errorf("tail is missing the batch form: %q", tail)
	}
	if strings.Count(tail, "\n") > 2*len(rp.Tools)+3 {
		t.Errorf("tail grew beyond one line per tool: %d lines for %d tools", strings.Count(tail, "\n"), len(rp.Tools))
	}
	if strings.Contains(OutputReminder(), "\n") {
		t.Errorf("the reminder should be a single line: %q", OutputReminder())
	}
}

// The head is what a provider's prefix cache keys on, so it can carry only facts
// that hold still: the session's birth, never a clock that ticks. Nothing else in the
// composed prompt ticks either — see RolePrompt for why the live clock is absent.
func TestHeadPinsTheBirthTime(t *testing.T) {
	born := time.Date(2026, 1, 1, 9, 30, 0, 0, time.UTC)
	first, err := LoadRolePromptAt("devops", "", "", born)
	if err != nil {
		t.Fatalf("load devops: %v", err)
	}
	second, err := LoadRolePromptAt("devops", "", "", born)
	if err != nil {
		t.Fatalf("load devops: %v", err)
	}
	if first.Head() != second.Head() {
		t.Error("two loads of the same session composed different heads")
	}
	if !strings.Contains(first.Head(), "Session started: 2026-01-01 09:30:00") {
		t.Errorf("head is missing the session start:\n%s", first.Head())
	}
	// The regression this guards: a live stamp anywhere in the prompt rewrites the
	// prefix on every request. Compare against the clock as it reads right now, which
	// is exactly what the old head used to embed.
	now := time.Now().Format(hostinfo.DateTimeFormat)
	if strings.Contains(first.Head(), now) {
		t.Errorf("head carries the current clock (%s):\n%s", now, first.Head())
	}
	if strings.Contains(first.Tail(), now) {
		t.Errorf("tail carries the current clock (%s): %q", now, first.Tail())
	}
}

// A role that declares no context files never reads any.
func TestLoadRolePromptWithoutContextFiles(t *testing.T) {
	rp, err := LoadRolePrompt("devops", "")
	if err != nil {
		t.Fatalf("load devops: %v", err)
	}
	if rp.ContextSource != "" || rp.ProjectContext != "" {
		t.Errorf("devops picked up context: (%q, %q)", rp.ContextSource, rp.ProjectContext)
	}
}

// A project layer exists only inside a configured trusted root: the same
// workspace with an empty list contributes no tools, so a cloned repository
// cannot inject definitions.
func TestLoadRolePromptProjectToolsRequireTrust(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	workspace := t.TempDir()
	toolsDir := filepath.Join(workspace, ".pai", "tools")
	write(t, filepath.Join(toolsDir, "proj.toml"), `name = "proj"
brief = "project tool"
kind = "cli"
[cli]
command = "echo"
args = ["hi"]
`)

	untrusted, err := LoadRolePromptForSession("coder", "", nil, nil, workspace, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if untrusted.Resolved.Has("proj") {
		t.Fatal("an untrusted workspace contributed project tools")
	}

	trusted, err := LoadRolePromptForSession("coder", "", nil, []string{workspace}, workspace, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if !trusted.Resolved.Has("proj") {
		t.Fatal("a trusted workspace is missing its project tool")
	}
	if !strings.Contains(trusted.Head(), "## Tool: proj") {
		t.Errorf("project tool is missing from the head:\n%s", trusted.Head())
	}
}

// The extra intro text is append-only: empty leaves the intro untouched, and
// non-empty text is appended under a marker rather than replacing the intro.
func TestApplyIntroAppendsOnly(t *testing.T) {
	if got := applyIntro("base", ""); got != "base" {
		t.Errorf("empty extra changed the intro: %q", got)
	}
	if got, want := applyIntro("base", "  extra  "), "base\n\n[User:]\nextra"; got != want {
		t.Errorf("applyIntro = %q, want %q", got, want)
	}
}

// A situation block is a per-activation projection after history, never a
// recorded turn, and it shares the frozen head.
func TestMessagesWithSituation(t *testing.T) {
	rp := &RolePrompt{head: "HEAD", Actions: ChatActions()}
	history := []provider.Message{{Role: provider.RoleUser, Content: "go"}}

	base := rp.Messages(history)
	if got := rp.MessagesWithSituation(history, "  "); !reflect.DeepEqual(got, base) {
		t.Fatalf("empty situation changed the list: %#v", got)
	}

	got := rp.MessagesWithSituation(history, "SITUATION")
	if len(got) != len(base)+1 {
		t.Fatalf("message count = %d, want %d", len(got), len(base)+1)
	}
	if got[0].Content != "HEAD" || got[1].Content != "go" || got[2].Content != "SITUATION" {
		t.Fatalf("situation was not inserted after history: %#v", got)
	}
	if got[len(got)-1].Content != base[len(base)-1].Content {
		t.Fatal("the tail must stay last")
	}
	if rp.situation != "" {
		t.Fatal("MessagesWithSituation mutated the prompt")
	}

	copy := rp.WithSituation("x")
	if copy == rp || copy.Head() != rp.Head() || copy.situation != "x" || rp.situation != "" {
		t.Fatal("WithSituation must return a copy with the same head")
	}
}
