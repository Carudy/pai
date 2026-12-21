package runner

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
)

// drainDiagnostics reads what a probe pass produced. Activations are
// synchronous, so by the time Activate returns every line is already buffered.
func drainDiagnostics(ch <-chan Diagnostic) []Diagnostic {
	var out []Diagnostic
	for {
		select {
		case d := <-ch:
			out = append(out, d)
		default:
			return out
		}
	}
}

func findDiagnostic(list []Diagnostic, match func(Diagnostic) bool) *Diagnostic {
	for i := range list {
		if match(list[i]) {
			return &list[i]
		}
	}
	return nil
}

// A chat worker's live state has no activation diagnostic; a session-kind line
// on busy/awaiting/stopped is what lets the sidebar learn a chat row started or
// stopped working. A resident service already reports activation lines, so it
// must not gain a second set.
func TestChatStateChangeEmitsSessionDiagnostic(t *testing.T) {
	m := New(context.Background(), &fakeBackend{}, 1)
	defer m.Close()
	ch, unsubscribe, err := m.SubscribeDiagnostics()
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	chat := &worker{m: m, name: "one"}
	svc := &worker{m: m, name: "svc", mode: ModeService}
	m.mu.Lock()
	chat.emitLocked(StateBusy, nil)
	chat.emitLocked(StateAwaiting, nil)
	chat.emitLocked("queued", nil)
	chat.emitLocked(StateStopped, nil)
	svc.emitLocked(StateBusy, nil)
	m.mu.Unlock()

	got := drainDiagnostics(ch)
	var chatStates, serviceStates []string
	for _, d := range got {
		if d.Kind != "session" {
			continue
		}
		if d.Session == "one" {
			chatStates = append(chatStates, d.Outcome)
		}
		if d.Session == "svc" {
			serviceStates = append(serviceStates, d.Outcome)
		}
	}
	if strings.Join(chatStates, ",") != "busy,awaiting,stopped" {
		t.Fatalf("chat state diagnostics = %v, want busy,awaiting,stopped (queued is not a state)", chatStates)
	}
	if len(serviceStates) != 0 {
		t.Fatalf("service emitted session diagnostics: %v", serviceStates)
	}
}

// Every probe reports its verdict, fired or not, and the ways a probe can stay
// quiet are named rather than silent.
func TestProbeDiagnosticsCoverEveryVerdict(t *testing.T) {
	skipWithoutPOSIXShell(t)
	past := time.Now().Add(-time.Minute)
	fire := config.WatcherSpec{Name: "river", Command: `printf '1 level=9\n'`, Interval: time.Minute, Timeout: 5 * time.Second}
	quiet := config.WatcherSpec{Name: "tide", Command: "echo 0", Interval: time.Minute, Timeout: 5 * time.Second}
	latched := config.WatcherSpec{Name: "latched", Command: "echo 1", Interval: time.Minute, Timeout: 5 * time.Second}
	fp := &serviceTestProvider{
		replies: []string{`{"action":"done","payload":"reported","reason":"done"}`},
		done:    make(chan int, 2),
	}
	m, _ := newWatchService(t, fp,
		WatcherState{ID: "w1", SessionID: "sid-w", Name: fire.Name, Spec: config.MarshalWatcherSpec(fire), Enabled: true, ApprovedAt: &past, NextRun: &past},
		WatcherState{ID: "w2", SessionID: "sid-w", Name: quiet.Name, Spec: config.MarshalWatcherSpec(quiet), Enabled: true, ApprovedAt: &past, NextRun: &past},
		// Already reported in this episode, so the latch suppresses the wake.
		WatcherState{ID: "w4", SessionID: "sid-w", Name: latched.Name, Spec: config.MarshalWatcherSpec(latched), Enabled: true, ApprovedAt: &past, NextRun: &past, LastState: `{"fired":1,"reported":true}`},
	)
	diagnostics, unsubscribe, err := m.SubscribeDiagnostics()
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	activities, unsubscribeActivities, err := m.SubscribeActivities()
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribeActivities()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := m.Activate(ctx, "svc", clockWake()); err != nil {
		t.Fatalf("Activate: %v", err)
	}
	got := drainDiagnostics(diagnostics)

	fired := findDiagnostic(got, func(d Diagnostic) bool { return d.Subject == "river" })
	if fired == nil || fired.Kind != "watcher" || fired.Outcome != "fired" {
		t.Fatalf("no fired verdict in %+v", got)
	}
	if !strings.Contains(fired.Detail, "level=9") || fired.Next.IsZero() || fired.Session != "svc" {
		t.Fatalf("fired diagnostic = %+v", fired)
	}
	quietDiag := findDiagnostic(got, func(d Diagnostic) bool { return d.Subject == "tide" })
	if quietDiag == nil || quietDiag.Outcome != "quiet" || quietDiag.Detail != "0" {
		t.Fatalf("a quiet probe must still report its result: %+v", quietDiag)
	}
	held := findDiagnostic(got, func(d Diagnostic) bool { return d.Subject == "latched" })
	if held == nil || held.Outcome != "held" || held.Reason != "already reported this episode" {
		t.Fatalf("a latched probe must say why it stayed quiet: %+v", held)
	}
	if held.Detail != "1" {
		t.Fatalf("held diagnostic detail = %q, want the raw decision", held.Detail)
	}
	if findDiagnostic(got, func(d Diagnostic) bool { return d.Kind == "activation" && d.Outcome == "start" }) == nil {
		t.Fatalf("no activation start in %+v", got)
	}
	if findDiagnostic(got, func(d Diagnostic) bool { return d.Kind == "activation" && d.Outcome == "done" }) == nil {
		t.Fatalf("no activation outcome in %+v", got)
	}

	// Verdicts repeat on every interval, so they stay out of the browser stream.
	for {
		select {
		case a := <-activities:
			if a.Event.Type == "watch" || a.Event.Type == "activation" {
				t.Fatalf("probe diagnostics leaked into activities: %+v", a)
			}
		default:
			return
		}
	}
}

