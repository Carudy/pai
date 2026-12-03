package cli

// The read-only transcript commands are the ones most often wanted and least
// often written correctly by hand: they must not need the store's exclusive lock.
// These tests drive the handlers directly with a buffer, so they assert the
// output a person reads rather than the internals.

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/session"
	"github.com/Carudy/pai/internal/tui"
)

// seedReadSession writes one session with a few known turns.
func seedReadSession(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cwd, _ := os.Getwd()
	if _, err := store.Create(session.Meta{Name: "one", Role: "coder", Model: "m", Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(session.Meta{Name: "two", Role: "coder", Model: "m", Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append("one",
		core.Turn{Role: "user", Kind: core.KindInput, Content: "first instruction"},
		core.Turn{Role: "assistant", Kind: core.KindOutput, Content: `{"action":"tool","toolname":"execute","payload":"rg needle","reason":"search"}`},
		core.Turn{Role: "user", Kind: core.KindToolResult, Content: "[exec result]: exit code 0\nneedle found here"},
		core.Turn{Role: "assistant", Kind: core.KindOutput, Content: `{"action":"done","payload":"finished with the needle","reason":"r"}`},
	); err != nil {
		t.Fatal(err)
	}
	if err := store.Append("two",
		core.Turn{Role: "user", Kind: core.KindInput, Content: "unrelated work"},
	); err != nil {
		t.Fatal(err)
	}
}

// readHandler is the shape every read command has, so a table test can name one.
type readHandler func(context.Context, []string, io.Writer, *tui.Logger) int

func runRead(t *testing.T, fn readHandler, args ...string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	code := fn(context.Background(), args, &out, tui.NewLogger(&out, false))
	return out.String(), code
}

// tail prints whole turns, not clipped rows: the content is what the reader came
// for, so the stored text must survive intact.
func TestSessionTail(t *testing.T) {
	seedReadSession(t)
	out, code := runRead(t, sessionTail, "one", "-n", "2")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if !strings.Contains(out, "earlier turn(s) omitted") {
		t.Errorf("a window should say how much it dropped:\n%s", out)
	}
	if !strings.Contains(out, "needle found here") || !strings.Contains(out, "finished with the needle") {
		t.Errorf("the last turns are not printed in full:\n%s", out)
	}
	if strings.Contains(out, "first instruction") {
		t.Errorf("a turn outside the window was printed:\n%s", out)
	}
	// -n past the size prints everything and omits the notice.
	out, _ = runRead(t, sessionTail, "one", "-n", "99")
	if !strings.Contains(out, "first instruction") || strings.Contains(out, "omitted") {
		t.Errorf("a full window should print every turn:\n%s", out)
	}
}

// grep searches across sessions by default, which is the question that used to
// need a hand-written SQLite query.
func TestSessionGrepAcrossSessions(t *testing.T) {
	seedReadSession(t)
	out, code := runRead(t, sessionGrep, "needle")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if !strings.Contains(out, "one  ") {
		t.Errorf("the session name should lead each hit:\n%s", out)
	}
	if strings.Contains(out, "two") {
		t.Errorf("a session without the pattern should not appear:\n%s", out)
	}
	// --names is one line per hit, for a pipeline.
	out, _ = runRead(t, sessionGrep, "needle", "--names")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if len(strings.Split(line, "\t")) != 4 {
			t.Errorf("a --names line should be name\\tseq\\trole\\tkind, got %q", line)
		}
	}
	// Case folding and the kind filter both narrow it.
	out, _ = runRead(t, sessionGrep, "NEEDLE", "-i", "--kind", "tool_result")
	if !strings.Contains(out, "needle found here") {
		t.Errorf("-i with --kind should match the tool result:\n%s", out)
	}
	if strings.Contains(out, "finished with the needle") {
		t.Errorf("--kind filtered the wrong turn:\n%s", out)
	}
	// No match is a non-zero exit with a note, not silence.
	out, code = runRead(t, sessionGrep, "absent-pattern")
	if code == 0 || !strings.Contains(out, "no matches") {
		t.Errorf("no matches should exit non-zero with a note, got %d: %s", code, out)
	}
}

// export writes a transcript another tool can read, in the shape it asked for.
func TestSessionExportFormats(t *testing.T) {
	seedReadSession(t)
	out, code := runRead(t, sessionExport, "one", "--format", "jsonl")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 {
		t.Fatalf("jsonl should hold one line per turn, got %d:\n%s", len(lines), out)
	}
	if !strings.HasPrefix(lines[0], `{"name":"one","seq":1`) {
		t.Errorf("a jsonl line should name the session and its seq: %s", lines[0])
	}

	out, _ = runRead(t, sessionExport, "one", "--format", "json")
	if !strings.HasPrefix(strings.TrimSpace(out), "[") || !strings.HasSuffix(strings.TrimSpace(out), "]") {
		t.Errorf("json output should be one array:\n%s", out)
	}

	out, _ = runRead(t, sessionExport, "one", "--format", "md")
	if !strings.Contains(out, "── 1 · user · input") {
		t.Errorf("md output should carry the turn header:\n%s", out)
	}

	out, code = runRead(t, sessionExport, "one", "--format", "yaml")
	if code == 0 || !strings.Contains(out, "unknown format") {
		t.Errorf("an unknown format should be refused, got %d: %s", code, out)
	}
}

// A read command refuses a bad invocation with usage rather than reading nothing
// and exiting zero.
func TestReadCommandsValidateArguments(t *testing.T) {
	seedReadSession(t)
	for _, tc := range []struct {
		fn   readHandler
		args []string
		want string
	}{
		{sessionTail, nil, "Usage: pai session tail"},
		{sessionTail, []string{"one", "-n", "0"}, "needs a positive count"},
		{sessionTail, []string{"one", "--bogus"}, "unknown flag"},
		{sessionExport, nil, "Usage: pai session export"},
		{sessionGrep, nil, "Usage: pai session grep"},
	} {
		out, code := runRead(t, tc.fn, tc.args...)
		if code == 0 || !strings.Contains(out, tc.want) {
			t.Errorf("%v: got %d %q, want %q", tc.args, code, out, tc.want)
		}
	}
}
