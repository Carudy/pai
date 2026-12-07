package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An all-roles entry applies to every role, before that role's own entry: a user's
// standing preferences belong to the user, not to one role name, and repeating them
// per role drifts as soon as a role is added.
func TestRoleExtraAllRoles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "pai"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `
[all-roles]
text = "Answer in Chinese."
tools = ["scan"]

[coder]
text = "Prefer table-driven tests."
tools = ["scan", "websearch"]
`
	if err := os.WriteFile(filepath.Join(dir, "pai", "role-extra.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	text, tools, err := LoadRoleExtraEntry("coder")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, "Answer in Chinese.") || !strings.Contains(text, "Prefer table-driven tests.") {
		t.Errorf("coder text = %q, want the general entry then its own", text)
	}
	if len(tools) != 2 || tools[0] != "scan" || tools[1] != "websearch" {
		t.Errorf("tools = %v, want the two merged without a duplicate", tools)
	}

	// A role with no entry of its own still gets the general one.
	text, tools, err = LoadRoleExtraEntry("latex")
	if err != nil {
		t.Fatal(err)
	}
	if text != "Answer in Chinese." || len(tools) != 1 || tools[0] != "scan" {
		t.Errorf("latex entry = %q %v", text, tools)
	}
}
