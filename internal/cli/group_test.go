package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/session"
	"github.com/Carudy/pai/internal/tui"
)

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A group is created from a manifest over existing services, listed, inspected,
// and deleted without touching the sessions themselves.
func TestGroupCreateShowRemove(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	workspace := t.TempDir()
	dir := t.TempDir()

	for _, name := range []string{"coord", "hydro"} {
		path := writeFile(t, dir, name+".toml", `
[service]
goal = "watch the river"
role = "devops"
workspace = "`+workspace+`"

[[watcher]]
name = "tick"
interval = "45s"
`)
		var out bytes.Buffer
		log := tui.NewLogger(&out, false)
		if code := runServiceCmd(context.Background(), []string{"create", name, "--file", path}, &out, log); code != 0 {
			t.Fatalf("create %s: %s", name, out.String())
		}
	}

	groupPath := writeFile(t, dir, "hydro.toml", `
name = "hydro"

[group]
lead = "coord"
goal = "keep the river gates safe during maintenance"

[[member]]
name = "coord"

[[member]]
name = "hydro"
intro = "watches the river level"
`)
	var out bytes.Buffer
	log := tui.NewLogger(&out, false)
	if code := runGroupCmd(context.Background(), []string{"create", "--file", groupPath}, &out, log); code != 0 {
		t.Fatalf("group create: %s", out.String())
	}
	if !strings.Contains(out.String(), "created group hydro with 2 member(s)") {
		t.Fatalf("create output = %q", out.String())
	}

	out.Reset()
	if code := runGroupCmd(context.Background(), []string{"list"}, &out, log); code != 0 {
		t.Fatalf("group list: %s", out.String())
	}
	if !strings.Contains(out.String(), "hydro") || !strings.Contains(out.String(), "coord") {
		t.Fatalf("list output = %q", out.String())
	}

	out.Reset()
	if code := runGroupCmd(context.Background(), []string{"show", "hydro"}, &out, log); code != 0 {
		t.Fatalf("group show: %s", out.String())
	}
	for _, want := range []string{"lead:", "coord", "members:     2/8", "goal:        keep the river gates safe"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("show output is missing %q:\n%s", want, out.String())
		}
	}

	if !strings.Contains(out.String(), "watches the river level") {
		t.Fatalf("the manifest intro is missing from show:\n%s", out.String())
	}

	// `group intro` writes and clears a member's description.
	out.Reset()
	if code := runGroupCmd(context.Background(), []string{"intro", "hydro", "coord", "owns the gate schedule"}, &out, log); code != 0 {
		t.Fatalf("group intro: %s", out.String())
	}
	if !strings.Contains(out.String(), "coord in group hydro: owns the gate schedule") {
		t.Fatalf("intro output = %q", out.String())
	}
	out.Reset()
	runGroupCmd(context.Background(), []string{"show", "hydro"}, &out, log)
	if !strings.Contains(out.String(), "owns the gate schedule") {
		t.Fatalf("show is missing the intro:\n%s", out.String())
	}
	out.Reset()
	if code := runGroupCmd(context.Background(), []string{"intro", "hydro", "coord"}, &out, log); code != 0 {
		t.Fatalf("clearing: %s", out.String())
	}
	if !strings.Contains(out.String(), "cleared the description") {
		t.Fatalf("clear output = %q", out.String())
	}

	// The lead is the address for `group:name` mail, so it cannot simply leave.
	out.Reset()
	if code := runGroupCmd(context.Background(), []string{"rm-member", "hydro", "coord"}, &out, log); code == 0 {
		t.Fatalf("the lead was removed: %s", out.String())
	}

	// The escalation address is handed over, not tied to whoever created the
	// group: `lead` makes another member the lead, show reflects it, and the
	// former lead is then removable.
	out.Reset()
	if code := runGroupCmd(context.Background(), []string{"lead", "hydro", "hydro"}, &out, log); code != 0 {
		t.Fatalf("group lead: %s", out.String())
	}
	if !strings.Contains(out.String(), "hydro is now the lead of group hydro") {
		t.Fatalf("lead output = %q", out.String())
	}
	out.Reset()
	runGroupCmd(context.Background(), []string{"show", "hydro"}, &out, log)
	if !strings.Contains(out.String(), "lead:        hydro") {
		t.Fatalf("show does not name the new lead:\n%s", out.String())
	}
	if code := runGroupCmd(context.Background(), []string{"lead", "hydro", "nobody"}, &out, log); code == 0 {
		t.Fatalf("an unknown session became lead: %s", out.String())
	}
	// Hand it back so the rest of the test still exercises lead-protected removal.
	if code := runGroupCmd(context.Background(), []string{"lead", "hydro", "coord"}, &out, log); code != 0 {
		t.Fatalf("group lead back: %s", out.String())
	}

	// The board is rendered with the group, so an operator sees stuck work.
	boardStore, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	gs, ok := boardStore.(session.GroupStore)
	if !ok {
		boardStore.Close()
		t.Fatal("store does not expose groups")
	}
	group, found, err := gs.GroupByName("hydro")
	if err != nil || !found {
		boardStore.Close()
		t.Fatalf("group = %v %v", found, err)
	}
	ts, ok := boardStore.(session.TaskStore)
	if !ok {
		boardStore.Close()
		t.Fatal("store does not expose the board")
	}
	if _, err := ts.CreateTask(core.Task{GroupID: group.ID, Title: "check the gate"}); err != nil {
		boardStore.Close()
		t.Fatal(err)
	}
	boardStore.Close()

	out.Reset()
	if code := runGroupCmd(context.Background(), []string{"show", "hydro"}, &out, log); code != 0 {
		t.Fatalf("group show with a board: %s", out.String())
	}
	if !strings.Contains(out.String(), "board:") || !strings.Contains(out.String(), "check the gate") {
		t.Fatalf("board missing from show:\n%s", out.String())
	}

	// A chat session cannot join: a group is made of resident services.
	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(session.Meta{Name: "chatty", Cwd: workspace}); err != nil {
		store.Close()
		t.Fatal(err)
	}
	store.Close()
	out.Reset()
	if code := runGroupCmd(context.Background(), []string{"add", "hydro", "chatty"}, &out, log); code == 0 {
		t.Fatalf("a chat session joined a group: %s", out.String())
	}

	// The lead is the group's address, so neither delete verb may remove it and
	// leave the group pointing at nobody.
	for _, cmd := range [][]string{{"rm", "coord"}, {"session", "rm", "coord"}} {
		out.Reset()
		code := 1
		if cmd[0] == "session" {
			code = runSession(context.Background(), cmd[1:], &out, log)
		} else {
			code = runServiceCmd(context.Background(), cmd, &out, log)
		}
		if code == 0 {
			t.Fatalf("`%s` deleted the lead: %s", strings.Join(cmd, " "), out.String())
		}
		if !strings.Contains(out.String(), "leads group") {
			t.Fatalf("`%s` refusal does not name the group: %q", strings.Join(cmd, " "), out.String())
		}
	}

	// Deleting the group keeps its member sessions.
	out.Reset()
	if code := runGroupCmd(context.Background(), []string{"rm", "hydro"}, &out, log); code != 0 {
		t.Fatalf("group rm: %s", out.String())
	}
	out.Reset()
	if code := runServiceCmd(context.Background(), []string{"list"}, &out, log); code != 0 {
		t.Fatalf("service list: %s", out.String())
	}
	if !strings.Contains(out.String(), "coord") || !strings.Contains(out.String(), "hydro") {
		t.Fatalf("deleting the group removed its sessions:\n%s", out.String())
	}
}

