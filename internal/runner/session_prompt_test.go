package runner

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
)

// The session's prompt file follows the session: a rename carries it to the new
// name, a delete removes it, so ~/.config/pai/prompts never collects orphans.
func TestRenameAndDeleteCarryTheSessionPrompt(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	backend := &renamingBackend{serviceTestBackend: &serviceTestBackend{
		meta: Meta{Name: "old", ID: "id-1", Mode: ModeService, Cwd: t.TempDir(), CreatedAt: time.Now()},
	}}
	m := New(context.Background(), backend, 4)
	defer m.Close()
	m.mu.Lock()
	m.setResidentLocked(resident{name: "old", id: "id-1", res: residencyStopped})
	m.mu.Unlock()

	if err := config.SaveSessionPrompt("old", config.SessionPrompt{Head: "be brief"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Rename("old", "new"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if config.LoadSessionPrompt("new").Head != "be brief" {
		t.Fatal("the renamed session lost its prompt file")
	}
	if _, err := os.Stat(config.SessionPromptPath("old")); !os.IsNotExist(err) {
		t.Fatalf("the old name kept its prompt file: %v", err)
	}

	// Delete removes the file. groupTestBackend implements Delete without a
	// store lookup that would need a seeded row.
	gp := &groupTestBackend{
		serviceTestBackend: &serviceTestBackend{meta: Meta{Name: "new", ID: "id-1", Mode: ModeService, Cwd: t.TempDir(), CreatedAt: time.Now()}},
		groups:             map[string]core.Group{}, bySession: map[string]string{}, members: map[string][]core.GroupMember{},
		idsBySession: map[string]string{"new": "id-1"}, tasks: map[string]core.Task{}, escalated: map[string]bool{},
	}
	dm := New(context.Background(), gp, 4)
	defer dm.Close()
	if err := dm.Delete("new"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(config.SessionPromptPath("new")); !os.IsNotExist(err) {
		t.Fatalf("a deleted session kept its prompt file: %v", err)
	}
}
