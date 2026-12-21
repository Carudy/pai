package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"time"
)

// EventClass is the scheduler's policy band: may the event wake the model, is it
// host-handled, does it enter the situation. It is not the ordering axis; that is
// Event.Priority, whose defaults follow these bands. Class values are stable
// identifiers and are persisted in the events table.
type EventClass uint8

const (
	// EventSafety is a hard interlock or abort. It must be handled
	// deterministically by the host; the model is notified afterwards, never
	// asked to decide.
	EventSafety EventClass = iota
	// EventAbort cancels the current work at the next safe boundary.
	EventAbort
	// EventUser is an instruction, steering message, or answer.
	EventUser
	// EventPeer is mail from another session. It may wake an idle session but
	// never grants trust or widens the capability set.
	EventPeer
	// EventWatcher is a host probe whose condition changed.
	EventWatcher
	// EventTimer is a scheduled wake. It is batched and only fires when nothing
	// more urgent is pending.
	EventTimer
	// EventStatus updates the situation but never wakes the model on its own.
	EventStatus
	// EventTelemetry is a raw sample. It never wakes, never enters mail, and
	// never enters the model's context.
	EventTelemetry
)

// Priority is the ordering axis: bigger is more urgent. Each class has a default
// band; a producer may raise or lower an individual event without changing its
// policy class (a watcher may be urgent, a status event is still status-only).
const (
	PrioritySafety = 100
	PriorityAbort  = 90
	PriorityUser   = 80
	PriorityPeer   = 60
	// PriorityBroadcast is a group-wide message: below a direct ask, above a
	// probe. It is addressed to everyone and so is less likely to need an
	// immediate answer than mail aimed at one session.
	PriorityBroadcast = 55
	PriorityWatcher   = 50
	PriorityTimer     = 30
	PriorityStatus    = 20
	PriorityTelemetry = 10
)

// DefaultPriority is a class's band on the priority axis.
func (c EventClass) DefaultPriority() int {
	switch c {
	case EventSafety:
		return PrioritySafety
	case EventAbort:
		return PriorityAbort
	case EventUser:
		return PriorityUser
	case EventPeer:
		return PriorityPeer
	case EventWatcher:
		return PriorityWatcher
	case EventTimer:
		return PriorityTimer
	case EventStatus:
		return PriorityStatus
	case EventTelemetry:
		return PriorityTelemetry
	default:
		return PriorityTelemetry
	}
}

// String names the class for logs and diagnostics.
func (c EventClass) String() string {
	switch c {
	case EventSafety:
		return "safety"
	case EventAbort:
		return "abort"
	case EventUser:
		return "user"
	case EventPeer:
		return "peer"
	case EventWatcher:
		return "watcher"
	case EventTimer:
		return "timer"
	case EventStatus:
		return "status"
	case EventTelemetry:
		return "telemetry"
	default:
		return "unknown"
	}
}

// Event is one durable input to a session. Payload is bounded by the store; the
// loop never treats it as an instruction on its own. DedupeKey is the coalescing
// identity (for example "watch:river-level" or "mail:<id>").
type Event struct {
	ID      int64
	Session string // immutable session id, not the display name
	Class   EventClass
	// Priority orders this event against the rest of the queue (bigger is more
	// urgent). Zero means "use the class default"; AppendEvent and PrepareEvents
	// resolve it, so stored and in-memory events always carry a concrete value.
	Priority int
	Kind     string // "user_input", "mail", "watch", "timer", "approval", ...
	Source   string // "user", "session:<id>", "watch:<name>", "clock"
	Payload  string // JSON or text; bounded by the store
	DedupKey string
	At       time.Time
	Deadline time.Time // zero means no deadline
	// Trace groups the work one instruction caused as it crosses sessions, and
	// Hops counts the deliveries that led here. Both are host-assigned: they are
	// audit and runaway control, not something a sender may claim.
	Trace    string
	Hops     int
	Attempts int
	// State is inspection-only (pending/leased/dead). Wake events leave it empty;
	// QueuedEvents fills it so the service view can show a dead-lettered item.
	State string
}

