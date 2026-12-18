package session

import (
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/core"
)

// The lead is an address, not a role: a member can take it over without
// deleting the group (whose board would go with it). A non-member is refused,
// so the escalation address can never point outside the roster.
func TestSetGroupLead(t *testing.T) {
	s := openSQLiteStore(t)
	lead := makeService(t, s, "coord")
	a := makeService(t, s, "hydro")
	b := makeService(t, s, "met")
	if err := s.CreateGroup(core.Group{Name: "g", LeadID: lead}, []string{lead, a}); err != nil {
		t.Fatal(err)
	}
	g, ok, err := s.GroupByName("g")
	if err != nil || !ok {
		t.Fatalf("group: %v %v", ok, err)
	}
	if err := s.SetGroupLead(g.ID, a); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.GroupByName("g")
	if got.LeadID != a || got.LeadName != "hydro" {
		t.Fatalf("lead after handover = %q/%q", got.LeadID, got.LeadName)
	}
	// The old lead can now be removed; the new one cannot.
	if err := s.RemoveGroupMember(g.ID, lead); err != nil {
		t.Fatalf("removing the former lead: %v", err)
	}
	if err := s.RemoveGroupMember(g.ID, a); err == nil || !strings.Contains(err.Error(), "lead cannot be removed") {
		t.Fatalf("removing the new lead = %v", err)
	}
	// A non-member (met) is refused and the lead is unchanged.
	if err := s.SetGroupLead(g.ID, b); err == nil {
		t.Fatal("a non-member became lead")
	}
	if got, _, _ := s.GroupByName("g"); got.LeadID != a {
		t.Fatalf("lead changed by a refused write: %q", got.LeadID)
	}
}

// Deleting the lead's session is refused by the store itself, so a write path
// that skips the manager cannot leave a group pointing at nobody. Deleting a
// plain member succeeds (its membership goes through the foreign key).
func TestDeleteRefusesLeadAtStoreLevel(t *testing.T) {
	s := openSQLiteStore(t)
	lead := makeService(t, s, "coord")
	a := makeService(t, s, "hydro")
	if err := s.CreateGroup(core.Group{Name: "g", LeadID: lead}, []string{lead, a}); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("coord"); err == nil || !strings.Contains(err.Error(), "leads group") {
		t.Fatalf("delete lead = %v", err)
	}
	if err := s.Delete("hydro"); err != nil {
		t.Fatalf("delete a plain member: %v", err)
	}
	g, _, _ := s.GroupByName("g")
	if g.Members != 1 {
		t.Fatalf("member count after deleting a member = %d, want 1 (no orphan row)", g.Members)
	}
}

// An existing database whose lead session vanished (an older build let it be
// deleted) has its dangling lead cleared at open, so the sweep reports "no lead"
// instead of a lead name that no longer exists.
func TestOpenClearsADanglingLead(t *testing.T) {
	dir := t.TempDir()
	first, err := openBackend(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := first.(*sqliteStore)
	lead := makeService(t, s, "coord")
	a := makeService(t, s, "hydro")
	if err := s.CreateGroup(core.Group{Name: "g", LeadID: lead}, []string{lead, a}); err != nil {
		t.Fatal(err)
	}
	// Simulate the old state: the lead row is gone while groups.lead_id still
	// names it (foreign keys off or bypassed).
	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE name = 'coord'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// Reopen the same data directory: migrate clears the dangling pointer.
	reopened, err := openBackend(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	g, ok, err := reopened.(*sqliteStore).GroupByName("g")
	if err != nil || !ok {
		t.Fatalf("group: %v %v", ok, err)
	}
	if g.LeadID != "" || g.LeadName != "" {
		t.Fatalf("dangling lead survived reopen: %q/%q", g.LeadID, g.LeadName)
	}
}
