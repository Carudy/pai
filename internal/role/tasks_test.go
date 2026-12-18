package role

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
)

// fakeTasks is enough of the board to check the tool contract: payload decoding,
// the observation the model reads, and what happens without a board.
type fakeTasks struct {
	added    []core.Task
	assignee string
	claimed  string
	updated  core.Task
	status   string
	list     []core.Task
	err      error
}

func (f *fakeTasks) Add(title, detail, assignee string, priority int) (core.Task, error) {
	if f.err != nil {
		return core.Task{}, f.err
	}
	t := core.Task{ID: "t1", Title: title, Detail: detail, Priority: priority, Status: core.TaskOpen, Version: 1}
	f.added = append(f.added, t)
	f.assignee = assignee
	return t, nil
}

func (f *fakeTasks) Claim(id string) (core.Task, error) {
	if f.err != nil {
		return core.Task{}, f.err
	}
	f.claimed = id
	return core.Task{ID: id, Title: "x", Status: core.TaskClaimed, Version: 2, OwnerName: "me"}, nil
}

func (f *fakeTasks) Update(id string, expectVersion int, status core.TaskStatus, note string) (core.Task, error) {
	if f.err != nil {
		return core.Task{}, f.err
	}
	f.updated = core.Task{ID: id, Status: status, Version: expectVersion + 1, Detail: note}
	f.status = string(status)
	return f.updated, nil
}

func (f *fakeTasks) List(status core.TaskStatus, limit int) ([]core.Task, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.list, nil
}

// A checkpoint restates the work that outlives it from the board, not from the
// model's recollection: only unfinished tasks, capped, and nothing at all when the
// run has no board or the board is quiet.
func TestOpenWorkRestatesTheBoard(t *testing.T) {
	if (&Runtime{}).openWork() != "" {
		t.Error("a run with no board has no open work to restate")
	}
	ft := &fakeTasks{list: []core.Task{
		{ID: "t1", Status: core.TaskOpen, Title: "wire the archive"},
		{ID: "t2", Status: core.TaskClaimed, OwnerName: "me", Title: "split app.js"},
		{ID: "t3", Status: core.TaskDone, Title: "survey the repo"},
	}}
	got := taskRuntime(t, ft).openWork()
	if !strings.HasPrefix(got, "OPEN WORK (from the board, not the summary):") {
		t.Fatalf("missing the label that says where this came from:\n%s", got)
	}
	if !strings.Contains(got, "wire the archive") || !strings.Contains(got, "split app.js") {
		t.Errorf("open tasks missing:\n%s", got)
	}
	if strings.Contains(got, "survey the repo") {
		t.Errorf("a finished task must not be restated:\n%s", got)
	}
	if !strings.Contains(got, "owner=-") || !strings.Contains(got, "owner=me") {
		t.Errorf("ownership should be readable:\n%s", got)
	}
	// Who added a task is restated next to the owner when they differ; when the
	// owner is the creator (or nothing is recorded) the line stays as it was.
	withCreator := taskRuntime(t, &fakeTasks{list: []core.Task{
		{ID: "a", Status: core.TaskOpen, Title: "unowned", CreatedByName: "coord"},
		{ID: "b", Status: core.TaskClaimed, Title: "same", OwnerName: "coord", CreatedByName: "coord"},
		{ID: "c", Status: core.TaskClaimed, Title: "other", OwnerName: "hydro", CreatedByName: "coord"},
	}}).openWork()
	for _, want := range []string{"unowned  by=coord", "other  by=coord"} {
		if !strings.Contains(withCreator, want) {
			t.Errorf("creator not restated (%q):\n%s", want, withCreator)
		}
	}
	if strings.Contains(withCreator, "same  by=") {
		t.Errorf("creator repeated when it is the owner:\n%s", withCreator)
	}
	// The board is bounded: a crowded board cannot become a second conversation.
	var many []core.Task
	for i := 0; i < openWorkLimit+10; i++ {
		many = append(many, core.Task{ID: fmt.Sprintf("t%d", i), Status: core.TaskOpen, Title: "t"})
	}
	capped := taskRuntime(t, &fakeTasks{list: many}).openWork()
	// The cap plus one line saying there is more: a truncated list that does not
	// say so invites the model to assume it saw everything.
	if n := strings.Count(capped, "\n-"); n > openWorkLimit+1 {
		t.Errorf("restated %d bullets, want at most %d", n, openWorkLimit+1)
	}
	if !strings.Contains(capped, "read the board with task_list") {
		t.Errorf("a truncated restatement must say so:\n%s", capped)
	}
	if got := taskRuntime(t, &fakeTasks{list: []core.Task{{ID: "t", Status: core.TaskDone}}}).openWork(); got != "" {
		t.Errorf("a finished board should restate nothing, got %q", got)
	}
}