// The group timeline merges deliveries (events) with reports (turns): a reader
// wants one story of what the team did, not two lists that must be lined up by
// hand. Only actions that end an activation with something to say are kept.
func TestGroupActivityMergesDeliveriesAndReports(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	coord, err := store.Create(session.Meta{Name: "coord", Mode: session.ModeService})
	if err != nil {
		t.Fatal(err)
	}
	hydro, err := store.Create(session.Meta{Name: "hydro", Mode: session.ModeService})
	if err != nil {
		t.Fatal(err)
	}
	ss, ok := store.(session.ServiceStore)
	if !ok {
		t.Fatal("store does not expose events")
	}
	past := time.Now().Add(-10 * time.Minute)
	if _, err := ss.AppendEvent(core.Event{
		Session: hydro.Meta.ID, Class: core.EventPeer, Kind: "mail",
		Source: "session:coord", Payload: "gate schedule final?", At: past,
	}); err != nil {
		t.Fatal(err)
	}
	// Two outputs: the inform is team news, the tool result is not.
	if err := store.Append("hydro",
		core.Turn{Role: "assistant", Kind: core.KindOutput, Content: `{"action":"inform","payload":"level 3.8 m, above the band"}`},
		core.Turn{Role: "assistant", Kind: core.KindOutput, Content: `{"action":"tool","toolname":"read","payload":{"path":"x"}}`},
	); err != nil {
		t.Fatal(err)
	}

	members := []core.GroupMember{
		{SessionID: coord.Meta.ID, Name: "coord"},
		{SessionID: hydro.Meta.ID, Name: "hydro"},
	}
	items, err := groupActivity(store, members, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("activity = %+v, want the mail and the inform only", items)
	}
	// Newest first: the report happened now, the mail ten minutes ago.
	if items[0].Kind != "inform" || items[0].From != "hydro" {
		t.Fatalf("newest row = %+v, want hydro's report", items[0])
	}
	if !strings.Contains(items[0].Detail, "level 3.8") {
		t.Fatalf("report detail = %q, want the payload text", items[0].Detail)
	}
	if items[1].Kind != "mail" || items[1].From != "coord" || items[1].To != "hydro" {
		t.Fatalf("mail row = %+v, want coord -> hydro", items[1])
	}
}
