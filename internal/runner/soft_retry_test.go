package runner

import (
	"errors"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/core"
)

// A soft (model/transport) failure defers the wake's events without spending
// their delivery attempts, persists the retrying state, and tells Activate when
// to look again.
func TestSoftFailureDefersEventsWithoutSpendingAttempts(t *testing.T) {
	m, backend := newWatchService(t, &serviceTestProvider{done: make(chan int, 1)})
	w := &worker{m: m, name: "svc", sessionID: "sid-w", activation: make(chan serviceResult, 1)}
	wake := core.Wake{Events: []core.Event{{ID: 7, Source: "watch:x", Attempts: 2}}}

	before := time.Now()
	if err := w.serviceDone(wake, core.WakeResult{Outcome: "error", Err: errors.New("AI failed to produce valid JSON"), Soft: true}); err != nil {
		t.Fatal(err)
	}
	backend.mu.Lock()
	deferred, delays := append([]int64(nil), backend.deferred...), append([]time.Duration(nil), backend.deferDelays...)
	nacked := len(backend.nacked)
	backend.mu.Unlock()
	if len(deferred) != 1 || deferred[0] != 7 {
		t.Fatalf("deferred = %v, want [7]", deferred)
	}
	if len(delays) != 1 || delays[0] != softRetryDelay(1) {
		t.Fatalf("delays = %v, want %v", delays, softRetryDelay(1))
	}
	if nacked != 0 {
		t.Fatalf("nacked = %d, want 0: a soft failure must not nack", nacked)
	}
	if state, _ := backend.persistedState(); state != StateRetrying {
		t.Fatalf("persisted state = %q, want %q", state, StateRetrying)
	}
	if w.softRetries != 1 {
		t.Fatalf("softRetries = %d, want 1", w.softRetries)
	}
	select {
	case res := <-w.activation:
		if res.retryAt == nil || res.retryAt.Before(before.Add(softRetryDelay(1)-time.Second)) {
			t.Fatalf("retryAt = %v, want about %v from now", res.retryAt, softRetryDelay(1))
		}
	default:
		t.Fatal("Activate was not told when to retry")
	}
}

// With no durable event behind the wake, a soft retry queues one of its own so
// the service wakes on its timer instead of going idle.
func TestSoftFailureQueuesRetryWhenNoEvent(t *testing.T) {
	m, backend := newWatchService(t, &serviceTestProvider{done: make(chan int, 1)})
	w := &worker{m: m, name: "svc", sessionID: "sid-w", activation: make(chan serviceResult, 1)}

	if err := w.serviceDone(core.Wake{}, core.WakeResult{Outcome: "error", Err: errors.New("boom"), Soft: true}); err != nil {
		t.Fatal(err)
	}
	backend.mu.Lock()
	var queued []core.Event
	for _, ev := range backend.events {
		if ev.Kind == "retry" {
			queued = append(queued, ev)
		}
	}
	backend.mu.Unlock()
	if len(queued) != 1 {
		t.Fatalf("retry events = %d, want 1", len(queued))
	}
	if queued[0].DedupKey != "soft-retry" {
		t.Fatalf("dedupe key = %q, want soft-retry", queued[0].DedupKey)
	}
}

// Once the retry budget is spent the failure is hard: the events are nacked and
// the driver is told to stop instead of retrying forever.
func TestSoftFailureStopsAfterBudget(t *testing.T) {
	m, backend := newWatchService(t, &serviceTestProvider{done: make(chan int, 1)})
	w := &worker{m: m, name: "svc", sessionID: "sid-w", activation: make(chan serviceResult, 1)}
	w.softRetries = maxSoftRetries
	wake := core.Wake{Events: []core.Event{{ID: 9, Source: "watch:x"}}}

	err := w.serviceDone(wake, core.WakeResult{Outcome: "error", Err: errors.New("still broken"), Soft: true})
	if !errors.Is(err, core.ErrSoftRetryExhausted) {
		t.Fatalf("err = %v, want ErrSoftRetryExhausted", err)
	}
	backend.mu.Lock()
	nacked := append([]int64(nil), backend.nacked...)
	backend.mu.Unlock()
	if len(nacked) != 1 || nacked[0] != 9 {
		t.Fatalf("nacked = %v, want [9]", nacked)
	}
	if state, _ := backend.persistedState(); state != StateSuspended {
		t.Fatalf("persisted state = %q, want %q", state, StateSuspended)
	}
}

// A successful activation clears the streak so an occasional failure never
// exhausts a long-lived service's budget.
func TestSuccessClearsSoftRetryStreak(t *testing.T) {
	m, _ := newWatchService(t, &serviceTestProvider{done: make(chan int, 1)})
	w := &worker{m: m, name: "svc", sessionID: "sid-w", activation: make(chan serviceResult, 1)}
	w.softRetries = 3

	if err := w.serviceDone(core.Wake{}, core.WakeResult{Outcome: "done", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if w.softRetries != 0 {
		t.Fatalf("softRetries = %d, want 0", w.softRetries)
	}
}
