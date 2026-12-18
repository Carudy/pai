package session

import (
	"testing"

	"github.com/Carudy/pai/internal/core"
)

// A task records the member that added it (immutable id, resolved name at read);
// the owner stays a separate fact, and a rename changes the resolved name.
func TestTaskCreatedByResolvesAndFollowsRename(t *testing.T) {
	s := openSQLiteStore(t)
	lead := makeService(t, s, "coord")
	if err := s.CreateGroup(core.Group{Name: "g", LeadID: lead}, []string{lead}); err != nil {
		t.Fatal(err)
	}
	g, ok, err := s.GroupByName("g")
	if err != nil || !ok {
		t.Fatalf("group: %v %v", ok, err)
	}
	task, err := s.CreateTask(core.Task{GroupID: g.ID, Title: "check the gate", CreatedBy: lead})
	if err != nil {
		t.Fatal(err)
	}
	if task.CreatedBy != lead || task.CreatedByName != "coord" || task.OwnerName != "" {
		t.Fatalf("created_by = %q/%q owner=%q", task.CreatedBy, task.CreatedByName, task.OwnerName)
	}
	// The list query resolves both the owner and the creator the same way.
	listed, err := s.Tasks(g.ID, nil, 10)
	if err != nil || len(listed) != 1 || listed[0].CreatedByName != "coord" {
		t.Fatalf("listed = %+v %v", listed, err)
	}
	// A renamed creator shows the new name; the id is unchanged.
	if err := s.Rename("coord", "lead2"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CreatedBy != lead || got.CreatedByName != "lead2" {
		t.Fatalf("after rename = %q/%q", got.CreatedBy, got.CreatedByName)
	}
	// A task with no recorded creator (older row) reads empty, not an error.
	legacy, err := s.CreateTask(core.Task{GroupID: g.ID, Title: "old"})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.CreatedBy != "" || legacy.CreatedByName != "" {
		t.Fatalf("no creator = %q/%q", legacy.CreatedBy, legacy.CreatedByName)
	}
}
