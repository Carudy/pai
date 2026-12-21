package chat

import (
	"strings"
	"testing"
	"time"
)

func TestSetRemoteRendersNamesOnly(t *testing.T) {
	rp, err := LoadRolePromptForSession("devops", "", nil, nil, "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	before := rp.Head()
	rp.SetRemote("svc@home", []string{"vps", "box"})
	head := rp.Head()
	if !strings.Contains(head, "## Remote mail") || !strings.Contains(head, "Your address: svc@home") {
		t.Fatalf("head missing remote block:\n%s", head)
	}
	// Hosts are sorted so the bytes are stable, and no URL/token is ever rendered.
	if strings.Index(head, "Hosts: box, vps") < 0 {
		t.Fatalf("hosts not rendered sorted:\n%s", head)
	}
	for _, secret := range []string{"http://", "token", "tok-"} {
		if strings.Contains(head, secret) {
			t.Errorf("head leaked %q", secret)
		}
	}
	// Clearing removes the block and restores the original bytes exactly.
	rp.SetRemote("", nil)
	if rp.Head() != before {
		t.Errorf("head did not return to the pre-remote bytes")
	}
}
