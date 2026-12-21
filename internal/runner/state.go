package runner

import "github.com/Carudy/pai/internal/core"

// residency is what a session can be woken by, and the reason it is a capability
// rather than a mode: every gate downstream asks "can this be scheduled", not
// "is it a service". The store still records the mode, so an older binary reads
// the same rows.
type residency int

const (
	residencyNone      residency = iota // neither: nothing wakes it
	residencyScheduled                  // a timer or inbox may wake it
	residencyStopped                    // it could be, but the operator stopped it
)

// resident is the per-session state the manager caches so a send, start, or mail
// needs no store read. The value type is the point: an immutable session id and a
// current name cannot drift apart, and a rename is one delete and one add.
type resident struct {
	// name is the key. It is stored too so a rename can use the value it already
	// has instead of rebuilding it from the maps.
	name string
	id   string
	// spec is the last manifest read, or "" when there is none. Nothing reads it
	// for scheduling: it is dropped on a role change so the next activation
	// re-reads, and keeping the cache in one record means a rename cannot forget it.
	spec string
	res  residency
}

// Snapshot.State values. Chat uses starting, busy, awaiting, and stopped; a
// resident service adds suspended (asleep, safe to evict) and parked (waiting
// for a human reply) in the next phase. Clients compare these strings, so keep
// them stable.
const (
	StateStarting  = "starting"
	StateBusy      = "busy"
	StateAwaiting  = "awaiting"
	StateSuspended = "suspended"
	StateParked    = "parked"
	StateRetrying  = "retrying"
	StateStopped   = "stopped"
)

// Session modes, shared with the rest of the stack through core.
const (
	ModeChat    = core.ModeChat
	ModeService = core.ModeService
)