// Errors and notices already exist as events; mirroring them is what makes the
// diagnostics log useful when a provider stalls or a write fails.
func TestErrorEventsReachDiagnostics(t *testing.T) {
	m := New(context.Background(), &fakeBackend{}, 1)
	defer m.Close()
	ch, unsubscribe, err := m.SubscribeDiagnostics()
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	w := &worker{m: m, name: "one"}
	w.emit("error", "boom")
	w.emit("notice", "retrying")

	got := drainDiagnostics(ch)
	if findDiagnostic(got, func(d Diagnostic) bool { return d.Kind == "error" && d.Detail == "boom" && d.Session == "one" }) == nil {
		t.Fatalf("error not mirrored: %+v", got)
	}
	if findDiagnostic(got, func(d Diagnostic) bool { return d.Kind == "notice" && d.Detail == "retrying" }) == nil {
		t.Fatalf("notice not mirrored: %+v", got)
	}
}

func TestDiagnosticsCloseWithManager(t *testing.T) {
	m := New(context.Background(), &fakeBackend{}, 1)
	ch, unsubscribe, err := m.SubscribeDiagnostics()
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	m.Close()
	if _, ok := <-ch; ok {
		t.Fatal("diagnostics channel stayed open after Close")
	}
}

// A long turn has to be visible while it happens. One session's 35 instructions
// put 82% of their rounds into 13 of them, and nothing in the harness said so:
// the cost was invisible until the transcript was exported and counted.
func TestLongTurnIsReportedOnce(t *testing.T) {
	m := New(context.Background(), &fakeBackend{}, 1)
	defer m.Close()
	ch, unsubscribe, err := m.SubscribeDiagnostics()
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	w := &worker{m: m, name: "long", ctx: ctx, cancel: cancel, state: "busy", phase: "waiting_model", subs: make(map[chan Event]struct{})}
	m.entries[w.name] = w

	for i := 1; i < longTurnRounds; i++ {
		w.Usage(core.Usage{})
	}
	if got := drainDiagnostics(ch); len(got) != 0 {
		t.Fatalf("a short turn reported a diagnostic: %+v", got)
	}

	w.Usage(core.Usage{}) // the round that crosses the threshold
	got := drainDiagnostics(ch)
	d := findDiagnostic(got, func(d Diagnostic) bool { return d.Kind == "turn" })
	if d == nil || d.Outcome != "long" {
		t.Fatalf("no long-turn diagnostic in %+v", got)
	}
	if want := strconv.Itoa(longTurnRounds); d.Detail != want {
		t.Fatalf("detail = %q, want the round count %q", d.Detail, want)
	}

	// Once per turn, not once per round: a line every round would bury the log.
	w.Usage(core.Usage{})
	if got := drainDiagnostics(ch); len(got) != 0 {
		t.Fatalf("the warning repeated: %+v", got)
	}

	// A new instruction starts a new count, so the next long turn is reported too.
	w.User("do something else")
	drainDiagnostics(ch)
	for i := 0; i < longTurnRounds; i++ {
		w.Usage(core.Usage{})
	}
	if findDiagnostic(drainDiagnostics(ch), func(d Diagnostic) bool { return d.Kind == "turn" }) == nil {
		t.Fatal("a second long turn was not reported")
	}
}
