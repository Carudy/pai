package runner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/core"
)

// Handing the lead to another member moves only the escalation address: the
// group and its board stay, the new lead is the one later escalations reach, and
// every prepared member is marked so its prompt head is rebuilt with the new
// roster marker. A non-member is refused.
func TestSetGroupLeadHandsTheEscalationAddress(t *testing.T) {
	m, backend := groupManager(t)
	backend.seed("hydro", "c1", [][2]string{{"c1", "coord"}, {"h1", "hydro"}})
	idle := &worker{mode: ModeService, state: StateSuspended, done: make(chan struct{})}
	idle.cancel = func() { close(idle.done) }
	m.mu.Lock()
	m.entries["coord"] = idle
	m.mu.Unlock()
	t.Cleanup(func() {
		m.mu.Lock()
		delete(m.entries, "coord")
		m.mu.Unlock()
	})

	view, err := m.SetGroupLead("hydro", "hydro")
	if err != nil {
		t.Fatal(err)
	}
	if view.Group.LeadID != "h1" || view.Group.LeadName != "hydro" {
		t.Fatalf("lead after handover = %q/%q", view.Group.LeadID, view.Group.LeadName)
	}
	if !idle.groupDirty {
		t.Fatal("the prepared member was not marked for a reload after the lead changed")
	}
	if _, err := m.SetGroupLead("hydro", "met"); err == nil || !strings.Contains(err.Error(), "not a member") {
		t.Fatalf("a non-member became lead: %v", err)
	}
	if _, err := m.SetGroupLead("nope", "hydro"); err == nil {
		t.Fatal("a missing group accepted a lead write")
	}
}

// The lead guard must not depend on the session being resident: a lead that has
// never been prepared in this process is still refused (the store holds the id).
func TestDeleteRefusesALeadThatNeverBecameResident(t *testing.T) {
	backend := &groupTestBackend{
		serviceTestBackend: &serviceTestBackend{
			meta: Meta{Name: "coord", ID: "c1", Mode: ModeService, Cwd: t.TempDir(), CreatedAt: time.Now()},
		},
		groups:       map[string]core.Group{},
		bySession:    map[string]string{},
		members:      map[string][]core.GroupMember{},
		idsBySession: map[string]string{"coord": "c1", "hydro": "h1"},
		tasks:        map[string]core.Task{},
		escalated:    map[string]bool{},
	}
	backend.seed("hydro", "c1", [][2]string{{"c1", "coord"}, {"h1", "hydro"}})
	m := New(context.Background(), backend, 2)
	defer m.Close()
	// No seedResident: coord was never prepared, so its id is only in the store.
	if err := m.Delete("coord"); err == nil || !strings.Contains(err.Error(), "leads group") {
		t.Fatalf("delete a non-resident lead = %v", err)
	}
}
