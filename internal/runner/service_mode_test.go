package runner

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/provider"
)

type serviceTestProvider struct {
	mu      sync.Mutex
	replies []string
	calls   int
	done    chan int
	last    provider.CompletionParams
}

func (p *serviceTestProvider) Completion(_ context.Context, params provider.CompletionParams) (*provider.ChatCompletion, error) {
	p.mu.Lock()
	if p.calls >= len(p.replies) {
		p.mu.Unlock()
		return nil, fmt.Errorf("unexpected model call %d", p.calls+1)
	}
	reply := p.replies[p.calls]
	p.calls++
	p.last = params
	p.mu.Unlock()
	select {
	case p.done <- p.calls:
	default:
	}
	return &provider.ChatCompletion{Choices: []provider.Choice{{
		Message:      provider.Message{Role: provider.RoleAssistant, Content: reply},
		FinishReason: "stop",
	}}}, nil
}

func (p *serviceTestProvider) CompletionStream(context.Context, provider.CompletionParams) (<-chan provider.ChatCompletionChunk, <-chan error) {
	panic("streaming is disabled in this test")
}

func (p *serviceTestProvider) CallCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *serviceTestProvider) LastParams() provider.CompletionParams {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last
}

// DemoteService models the store transaction: residency goes, the transcript and
// identity stay. It records the call so a test can assert the manager reached
// the backend rather than only editing its own cache.
type serviceTestBackend struct {
	meta     Meta
	provider provider.Provider
	spec     string
	// role overrides the default role, so a test can prepare a session whose role
	// does not declare a tool the host adds.
	role string
	// demoted records the names DemoteService was called with, and what its mode
	// became; a second demotion of a chat session is refused like the real store.
	demoted []string

	mu     sync.Mutex
	events []core.Event
	acked  []int64
	nacked []int64
	// nackDelays/nackDead record the runner's retry policy decision.
	nackDelays []time.Duration
	nackDead   []bool
	// deferred/deferDelays record soft retries: attempts are not spent.
	deferred    []int64
	deferDelays []time.Duration
	nextWake    *time.Time
	// nextEventAt is what NextEventAt reports; tests set it to model a pending
	// retry that has no watcher timer. nextEventErr models an unreadable store.
	nextEventAt  *time.Time
	nextEventErr error
	appendErr    error
	state        string
	status       string
}

func (b *serviceTestBackend) List() ([]Meta, error) { return []Meta{b.meta}, nil }

func (b *serviceTestBackend) History(string, int, int) (History, error) {
	return History{Meta: b.meta}, nil
}

func (b *serviceTestBackend) Prepare(name string) (*config.UserConfig, provider.Provider, core.Recorder, []provider.Message, func(), error) {
	cfg, p, rec, history, cleanup, _, err := b.PrepareWorkspace(name, b.meta.Cwd)
	return cfg, p, rec, history, cleanup, err
}

func (b *serviceTestBackend) PrepareWorkspace(string, string) (*config.UserConfig, provider.Provider, core.Recorder, []provider.Message, func(), Meta, error) {
	role := b.role
	if role == "" {
		role = "devops"
	}
	cfg := &config.UserConfig{
		DefaultRole:  role,
		DefaultModel: "test:model",
		Context:      config.ContextConfig{KeepTurns: 4, ExecLimit: 8000, HeadLines: 80, TailLines: 40},
	}
	return cfg, b.provider, nil, nil, nil, b.meta, nil
}

func (b *serviceTestBackend) SetServiceSpec(name, spec string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.spec = spec
	b.meta.Mode = ModeService
	return nil
}

func (b *serviceTestBackend) DemoteService(name string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.meta.Mode != ModeService {
		return fmt.Errorf("not a service: %s", name)
	}
	b.demoted = append(b.demoted, name)
	b.meta.Mode = ModeChat
	b.spec = ""
	b.state = ""
	return nil
}

func (b *serviceTestBackend) AppendEvent(sessionID string, e core.Event) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.appendErr != nil {
		return 0, b.appendErr
	}
	e.ID = int64(len(b.events) + 1)
	e.Session = sessionID
	b.events = append(b.events, e)
	return e.ID, nil
}

func (b *serviceTestBackend) AckEvents(_ string, ids []int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.acked = append(b.acked, ids...)
	return nil
}

func (b *serviceTestBackend) NackEvent(_ string, id int64, _ error, retryAfter time.Duration, dead bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nacked = append(b.nacked, id)
	b.nackDelays = append(b.nackDelays, retryAfter)
	b.nackDead = append(b.nackDead, dead)
	return nil
}