func taskRuntime(t *testing.T, tasks core.Tasks) *Runtime {
	t.Helper()
	return &Runtime{Observer: &fakeObserver{}, Tasks: tasks}
}

func TestTaskToolsAddClaimUpdateList(t *testing.T) {
	ft := &fakeTasks{}
	rt := taskRuntime(t, ft)
	cfg := &config.UserConfig{}

	out, err := runTaskAdd(context.Background(), cfg, rt, "plan", []byte(`{"title":"check the gate","detail":"after the dive","priority":70}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.added) != 1 || ft.added[0].Title != "check the gate" || ft.added[0].Priority != 70 {
		t.Fatalf("added = %+v", ft.added)
	}
	if !strings.Contains(out, "task added") || !strings.Contains(out, "t1") {
		t.Fatalf("add observation = %q", out)
	}
	if strings.Contains(out, "ASSIGNED") {
		t.Fatalf("an unassigned add must not claim an assignee: %q", out)
	}
	// An assignee is passed through to the board and named in the observation so
	// the model can see that a colleague was woken.
	out, err = runTaskAdd(context.Background(), cfg, rt, "plan", []byte(`{"title":"check the gate","assignee":" hydro "}`))
	if err != nil {
		t.Fatal(err)
	}
	if ft.assignee != "hydro" {
		t.Fatalf("assignee = %q, want hydro", ft.assignee)
	}
	if !strings.Contains(out, "ASSIGNED: hydro") {
		t.Fatalf("assigned observation = %q", out)
	}

	out, err = runTaskClaim(context.Background(), cfg, rt, "start", []byte(`{"id":"t1"}`))
	if err != nil || ft.claimed != "t1" {
		t.Fatalf("claim = %q %v", out, err)
	}
	if !strings.Contains(out, "task claimed") || !strings.Contains(out, "owner=me") {
		t.Fatalf("claim observation = %q", out)
	}

	out, err = runTaskUpdate(context.Background(), cfg, rt, "done", []byte(`{"id":"t1","expect_version":2,"status":"done","note":"gate open"}`))
	if err != nil {
		t.Fatal(err)
	}
	if ft.status != "done" || ft.updated.ID != "t1" {
		t.Fatalf("update = %+v", ft.updated)
	}
	if !strings.Contains(out, "task updated") || !strings.Contains(out, "done") {
		t.Fatalf("update observation = %q", out)
	}

	ft.list = []core.Task{{ID: "t1", Title: "check the gate", Status: core.TaskOpen, Version: 1}}
	out, err = runTaskList(context.Background(), cfg, rt, "read", []byte(`{}`))
	if err != nil || !strings.Contains(out, "check the gate") {
		t.Fatalf("list = %q %v", out, err)
	}

	ft.list = nil
	if out, _ := runTaskList(context.Background(), cfg, rt, "read", nil); !strings.Contains(out, "none") {
		t.Fatalf("empty list = %q", out)
	}
}

func TestTaskToolsValidatePayloads(t *testing.T) {
	rt := taskRuntime(t, &fakeTasks{})
	cfg := &config.UserConfig{}
	for _, tc := range []struct{ name, payload string }{
		{"task_add", `{"detail":"no title"}`},
		{"task_claim", `{}`},
		{"task_update", `{"id":"t1","status":"done"}`},    // no version
		{"task_update", `{"id":"t1","expect_version":1}`}, // no status
		{"task_add", `not json`},
	} {
		handler, ok := toolHandlers[tc.name]
		if !ok {
			t.Fatalf("%s has no handler", tc.name)
		}
		if _, err := handler(context.Background(), cfg, rt, "", []byte(tc.payload)); err == nil {
			t.Errorf("%s accepted %s", tc.name, tc.payload)
		}
	}
}

// Without a board the tools must say so as an observation, not fail the run.
func TestTaskToolsWithoutABoard(t *testing.T) {
	rt := taskRuntime(t, nil)
	for name, payload := range map[string]string{
		"task_add":    `{"title":"x"}`,
		"task_claim":  `{"id":"t1"}`,
		"task_update": `{"id":"t1","expect_version":1,"status":"done"}`,
		"task_list":   `{}`,
	} {
		out, err := toolHandlers[name](context.Background(), &config.UserConfig{}, rt, "", []byte(payload))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(out, "no group board") {
			t.Errorf("%s observation = %q", name, out)
		}
	}
}

// A stale write is surfaced with the current version, which is the only thing
// the model needs to recover.
func TestTaskUpdateReportsStaleVersion(t *testing.T) {
	ft := &fakeTasks{err: errors.New("task was changed by someone else: current version is 4")}
	out, err := runTaskUpdate(context.Background(), &config.UserConfig{}, taskRuntime(t, ft), "done",
		[]byte(`{"id":"t1","expect_version":2,"status":"done"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "current version is 4") {
		t.Fatalf("observation = %q", out)
	}
}
