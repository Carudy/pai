package cli

import (
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/docs"
	"github.com/Carudy/pai/internal/prompts"
)

// The pai-guide role points the model at `pai docs <name>` entries; every doc
// name it mentions must exist in the embedded index, or the guide would send
// the model to a dead end. Its tools must resolve too.
func TestPaiGuideRoleReferencesExistingDocsAndTools(t *testing.T) {
	role, err := prompts.LoadRole("pai-guide")
	if err != nil {
		t.Fatalf("load pai-guide: %v", err)
	}
	names := map[string]bool{}
	for _, e := range docs.Entries() {
		names[e.Name] = true
	}
	for _, want := range []string{"concepts", "config", "context", "roles-tools", "group-mail", "debug"} {
		if !names[want] {
			t.Errorf("pai-guide names doc %q, which the index lacks", want)
		}
		if !strings.Contains(role.Intro, want) {
			t.Errorf("pai-guide intro does not mention doc %q", want)
		}
	}
	for _, tool := range role.Tools {
		if _, err := prompts.LoadTool(tool); err != nil {
			t.Errorf("pai-guide lists unknown tool %q: %v", tool, err)
		}
	}
}