func (b *serviceTestBackend) DeferEvent(_ string, id int64, _ error, retryAfter time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.deferred = append(b.deferred, id)
	b.deferDelays = append(b.deferDelays, retryAfter)
	return nil
}

func (b *serviceTestBackend) DueEvents(string, time.Time, int) ([]core.Event, error) {
	return nil, nil
}

func (b *serviceTestBackend) NextEventAt(string) (time.Time, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.nextEventErr != nil {
		return time.Time{}, false, b.nextEventErr
	}
	if b.nextEventAt == nil {
		return time.Time{}, false, nil
	}
	return *b.nextEventAt, true, nil
}

func (b *serviceTestBackend) SetNextWake(_ string, at *time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextWake = at
	return nil
}

func (b *serviceTestBackend) SetServiceState(_ string, state, status string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.state, b.status = state, status
	return nil
}

func (b *serviceTestBackend) SetModel(_ string, model string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.meta.Model = model
	return nil
}

func (b *serviceTestBackend) Models() ([]string, string, error) {
	return []string{"test:model", "other:model"}, "test:model", nil
}

func (b *serviceTestBackend) SetRole(_ string, role string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.meta.Role = role
	return nil
}

func (b *serviceTestBackend) persistedState() (string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state, b.status
}

func (b *serviceTestBackend) ServiceSpec(string) (string, error) { return b.spec, nil }

func (b *serviceTestBackend) next() *time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.nextWake == nil {
		return nil
	}
	copy := *b.nextWake
	return &copy
}

func (b *serviceTestBackend) ackedCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.acked)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// trustAll is persisted on the backend, so a fresh manager (a serve restart) must
// pick it up from the listing rather than defaulting to off.
func TestStartServicesReloadsPersistedTrustAll(t *testing.T) {
	backend := &serviceTestBackend{
		meta: Meta{Name: "chat", ID: "sid-1", Mode: ModeChat, Cwd: t.TempDir(), CreatedAt: time.Now(), TrustAll: true},
	}
	m := New(context.Background(), backend, 2)
	defer m.Close()
	if err := m.StartServices(); err != nil {
		t.Fatal(err)
	}
	if !m.TrustAll("chat") {
		t.Fatal("a persisted trust-all was not reloaded at startup")
	}
}

// A registered service starts a resident worker on its first scheduler wake,
// runs one activation, acks the event, and returns to suspended. A user Send
// becomes a durable event and wakes the same worker.
func TestManagerRunsServiceWakes(t *testing.T) {
	fp := &serviceTestProvider{
		replies: []string{
			`{"action":"done","payload":"first","reason":"done"}`,
			`{"action":"done","payload":"second","reason":"done"}`,
		},
		done: make(chan int, 8),
	}
	backend := &serviceTestBackend{
		meta:     Meta{Name: "svc", ID: "sid-1", Mode: ModeService, Cwd: t.TempDir(), CreatedAt: time.Now()},
		provider: fp,
	}
	m := New(context.Background(), backend, 2)
	defer m.Close()
	if err := m.StartServices(); err != nil {
		t.Fatal(err)
	}

	if !m.WakeService("svc", core.Wake{
		Reason: "user input",
		Events: []core.Event{{ID: 1, Class: core.EventUser, Kind: "user", Payload: "go"}},
	}) {
		t.Fatal("registered service rejected a wake")
	}
	select {
	case <-fp.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the service never called the model")
	}
	waitFor(t, "the first event to be acked", func() bool { return backend.ackedCount() == 1 })
	waitSnapshot(t, m, "svc", func(s Snapshot) bool { return s.State == StateSuspended && s.Pending == nil })

	if err := m.Send("svc", "again"); err != nil {
		t.Fatalf("Send to a service: %v", err)
	}
	select {
	case <-fp.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the second instruction never called the model")
	}
	waitFor(t, "the user event to be acked", func() bool { return backend.ackedCount() == 2 })
	waitSnapshot(t, m, "svc", func(s Snapshot) bool { return s.State == StateSuspended })

	backend.mu.Lock()
	appended := len(backend.events)
	backend.mu.Unlock()
	if appended != 1 {
		t.Fatalf("appended events = %d, want the one Send event", appended)
	}
	if fp.CallCount() != 2 {
		t.Fatalf("model calls = %d, want 2", fp.CallCount())
	}
}
