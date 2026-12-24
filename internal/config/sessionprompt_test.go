package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The per-session prompt lives in <config dir>/prompts/<session>.toml: saved,
// loaded back, cleared by an empty value, and moved/removed with the name.
func TestSessionPromptRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if got := LoadSessionPrompt("nope"); got.Head != "" || got.Tail != "" {
		t.Fatalf("missing file = %+v, want empty", got)
	}
	if err := SaveSessionPrompt("one", SessionPrompt{Head: "  be brief  ", Tail: "short"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(SessionPromptsDir() + "/one.toml"); err != nil {
		t.Fatalf("file not written: %v", err)
	}
	got := LoadSessionPrompt("one")
	if got.Head != "be brief" || got.Tail != "short" {
		t.Fatalf("loaded = %+v", got)
	}

	// Rename carries the file; the old name is gone.
	if err := MoveSessionPrompt("one", "two"); err != nil {
		t.Fatal(err)
	}
	if LoadSessionPrompt("one").Head != "" {
		t.Fatal("old name still has a prompt")
	}
	if LoadSessionPrompt("two").Head != "be brief" {
		t.Fatal("renamed prompt lost its head")
	}

	// Saving an empty head and tail removes the file.
	if err := SaveSessionPrompt("two", SessionPrompt{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(SessionPromptsDir() + "/two.toml"); !os.IsNotExist(err) {
		t.Fatalf("empty prompt left a file: %v", err)
	}
}

// A prompt file written at the old flat location prompts/<name>.toml is still
// read (fallback), while the new prompts/sessions/<name>.toml wins when both
// exist and role-extra is never treated as a session file.
func TestSessionPromptLegacyFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	flat := filepath.Join(dir, "pai", "prompts")
	if err := os.MkdirAll(flat, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(flat, "role-extra.toml"), []byte("[devops]\ntext = \"be brief\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(flat, "one.toml"), []byte("head = \"legacy head\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadSessionPrompt("one"); got.Head != "legacy head" {
		t.Fatalf("legacy flat prompt = %+v", got)
	}
	// The reserved role-extra name is never loaded as a session prompt.
	if got := LoadSessionPrompt("role-extra"); got.Head != "" || got.Tail != "" {
		t.Fatalf("role-extra read as a session prompt: %+v", got)
	}
	if err := SaveSessionPrompt("one", SessionPrompt{Head: "new head"}); err != nil {
		t.Fatal(err)
	}
	if got := LoadSessionPrompt("one"); got.Head != "new head" {
		t.Fatalf("new sessions/ path must win = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(flat, "sessions", "one.toml")); err != nil {
		t.Fatalf("not saved under prompts/sessions/: %v", err)
	}
	// Remove drops both the new and the legacy copy.
	if err := RemoveSessionPrompt("one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(flat, "one.toml")); !os.IsNotExist(err) {
		t.Fatalf("legacy file survived Remove: %v", err)
	}
}

func TestSessionPromptBoundsAndNames(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	// A name with a path separator is refused (no traversal out of prompts/).
	if err := SaveSessionPrompt("../evil", SessionPrompt{Head: "x"}); err == nil {
		t.Fatal("path-like session name accepted")
	}
	if SessionPromptPath("a/b") != "" {
		t.Fatal("path-like name got a path")
	}

	// Over the limits is refused on save, and clamped with a marker on load.
	if err := SaveSessionPrompt("big", SessionPrompt{Head: strings.Repeat("x", MaxSessionPromptHead+1)}); err == nil {
		t.Fatal("oversized head accepted")
	}
	if err := SaveSessionPrompt("big", SessionPrompt{Tail: strings.Repeat("y", MaxSessionPromptTail+1)}); err == nil {
		t.Fatal("oversized tail accepted")
	}
	over := SessionPrompt{Head: strings.Repeat("h", MaxSessionPromptHead+10), Tail: strings.Repeat("t", MaxSessionPromptTail+10)}
	clamped := clampSessionPrompt(over)
	if len(clamped.Head) <= MaxSessionPromptHead || !strings.HasSuffix(clamped.Head, "(truncated)") {
		t.Errorf("head not clamped with marker: len=%d", len(clamped.Head))
	}
	if len(clamped.Tail) <= MaxSessionPromptTail || !strings.HasSuffix(clamped.Tail, "(truncated)") {
		t.Errorf("tail not clamped with marker: len=%d", len(clamped.Tail))
	}
}
