package runner

import (
	"context"
	"testing"
)

// limitBackend is the optional capability that reports the configured default.
type limitBackend struct {
	fakeBackend
	def int
}

func (b *limitBackend) CompactAfterDefault() (int, error) { return b.def, nil }

// A session's model decides how much context it can hold, so the threshold is a
// session setting with a configured fallback. Empty is not zero: one means "use the
// configuration", the other means "never compact automatically".
func TestCompactAfterFallsBackThenOverrides(t *testing.T) {
	m := New(context.Background(), &limitBackend{def: 200000}, 2)
	defer m.Close()

	got, err := m.CompactAfter("one")
	if err != nil || got != 200000 {
		t.Fatalf("default = (%d, %v), want 200000", got, err)
	}
	if m.HasCompactAfter("one") {
		t.Fatal("a session with no override reports one")
	}

	if err := m.SetCompactAfter("one", 32000); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.CompactAfter("one"); got != 32000 {
		t.Fatalf("override = %d, want 32000", got)
	}
	if !m.HasCompactAfter("one") {
		t.Fatal("HasCompactAfter is false after setting one")
	}

	// Zero is a value: it disables automatic compaction for this session only.
	if err := m.SetCompactAfter("one", 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.CompactAfter("one"); got != 0 {
		t.Fatalf("zero = %d, want 0 (not the default)", got)
	}
	if !m.HasCompactAfter("one") {
		t.Fatal("zero should still count as the session's own value")
	}

	// Negative clears it, which is a different request from zero.
	if err := m.SetCompactAfter("one", -1); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.CompactAfter("one"); got != 200000 {
		t.Fatalf("after clearing = %d, want the default 200000", got)
	}
	if m.HasCompactAfter("one") {
		t.Fatal("clearing left an override behind")
	}
}

// Two sessions on one host can carry different models, so one setting for the
// installation cannot serve both.
func TestCompactAfterIsPerSession(t *testing.T) {
	m := New(context.Background(), &limitBackend{def: 200000}, 2)
	defer m.Close()
	if err := m.SetCompactAfter("small", 32000); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.CompactAfter("small"); got != 32000 {
		t.Fatalf("small = %d", got)
	}
	if got, _ := m.CompactAfter("large"); got != 200000 {
		t.Fatalf("large = %d, want the untouched default", got)
	}
}

// A backend without the optional capability still answers, with zero, rather than
// failing the panel.
func TestCompactAfterWithoutBackendSupport(t *testing.T) {
	m := New(context.Background(), &fakeBackend{}, 1)
	defer m.Close()
	got, err := m.CompactAfter("one")
	if err != nil || got != 0 {
		t.Fatalf("= (%d, %v), want (0, nil)", got, err)
	}
}
