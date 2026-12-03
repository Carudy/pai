package role

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/config"
)

// stubPrompter answers every confirmation the same way.
type stubPrompter struct{ ok bool }

func (p stubPrompter) Ask(string) (string, error)   { return "", nil }
func (p stubPrompter) Confirm(string) (bool, error) { return p.ok, nil }

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func editPayloadJSON(t *testing.T, p editPayload) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func testEditRuntime(ok bool) *Runtime {
	return &Runtime{Observer: &fakeObserver{}, Prompter: stubPrompter{ok: ok}, Logger: nopLogger{}}
}

// A unique match is replaced and the rest of the file is left untouched.
func TestRunEditReplacesUniqueMatch(t *testing.T) {
	path := writeTemp(t, "alpha\nbeta\ngamma\n")
	rt := testEditRuntime(true)

	out, err := runEdit(context.Background(), &config.UserConfig{}, rt, "r",
		editPayloadJSON(t, editPayload{Path: path, OldString: "beta", NewString: "BETA"}))
	if err != nil {
		t.Fatalf("runEdit: %v", err)
	}
	if !strings.Contains(out, "[edit result]") {
		t.Errorf("unexpected observation: %q", out)
	}

	got, _ := os.ReadFile(path)
	if string(got) != "alpha\nBETA\ngamma\n" {
		t.Errorf("file = %q", got)
	}
}

// An ambiguous match is refused so a stale edit cannot silently hit the wrong
// occurrence.
func TestRunEditRejectsAmbiguousMatch(t *testing.T) {
	path := writeTemp(t, "dup\nother\ndup\n")
	rt := testEditRuntime(true)

	_, err := runEdit(context.Background(), &config.UserConfig{}, rt, "r",
		editPayloadJSON(t, editPayload{Path: path, OldString: "dup", NewString: "x"}))
	if err == nil || !strings.Contains(err.Error(), "appears 2 times") {
		t.Fatalf("want an ambiguity error, got %v", err)
	}

	got, _ := os.ReadFile(path)
	if string(got) != "dup\nother\ndup\n" {
		t.Errorf("file changed despite the error: %q", got)
	}
}

// replace_all makes an ambiguous match intentional.
func TestRunEditReplaceAll(t *testing.T) {
	path := writeTemp(t, "dup\nother\ndup\n")
	rt := testEditRuntime(true)

	if _, err := runEdit(context.Background(), &config.UserConfig{}, rt, "r",
		editPayloadJSON(t, editPayload{Path: path, OldString: "dup", NewString: "x", ReplaceAll: true})); err != nil {
		t.Fatalf("runEdit: %v", err)
	}

	got, _ := os.ReadFile(path)
	if string(got) != "x\nother\nx\n" {
		t.Errorf("file = %q", got)
	}
}

// A missing match is an error, not a silent no-op.
func TestRunEditNotFound(t *testing.T) {
	path := writeTemp(t, "hello\n")
	rt := testEditRuntime(true)

	_, err := runEdit(context.Background(), &config.UserConfig{}, rt, "r",
		editPayloadJSON(t, editPayload{Path: path, OldString: "absent", NewString: "x"}))
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("want a not-found error, got %v", err)
	}
}

// Declining the confirmation leaves the file untouched.
func TestRunEditDeclined(t *testing.T) {
	path := writeTemp(t, "hello\n")
	rt := testEditRuntime(false)

	out, err := runEdit(context.Background(), &config.UserConfig{}, rt, "r",
		editPayloadJSON(t, editPayload{Path: path, OldString: "hello", NewString: "bye"}))
	if err != nil {
		t.Fatalf("runEdit: %v", err)
	}
	if !strings.Contains(out, "USER DECLINED") {
		t.Errorf("unexpected observation: %q", out)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "hello\n" {
		t.Errorf("file changed despite decline: %q", got)
	}
}

// write creates a new file, byte for byte.
func TestRunWriteCreatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.sh")
	rt := testEditRuntime(true)

	content := "#!/bin/sh\necho \"$HOME\"\n"
	raw, _ := json.Marshal(writePayload{Path: path, Content: content})
	out, err := runWrite(context.Background(), &config.UserConfig{}, rt, "r", raw)
	if err != nil {
		t.Fatalf("runWrite: %v", err)
	}
	if !strings.Contains(out, "[write result]") {
		t.Errorf("unexpected observation: %q", out)
	}

	got, _ := os.ReadFile(path)
	if string(got) != content {
		t.Errorf("file = %q, want %q", got, content)
	}
}