// MaxMailHops bounds a reply chain. Past this many cross-session deliveries the
// message is refused, because a chain that long is a conversation loop rather
// than a handoff. The limit is structural: the model cannot raise it by asking.
const MaxMailHops = 6

// NewTrace mints an identifier for one chain of work. It is short on purpose: it
// appears in logs and the situation block, not in any protocol.
func NewTrace() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b[:])
}

// EffectivePriority resolves Priority, falling back to the class band.
func (e Event) EffectivePriority() int {
	if e.Priority > 0 {
		return e.Priority
	}
	return e.Class.DefaultPriority()
}

// Wake is what one activation receives: the events that caused it plus a
// bounded, host-rendered situation block. Situation is a projection, not a
// stored turn, so it never grows the transcript.
type Wake struct {
	Events    []Event
	Situation string
	Reason    string
	Preempt   bool
}

// WakeResult is how one activation ended, reported with the acknowledgment so a
// host can persist the session's state and a bounded status line. Outcome is the
// driver's terminal name — yield, done, ask, terminate, or error — and Status is
// the text of the terminal action (empty for a silent yield).
type WakeResult struct {
	Outcome string
	Status  string
	Err     error
	// Soft marks a failure the host should retry on its own timer (the model or
	// its transport) rather than treat as a hard stop that needs a person.
	Soft bool
}

// ErrSoftRetryExhausted is returned by Inbox.Done when a soft failure has used
// up the host's retry budget: the driver must stop the activation with the
// original error instead of continuing.
var ErrSoftRetryExhausted = errors.New("soft retry budget exhausted")

// Inbox is the service driver's input. Next blocks for the next wake, Poll is
// for a step-boundary check, and Done acks on success or nacks on failure.
type Inbox interface {
	Next(ctx context.Context) (Wake, error)
	Poll() (Wake, bool)
	Done(w Wake, res WakeResult) error
}

// SortEvents orders events in place: priority (bigger first), then deadline
// (zero last), then arrival time, then id. The sort is stable, so events that
// compare equal keep their input order.
func SortEvents(events []Event) {
	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if ap, bp := a.EffectivePriority(), b.EffectivePriority(); ap != bp {
			return ap > bp
		}
		if !a.Deadline.Equal(b.Deadline) {
			if a.Deadline.IsZero() {
				return false
			}
			if b.Deadline.IsZero() {
				return true
			}
			return a.Deadline.Before(b.Deadline)
		}
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		return a.ID < b.ID
	})
}

// CoalesceEvents keeps one event per non-empty DedupKey. The survivor is the
// newer event, unless one carries a higher priority: a safety event must not be
// discarded because a status event with the same key arrived later. Events
// without a key are all kept, in input order.
func CoalesceEvents(events []Event) []Event {
	out := make([]Event, 0, len(events))
	index := make(map[string]int, len(events))
	for _, e := range events {
		if e.DedupKey == "" {
			out = append(out, e)
			continue
		}
		i, seen := index[e.DedupKey]
		if !seen {
			index[e.DedupKey] = len(out)
			out = append(out, e)
			continue
		}
		if supersedes(e, out[i]) {
			out[i] = e
		}
	}
	return out
}

// supersedes reports whether a should replace b for the same dedupe key.
func supersedes(a, b Event) bool {
	if ap, bp := a.EffectivePriority(), b.EffectivePriority(); ap != bp {
		return ap > bp
	}
	if !a.At.Equal(b.At) {
		return a.At.After(b.At)
	}
	return a.ID > b.ID
}

// PrepareEvents resolves priorities, coalesces duplicates, and sorts the result.
// Callers use one helper so the scheduler, tests, and any future transport agree
// on wake order.
func PrepareEvents(events []Event) []Event {
	for i := range events {
		if events[i].Priority == 0 {
			events[i].Priority = events[i].Class.DefaultPriority()
		}
	}
	out := CoalesceEvents(events)
	SortEvents(out)
	return out
}
