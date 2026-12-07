package runner

import (
	"context"
	"testing"
	"time"
)

// renamingBackend is the service double plus the rename a real backend has.
type renamingBackend struct {
	*serviceTestBackend
	renamedTo string
}

func (b *renamingBackend) Rename(_, newName string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.renamedTo = newName
	b.meta.Name = newName
	return nil
}

// A renamed service still has to start and stop. Start/stop answer from
// serviceNames and stoppedServices, which are keyed by name and filled once at
// startup, so a rename that only reached the store left both names answering
// ErrNotFound. That is what a renamed group member looked like from the panel:
// the roster showed the new name and pressing Start failed.
func TestRenameReKeysTheServiceRegistries(t *testing.T) {
	backend := &renamingBackend{serviceTestBackend: &serviceTestBackend{
		meta: Meta{Name: "old", ID: "id-1", Mode: ModeService, Cwd: t.TempDir(), CreatedAt: time.Now()},
	}}
	m := New(context.Background(), backend, 4)
	defer m.Close()
	m.mu.Lock()
	m.serviceNames["old"] = true
	m.sessionIDs["old"] = "id-1"
	m.serviceSpecs["old"] = `{"goal":"watch"}`
	m.stoppedServices["old"] = true
	m.mu.Unlock()

	if err := m.Rename("old", "new"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.serviceNames["old"] || !m.serviceNames["new"] {
		t.Fatalf("serviceNames not re-keyed: %v", m.serviceNames)
	}
	if _, stale := m.sessionIDs["old"]; stale || m.sessionIDs["new"] != "id-1" {
		t.Fatalf("sessionIDs not re-keyed: %v", m.sessionIDs)
	}
	if _, stale := m.serviceSpecs["old"]; stale || m.serviceSpecs["new"] == "" {
		t.Fatalf("serviceSpecs not re-keyed: %v", m.serviceSpecs)
	}
	if m.stoppedServices["old"] != false || !m.stoppedServices["new"] {
		t.Fatalf("stoppedServices not re-keyed: %v", m.stoppedServices)
	}
}

// A rename must leave a running activation alone. The scheduler routes an
// activation's end back by name, so moving the timer out from under it would lose
// the next wake; refusing is the only safe answer, and it must leave storage
// untouched.
func TestRenameRefusesWhileAnActivationRuns(t *testing.T) {
	backend := &renamingBackend{serviceTestBackend: &serviceTestBackend{
		meta: Meta{Name: "old", ID: "id-1", Mode: ModeService, Cwd: t.TempDir(), CreatedAt: time.Now()},
	}}
	m := New(context.Background(), backend, 4)
	defer m.Close()
	m.mu.Lock()
	m.serviceNames["old"] = true
	m.sessionIDs["old"] = "id-1"
	m.mu.Unlock()
	// Register and mark it running, which is what the scheduler does under load.
	m.scheduler.Register("old", nil)
	m.scheduler.mu.Lock()
	m.scheduler.sessions["old"].running = true
	m.scheduler.mu.Unlock()

	if err := m.Rename("old", "new"); err == nil {
		t.Fatal("renaming a service mid-activation succeeded")
	}
	if backend.renamedTo != "" {
		t.Fatalf("the store was renamed anyway: %q", backend.renamedTo)
	}
	if !m.isService("old") {
		t.Fatal("a refused rename moved the cached name")
	}
}
