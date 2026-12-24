package chat

import (
	"strings"
	"testing"
	"time"
)

// A session's own prompt addition lands in the frozen head under its own
// heading and, when set, at the top of the per-turn tail; clearing it restores
// the exact bytes the prompt had before.
func TestSetSessionExtra(t *testing.T) {
	rp, err := LoadRolePromptForSession("devops", "", nil, nil, "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	beforeHead, beforeTail := rp.Head(), rp.Tail()

	rp.SetSessionExtra("answer in Chinese", "keep replies short")
	head, tail := rp.Head(), rp.Tail()
	if !strings.Contains(head, "## Session instructions\nanswer in Chinese") {
		t.Fatalf("head lacks the session block:\n%s", head)
	}
	if !strings.HasPrefix(tail, "keep replies short\n\n") {
		t.Fatalf("tail does not start with the session note:\n%s", tail)
	}
	if !strings.Contains(tail, OutputReminder()) {
		t.Fatal("the output contract left the tail")
	}

	rp.SetSessionExtra("", "")
	if rp.Head() != beforeHead || rp.Tail() != beforeTail {
		t.Fatal("clearing the session extra did not restore the original bytes")
	}
}
