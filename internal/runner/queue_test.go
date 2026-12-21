package runner

import (
	"context"
	"errors"
	"testing"
)

// The waiting inputs are listed in the snapshot with stable ids, so the reader
// can edit or delete a specific row; a channel could not do either.
func TestQueuedItemsCanBeListedEditedAndDeleted(t *testing.T) {
	m := New(context.Background(), &fakeBackend{question: true}, 1)
	defer m.Close()
	if err := m.Send("one", "task"); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, m, "one", func(s Snapshot) bool { return s.Pending != nil })

	if err := m.Send("one", "first queued"); err != nil {
		t.Fatal(err)
	}
	if err := m.Send("one", "second queued"); err != nil {
		t.Fatal(err)
	}
	if err := m.Steer("one", "steer me"); err != nil {
		t.Fatal(err)
	}

	s := waitSnapshot(t, m, "one", func(s Snapshot) bool { return len(s.QueuedItems) == 3 })
	if s.Queued != 3 {
		t.Fatalf("queued = %d, want 3", s.Queued)
	}
	if s.QueuedItems[0].Text != "first queued" || s.QueuedItems[0].Kind != "task" {
		t.Fatalf("item 0 = %+v", s.QueuedItems[0])
	}
	if s.QueuedItems[2].Text != "steer me" || s.QueuedItems[2].Kind != "steer" {
		t.Fatalf("item 2 = %+v", s.QueuedItems[2])
	}

	// Edit the first queued instruction.
	id := s.QueuedItems[0].ID
	if err := m.UpdateQueued("one", id, "edited task"); err != nil {
		t.Fatalf("UpdateQueued: %v", err)
	}
	s = waitSnapshot(t, m, "one", func(s Snapshot) bool { return s.QueuedItems[0].Text == "edited task" })
	if len(s.QueuedItems) != 3 {
		t.Fatalf("items = %+v", s.QueuedItems)
	}

	// Delete the steering message.
	steerID := s.QueuedItems[2].ID
	if err := m.DeleteQueued("one", steerID); err != nil {
		t.Fatalf("DeleteQueued: %v", err)
	}
	s = waitSnapshot(t, m, "one", func(s Snapshot) bool { return len(s.QueuedItems) == 2 })
	if s.Queued != 2 {
		t.Fatalf("queued = %d, want 2", s.Queued)
	}
	for _, it := range s.QueuedItems {
		if it.ID == steerID {
			t.Fatalf("deleted item still listed: %+v", it)
		}
	}

	// Unknown id and empty text are refused.
	if err := m.UpdateQueued("one", 9999, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id update = %v, want ErrNotFound", err)
	}
	if err := m.DeleteQueued("one", 9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id delete = %v, want ErrNotFound", err)
	}
	if err := m.UpdateQueued("one", id, "   "); err == nil {
		t.Fatal("empty text accepted")
	}
}

// A steering message cannot be edited into a slash command, matching Steer's
// rule; a queued instruction may carry one.
func TestQueuedSteerRejectsSlashCommand(t *testing.T) {
	m := New(context.Background(), &fakeBackend{question: true}, 1)
	defer m.Close()
	if err := m.Send("one", "task"); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, m, "one", func(s Snapshot) bool { return s.Pending != nil })
	if err := m.Steer("one", "steer"); err != nil {
		t.Fatal(err)
	}
	s := waitSnapshot(t, m, "one", func(s Snapshot) bool { return len(s.QueuedItems) == 1 })
	if err := m.UpdateQueued("one", s.QueuedItems[0].ID, "/new"); err == nil {
		t.Fatal("slash command accepted as steering")
	}
}