// write is create-only: an existing path is refused so it cannot clobber a file
// the model meant to edit.
func TestRunWriteRefusesExisting(t *testing.T) {
	path := writeTemp(t, "original\n")
	rt := testEditRuntime(true)

	raw, _ := json.Marshal(writePayload{Path: path, Content: "replacement\n"})
	_, err := runWrite(context.Background(), &config.UserConfig{}, rt, "r", raw)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("want an already-exists error, got %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "original\n" {
		t.Errorf("file was overwritten: %q", got)
	}
}

// Declining the confirmation creates nothing.
func TestRunWriteDeclined(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.txt")
	rt := testEditRuntime(false)

	raw, _ := json.Marshal(writePayload{Path: path, Content: "hi\n"})
	out, err := runWrite(context.Background(), &config.UserConfig{}, rt, "r", raw)
	if err != nil {
		t.Fatalf("runWrite: %v", err)
	}
	if !strings.Contains(out, "USER DECLINED") {
		t.Errorf("unexpected observation: %q", out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file was created despite decline")
	}
}

// A new-file preview marks every line as an addition and reports the true count.
func TestDiffNewFile(t *testing.T) {
	got := diffNewFile("a\nb\n")
	for _, want := range []string{"@@ new file @@", "+ a", "+ b"} {
		if !strings.Contains(got, want) {
			t.Errorf("diff missing %q:\n%s", want, got)
		}
	}
	if lineCount("a\nb\n") != 2 || lineCount("") != 0 || lineCount("a") != 1 {
		t.Errorf("lineCount wrong: %d %d %d", lineCount("a\nb\n"), lineCount(""), lineCount("a"))
	}
}

// A trusted path applies the edit without prompting (the diff is still shown).
func TestRunEditTrustedPathSkipsConfirm(t *testing.T) {
	path := writeTemp(t, "hello\n")
	cfg := &config.UserConfig{TrustedPaths: []string{filepath.Dir(path)}}
	// A prompter that would decline proves the confirmation was skipped.
	rt := testEditRuntime(false)

	if _, err := runEdit(context.Background(), cfg, rt, "r",
		editPayloadJSON(t, editPayload{Path: path, OldString: "hello", NewString: "bye"})); err != nil {
		t.Fatalf("runEdit: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "bye\n" {
		t.Errorf("trusted edit did not apply: %q", got)
	}
}

// A trusted path likewise lets write create without prompting.
func TestRunWriteTrustedPathSkipsConfirm(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new.txt")
	cfg := &config.UserConfig{TrustedPaths: []string{dir}}
	rt := testEditRuntime(false)

	raw, _ := json.Marshal(writePayload{Path: path, Content: "hi\n"})
	if _, err := runWrite(context.Background(), cfg, rt, "r", raw); err != nil {
		t.Fatalf("runWrite: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "hi\n" {
		t.Errorf("trusted write did not apply: %q", got)
	}
}

// confirm_read gates a read outside the trusted paths; a trusted read is not
// gated.
func TestRunReadConfirmOutsideTrustedPaths(t *testing.T) {
	path := writeTemp(t, "secret\n")
	raw, _ := json.Marshal(readPayload{Path: path})

	declined := &Runtime{Observer: &fakeObserver{}, Prompter: stubPrompter{ok: false}, Logger: nopLogger{}}
	out, err := runRead(context.Background(), &config.UserConfig{ConfirmRead: true}, declined, "r", raw)
	if err != nil {
		t.Fatalf("runRead: %v", err)
	}
	if !strings.Contains(out, "USER DECLINED") {
		t.Errorf("declined read should be reported: %q", out)
	}

	trusted := &Runtime{Observer: &fakeObserver{}, Prompter: stubPrompter{ok: false}, Logger: nopLogger{}}
	cfg := &config.UserConfig{ConfirmRead: true, TrustedPaths: []string{filepath.Dir(path)}}
	out, err = runRead(context.Background(), cfg, trusted, "r", raw)
	if err != nil {
		t.Fatalf("runRead: %v", err)
	}
	if !strings.Contains(out, "secret") {
		t.Errorf("a trusted read should not be gated: %q", out)
	}
}

// The diff marks the removed and added text so the user can review it.
func TestDiffEditMarksChanges(t *testing.T) {
	plan, err := planFileEdits("a\nb\nc\n", []fileEdit{{OldString: "b", NewString: "B"}})
	if err != nil {
		t.Fatal(err)
	}
	got := plan.Diff
	for _, want := range []string{"@@ -1,3 +1,3 @@", "  a", "- b", "+ B", "  c"} {
		if !strings.Contains(got, want) {
			t.Errorf("diff missing %q:\n%s", want, got)
		}
	}
}

// read numbers lines and returns only the requested window, pointing at the
// continuation so the model can fetch the rest.
func TestRunReadWindow(t *testing.T) {
	path := writeTemp(t, "l1\nl2\nl3\nl4\nl5\n")
	rt := &Runtime{Observer: &fakeObserver{}, Prompter: stubPrompter{}, Logger: nopLogger{}}

	raw, _ := json.Marshal(readPayload{Path: path, Offset: 2, Limit: 2})
	out, err := runRead(context.Background(), &config.UserConfig{}, rt, "r", raw)
	if err != nil {
		t.Fatalf("runRead: %v", err)
	}
	if !strings.Contains(out, "     2\tl2") || !strings.Contains(out, "     3\tl3") {
		t.Errorf("missing numbered window:\n%s", out)
	}
	if strings.Contains(out, "l1") || strings.Contains(out, "l4") {
		t.Errorf("window leaked lines outside offset/limit:\n%s", out)
	}
	if !strings.Contains(out, "continues beyond line 3") || !strings.Contains(out, "offset=4") {
		t.Errorf("missing continuation hint:\n%s", out)
	}
}

// A bare path string is the read payload's short form, so the common call needs no
// braces: the same courtesy execute gives a bare command. It reads from the start
// with the default window.
func TestRunReadAcceptsABarePathString(t *testing.T) {
	path := writeTemp(t, "alpha\nbeta\n")
	rt := &Runtime{Observer: &fakeObserver{}, Prompter: stubPrompter{}, Logger: nopLogger{}}

	raw, _ := json.Marshal(path)
	out, err := runRead(context.Background(), &config.UserConfig{}, rt, "r", raw)
	if err != nil {
		t.Fatalf("runRead with a string payload: %v", err)
	}
	if !strings.Contains(out, "alpha") || !strings.Contains(out, "beta") {
		t.Errorf("string payload did not read the file:\n%s", out)
	}
}

// A binary file is refused rather than fed to the model.
func TestRunReadRefusesBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(path, []byte("a\x00b"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{Observer: &fakeObserver{}, Prompter: stubPrompter{}, Logger: nopLogger{}}

	raw, _ := json.Marshal(readPayload{Path: path})
	if _, err := runRead(context.Background(), &config.UserConfig{}, rt, "r", raw); err == nil {
		t.Fatal("expected a binary-file error")
	}
}

// An edit reports the new total and the region around the change, so confirming
// it landed does not need a follow-up read.
func TestRunEditReportsChangedRegion(t *testing.T) {
	path := writeTemp(t, "one\ntwo\nthree\nfour\nfive\nsix\nseven\n")
	rt := testEditRuntime(true)

	out, err := runEdit(context.Background(), &config.UserConfig{}, rt, "r",
		editPayloadJSON(t, editPayload{Path: path, OldString: "four", NewString: "FOUR"}))
	if err != nil {
		t.Fatalf("runEdit: %v", err)
	}
	if !strings.Contains(out, "LINES: 7") {
		t.Errorf("missing the new total:\n%s", out)
	}
	if !strings.Contains(out, "CHANGED:") {
		t.Fatalf("missing the changed region:\n%s", out)
	}
	// The changed line is marked, and three lines either side are shown.
	if !strings.Contains(out, ">     4\tFOUR") {
		t.Errorf("the changed line is not marked:\n%s", out)
	}
	if !strings.Contains(out, "      1\tone") || !strings.Contains(out, "      7\tseven") {
		t.Errorf("the window should reach three lines each way:\n%s", out)
	}
}

// A .go file that is not gofmt-clean is reported, never rewritten: the user
// approved exact bytes, so reformatting after approval would break that review.
func TestRunWriteReportsUnformattedGo(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.go")
	rt := testEditRuntime(true)

	raw, _ := json.Marshal(writePayload{Path: path, Content: "package x\nfunc  F( ) {}\n"})
	out, err := runWrite(context.Background(), &config.UserConfig{}, rt, "r", raw)
	if err != nil {
		t.Fatalf("runWrite: %v", err)
	}
	if !strings.Contains(out, "GOFMT: not formatted") {
		t.Errorf("an unformatted file should be reported:\n%s", out)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "package x\nfunc  F( ) {}\n" {
		t.Errorf("the approved bytes were rewritten: %q", got)
	}

	// A formatted file adds no note at all.
	path2 := filepath.Join(dir, "y.go")
	raw, _ = json.Marshal(writePayload{Path: path2, Content: "package x\n"})
	out, err = runWrite(context.Background(), &config.UserConfig{}, rt, "r", raw)
	if err != nil {
		t.Fatalf("runWrite: %v", err)
	}
	if strings.Contains(out, "GOFMT") {
		t.Errorf("a clean file should not mention formatting:\n%s", out)
	}
}
