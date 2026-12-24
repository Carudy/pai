package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/provider"
)

var (
	ErrClosed    = errors.New("runner closed")
	ErrCapacity  = errors.New("runner capacity reached")
	ErrNotFound  = errors.New("runtime not found")
	ErrQueueFull = errors.New("runner queue full")
	ErrPrompt    = errors.New("prompt is no longer pending")
	// ErrStopped means the resident session was stopped by the user and an internal
	// activation must not run. An explicit user instruction resumes it instead.
	ErrStopped = errors.New("service is stopped; start it first")
)

var ErrBusy = errors.New("session is busy; wait for pending prompts and queued instructions before changing model")

const queueLimit = 32
const subscriberLimit = 32
const eventLimit = 64
const reasoningLimit = 64 << 10
const failureSnapshotLimit = 32

type Manager struct {
	mu         sync.Mutex
	ctx        context.Context
	cancel     context.CancelFunc
	backend    Backend
	max        int
	closed     bool
	entries    map[string]*worker
	changing   map[string]bool
	wg         sync.WaitGroup
	sequence   uint64
	activities map[chan Activity]struct{}
	// diagnostics is a separate stream for operator-facing facts. Probe verdicts
	// repeat on every interval, so they must not enter the browser's activities.
	diagnostics map[chan Diagnostic]struct{}
	// Failures survive worker removal without occupying runtime slots.
	failures []Snapshot
	// trustAll is a per-session auto-approval toggle. It lives here, not on the
	// worker, because the worker is recreated for each instruction while the
	// setting must last for the session.
	trustAll map[string]bool
	// acceptsMail is a per-session inbox toggle: whether remote mail from a
	// peer on /api/mailbox may be queued for this session. It lives here for the
	// same reason as trustAll — the worker is recreated per instruction — and is
	// persisted so a serve restart keeps the switch the settings card shows.
	acceptsMail map[string]bool
	// remotePeers is the per-session subset of peers.toml hosts a session may
	// remote_mail. Absent means remote mail is off for that session. Held here
	// like trustAll: the worker is recreated per settings change, the choice is
	// the session's.
	remotePeers map[string][]string
	// peerBook is the cross-host address book read from peers.toml: this host's
	// name and where the remote hosts live. Nil means remote mail is off.
	peerBook *config.Peers
	// commandTrust is the per-session grant of command names the user allowed for
	// this conversation: a "trust session" answer, or the composer's sudo switch. It
	// lives here rather than on the runtime for the same reason as trustAll — the
	// runtime is retired by any settings change, while the grant is about the
	// conversation and should outlast that.
	commandTrust map[string]map[string]bool
	// toolTrust is the custom-tool counterpart, keyed by tool name. The unit is
	// the definition, so a grant never covers the executable it wraps.
	toolTrust map[string]map[string]bool
	// reasoning is a per-session reasoning-effort override, in memory only. It
	// lives here for the same reason as trustAll: it must outlast the worker
	// recreated for each instruction.
	reasoning map[string]string
	// compactAfter is a per-session compaction threshold in estimated tokens. A
	// session's model decides how much context it can hold, and two sessions on
	// one host can differ by an order of magnitude, so the threshold is a property
	// of the session rather than of the installation.
	compactAfter map[string]int

	// scheduler decides when a resident session runs; residents remembers what the
	// manager needs without loading the backend on every send: the immutable id, the
	// cached spec, and whether a wake can reach it. It used to be four parallel maps
	// keyed by name, so a rename had to migrate each one by hand and a writer could
	// forget one — exactly what the rename bug was. Now the value travels together.
	scheduler *Scheduler
	residents map[string]resident
	// maxResident bounds prepared service runtimes; 0 leaves it unbounded. Chat
	// workers are not counted: they retire after each instruction anyway.
	maxResident int

	// broadcastMu guards the per-sender broadcast rate. It is in memory on
	// purpose: the limit exists to stop a burst, and a restart may reset it.
	broadcastMu sync.Mutex
	broadcasts  map[string][]time.Time

	// boardMu guards the per-group board sweep throttle. The sweep expires leases
	// and escalates stuck work; running it on every activation would be a query
	// per wake for no benefit.
	boardMu     sync.Mutex
	boardChecks map[string]time.Time

	// quarantineMu guards the per-pair mail rate. In memory for the same reason as
	// the broadcast window: it breaks a burst, and a restart may reset it.
	quarantineMu sync.Mutex
	quarantine   map[string]*quarantineEntry
}

func New(ctx context.Context, backend Backend, max int) *Manager {
	if max < 1 {
		max = 1
	}
	ctx, cancel := context.WithCancel(ctx)
	m := &Manager{
		ctx: ctx, cancel: cancel, backend: backend, max: max,
		entries:      make(map[string]*worker),
		residents:    make(map[string]resident),
		compactAfter: make(map[string]int),
	}
	m.scheduler = NewScheduler(ctx, m, max)
	go func() { <-ctx.Done(); m.Close() }()
	return m
}
func (m *Manager) List() ([]Meta, error) {
	list, err := m.backend.List()
	if err != nil {
		return nil, err
	}
	// The store keeps the state an activation ended in; "busy" only exists in a
	// live worker. A listing is what a sidebar paints, so it reports the live state
	// when there is one — the same rule a service view uses for its phase.
	m.mu.Lock()
	for i := range list {
		if w := m.entries[list[i].Name]; w != nil && w.state != "" {
			list[i].State = w.state
		}
	}
	m.mu.Unlock()
	return list, nil
}
func (m *Manager) History(name string, offset, limit int) (History, error) {
	return m.backend.History(name, offset, limit)
}

// Context reports a window of the context a session would send on its next
// request. It reads persisted state only, so it works whether or not a runtime
// is live.
func (m *Manager) Context(name string, offset, limit int) (ContextView, error) {
	b, ok := m.backend.(ContextBackend)
	if !ok {
		return ContextView{}, errors.New("backend does not expose context")
	}
	return b.Context(name, offset, limit)
}

// SetOverride records the user's surgery on one stored turn and retires the idle
// runtime, so the next instruction re-prepares its history with the change.
func (m *Manager) SetOverride(name string, seq int, action, content string) error {
	b, ok := m.backend.(ContextSetter)
	if !ok {
		return errors.New("backend does not support context overrides")
	}
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()
	if err := b.SetOverride(name, seq, action, content); err != nil {
		return err
	}
	m.clearFailureLocked(name)
	return nil
}

// DeleteOverride clears the user's surgery on one stored turn, retiring the idle
// runtime so the next instruction re-prepares with the stored text.
func (m *Manager) DeleteOverride(name string, seq int) error {
	b, ok := m.backend.(ContextSetter)
	if !ok {
		return errors.New("backend does not support context overrides")
	}
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()
	if err := b.DeleteOverride(name, seq); err != nil {
		return err
	}
	m.clearFailureLocked(name)
	return nil
}

// SetEssential marks or unmarks one stored turn as essential, retiring the idle
// runtime so the next instruction re-prepares without ever eliding it.
func (m *Manager) SetEssential(name string, seq int, on bool) error {
	b, ok := m.backend.(ContextSetter)
	if !ok {
		return errors.New("backend does not support context overrides")
	}
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()
	if err := b.SetEssential(name, seq, on); err != nil {
		return err
	}
	m.clearFailureLocked(name)
	return nil
}

// Send queues an instruction, never an answer to a model question. At capacity
// an idle worker is evicted and joined before its slot is reused.
func (m *Manager) Send(name, text string) error {
	return m.SendWithWorkspace(name, text, "")
}

// retryInterruptTimeout bounds how long Retry waits for a running activation
// to stop after it is interrupted, before reporting the session as busy.
const retryInterruptTimeout = 10 * time.Second

// Retry drops the stored turn at index seq and every turn after it, then asks
// the model to answer again from the history that remains. It backs the
// card's "retry from here" control: a stalled or wrong reply is regenerated
// without retyping the instruction. A running activation is interrupted first,
// so a long wait can be retried directly. backup behaves like Rewind's (nil
// means [session] rewind_backup); the dropped turns stay recoverable when it
// is set.
func (m *Manager) Retry(name string, seq int, backup *bool) error {
	if seq < 0 {
		return errors.New("seq must be non-negative")
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("session name is empty")
	}
	if _, ok := m.backend.(RewindBackend); !ok {
		return errors.New("backend does not support rewinding")
	}
	service := m.isService(name)
	if err := m.interruptForRetry(name); err != nil {
		return err
	}
	if err := m.Rewind(name, seq, backup); err != nil {
		return err
	}
	if service {
		// A service resumes on a durable wake with no new instruction: the
		// truncated history ends with the user's turn, so the model answers it
		// again and no extra turn is recorded.
		return m.queueServiceEvent(name, "", "retry")
	}
	return m.startChat(name, "", "")
}

// interruptForRetry cancels a running activation on name and waits until the
// worker is idle (chat awaiting; service suspended or parked) or has left. An
// idle or absent worker returns at once. Cancel is repeated while waiting
// because a worker between steps has no cancelable step yet.
func (m *Manager) interruptForRetry(name string) error {
	deadline := time.Now().Add(retryInterruptTimeout)
	for {
		m.mu.Lock()
		w := m.entries[name]
		busy := w != nil && (w.state == StateBusy || w.state == StateStarting)
		m.mu.Unlock()
		if !busy {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: %s is still running; cancel it first", ErrBusy, name)
		}
		if err := m.Cancel(name); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func (m *Manager) Create(name, cwd string) (Meta, error) {
	return m.CreateWithRole(name, cwd, "")
}

func (m *Manager) CreateWithRole(name, cwd, role string) (Meta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.ctx.Err() != nil {
		return Meta{}, ErrClosed
	}
	if strings.TrimSpace(name) == "" {
		return Meta{}, errors.New("session name is empty")
	}
	if b, ok := m.backend.(RoleBackend); ok {
		meta, err := b.CreateWithRole(name, cwd, role)
		if err == nil {
			m.clearFailureLocked(name)
		}
		return meta, err
	}
	if role != "" {
		return Meta{}, errors.New("backend does not support roles")
	}
	b, ok := m.backend.(CreationBackend)
	if !ok {
		return Meta{}, errors.New("backend does not support session creation")
	}
	meta, err := b.Create(name, cwd)
	if err == nil {
		m.clearFailureLocked(name)
	}
	return meta, err
}

// SetTrustAll turns a session's trust-all mode on or off. While it is on, every
// command and file-change confirmation is approved without a prompt. The flag is
// persisted so a serve restart keeps it, and StartServices reloads it. Turning it
// on also answers a confirmation that is already waiting, so the switch takes
// effect at once rather than after the user also clicks the pending card.
// SetCommandTrust grants or revokes one command name for a session. Trust is
// name-based, so the name must be a bare command name: a path or a whole command
// line would not mean what it looks like.
func (m *Manager) SetCommandTrust(name, cmd string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.ctx.Err() != nil {
		return ErrClosed
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("session name is empty")
	}
	if !m.knownSessionLocked(name) {
		return ErrNotFound
	}
	command, err := commandName(cmd)
	if err != nil {
		return err
	}
	if m.commandTrust == nil {
		m.commandTrust = make(map[string]map[string]bool)
	}
	if on {
		if m.commandTrust[name] == nil {
			m.commandTrust[name] = make(map[string]bool)
		}
		m.commandTrust[name][command] = true
	} else {
		delete(m.commandTrust[name], command)
	}
	return nil
}

// CommandTrust returns the names granted for a session, sorted.
func (m *Manager) CommandTrust(name string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return commandTrustNames(m.commandTrust[name])
}

// SetToolTrust grants or revokes one custom tool name for a session. The name
// must be a bare tool name; a path or command line would not mean what it looks
// like. Project tools are never persisted, but this in-memory grant still only
// applies to the named definition.
func (m *Manager) SetToolTrust(name, tool string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.ctx.Err() != nil {
		return ErrClosed
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("session name is empty")
	}
	if !m.knownSessionLocked(name) {
		return ErrNotFound
	}
	toolName, err := toolTrustName(tool)
	if err != nil {
		return err
	}
	if m.toolTrust == nil {
		m.toolTrust = make(map[string]map[string]bool)
	}
	if on {
		if m.toolTrust[name] == nil {
			m.toolTrust[name] = make(map[string]bool)
		}
		m.toolTrust[name][toolName] = true
	} else {
		delete(m.toolTrust[name], toolName)
	}
	return nil
}

// ToolTrust returns the custom tool names granted for a session, sorted.
func (m *Manager) ToolTrust(name string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return commandTrustNames(m.toolTrust[name])
}

// grantToolTrust records what a custom-tool confirmation answered, so the grant
// survives the runtime being retired by a later settings change.
func (m *Manager) grantToolTrust(name string, names []string) {
	if len(names) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	if m.toolTrust == nil {
		m.toolTrust = make(map[string]map[string]bool)
	}
	if m.toolTrust[name] == nil {
		m.toolTrust[name] = make(map[string]bool)
	}
	for _, n := range names {
		if tool, err := toolTrustName(n); err == nil {
			m.toolTrust[name][tool] = true
		}
	}
}

func (m *Manager) toolTrustLocked(name string) []string {
	return commandTrustNames(m.toolTrust[name])
}

func toolTrustName(tool string) (string, error) {
	name := strings.TrimSpace(tool)
	if name == "" {
		return "", errors.New("tool name is empty")
	}
	if len(name) > 64 {
		return "", errors.New("tool name is too long")
	}
	if strings.ContainsAny(name, " \t\n/") {
		return "", errors.New("tool name must be a bare name, without spaces or a path")
	}
	return name, nil
}

// grantCommandTrust records what a confirmation answered, so that a grant the user
// just made is not forgotten when the runtime that asked is retired.
func (m *Manager) grantCommandTrust(name string, names []string) {
	if len(names) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	if m.commandTrust == nil {
		m.commandTrust = make(map[string]map[string]bool)
	}
	if m.commandTrust[name] == nil {
		m.commandTrust[name] = make(map[string]bool)
	}
	for _, n := range names {
		if command, err := commandName(n); err == nil {
			m.commandTrust[name][command] = true
		}
	}
}

// commandTrustLocked is commandTrust for a caller already holding the lock.
func (m *Manager) commandTrustLocked(name string) []string {
	return commandTrustNames(m.commandTrust[name])
}
func commandTrustNames(set map[string]bool) []string {
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// commandName validates a name for a session-scoped trust grant.
func commandName(cmd string) (string, error) {
	name := strings.TrimSpace(cmd)
	if name == "" {
		return "", errors.New("command name is empty")
	}
	if len(name) > 64 {
		return "", errors.New("command name is too long")
	}
	if strings.ContainsAny(name, " \t\n/") {
		return "", errors.New("command name must be a bare name, without spaces or a path")
	}
	return name, nil
}

func (m *Manager) SetTrustAll(name string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.ctx.Err() != nil {
		return ErrClosed
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("session name is empty")
	}
	if !m.knownSessionLocked(name) {
		return ErrNotFound
	}
	if m.trustAll == nil {
		m.trustAll = make(map[string]bool)
	}
	if on {
		m.trustAll[name] = true
	} else {
		delete(m.trustAll, name)
	}
	if tb, ok := m.backend.(TrustAllBackend); ok {
		if err := tb.SetTrustAll(name, on); err != nil {
			return err
		}
	}
	w := m.entries[name]
	if w == nil {
		return nil
	}
	if on && w.pending != nil && w.pending.Kind == "confirm" && w.reply != nil {
		w.reply <- answer{choice: core.TrustOnce}
		if w.activeTool != nil {
			w.phase = "tool"
		} else {
			w.phase = "waiting_model"
		}
		w.pending = nil
		w.emitLocked("prompt_replied", nil)
	}
	return nil
}

// TrustAll reports whether a session is in trust-all mode. An unknown session is
// simply off.
func (m *Manager) TrustAll(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.trustAll[name]
}

// SetStarred pins or unpins a session in the sidebar. It is a display fact only,
// so it never retires the runtime.
func (m *Manager) SetStarred(name string, on bool) error {
	b, ok := m.backend.(StarredBackend)
	if !ok {
		return errors.New("backend does not support starring sessions")
	}
	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		m.mu.Unlock()
		return ErrClosed
	}
	known := m.knownSessionLocked(name)
	m.mu.Unlock()
	if !known {
		return ErrNotFound
	}
	return b.SetStarred(name, on)
}

// knownSessionLocked reports whether name is a live worker, a retained failure,
// or a stored session, so a mutation never targets a name that cannot exist.
func (m *Manager) knownSessionLocked(name string) bool {
	if m.entries[name] != nil {
		return true
	}
	for _, s := range m.failures {
		if s.Name == name {
			return true
		}
	}
	if m.backend == nil {
		return false
	}
	list, err := m.backend.List()
	if err != nil {
		return false
	}
	for _, meta := range list {
		if meta.Name == name {
			return true
		}
	}
	return false
}

// residentState reports what the manager knows about a session without a store
// read. Presence in the map is the capability: a chat-only session is absent, so
// "can this be woken" and "is this a service" are the same question.
func (m *Manager) residentState(name string) (resident, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.residentLocked(name)
}

// residentLocked is residentState for a caller already holding m.mu.
func (m *Manager) residentLocked(name string) (resident, bool) {
	r, ok := m.residents[name]
	return r, ok
}

// setResidentLocked stores a session's residency. The name lives inside the value
// so a rename can move what it already has instead of rebuilding it.
func (m *Manager) setResidentLocked(r resident) {
	m.residents[r.name] = r
}

func (m *Manager) SendWithWorkspace(name, text, cwd string) error {
	if strings.TrimSpace(name) != "" && m.isService(name) {
		if strings.TrimSpace(cwd) != "" {
			return errors.New("a service session's workspace is fixed")
		}
		return m.sendServiceEvent(name, text)
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("session name is empty")
	}
	if err := validate(text); err != nil {
		return err
	}
	return m.startChat(name, text, cwd)
}

// startChat queues text for a chat session (reusing or starting its worker). An
// empty text is allowed for a resumed run whose history already ends with a
// user turn (Retry): runChat answers it without recording an instruction.
func (m *Manager) startChat(name, text, cwd string) error {
	if cwd != "" {
		if _, ok := m.backend.(WorkspaceBackend); !ok {
			return errors.New("backend does not support working directories")
		}
		var err error
		cwd, err = ResolveWorkingDir(cwd)
		if err != nil {
			return err
		}
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("session name is empty")
	}
	for {
		m.mu.Lock()
		if m.closed || m.ctx.Err() != nil {
			m.mu.Unlock()
			return ErrClosed
		}
		if m.changing[name] {
			m.mu.Unlock()
			return ErrBusy
		}
		if w := m.entries[name]; w != nil {
			if w.state == StateStopped {
				done := w.done
				m.mu.Unlock()
				<-done
				continue
			}
			if cwd != "" && cwd != w.workingDir {
				m.mu.Unlock()
				return errors.New("requested working directory differs from session workspace")
			}
			if err := w.enqueueTaskLocked(text); err != nil {
				m.mu.Unlock()
				return err
			}
			m.clearFailureLocked(name)
			// The worker may dequeue before reacquiring mu; reserve busy now.
			if w.state == StateAwaiting {
				w.state = StateBusy
				if w.mode != ModeService {
					m.diagLocked(Diagnostic{Session: w.name, Kind: "session", Outcome: StateBusy})
				}
			}
			w.emitLocked("queued", nil)
			m.mu.Unlock()
			return nil
		}
		// Only chat runtimes count against this limit. A resident service is bounded
		// by maxResident instead: it is prepared once and sleeps between wakes, so
		// counting it here let a host's services exhaust the slots and refuse a
		// person a new chat ("runner capacity reached").
		if m.chatWorkersLocked() >= m.max {
			var idle *worker
			for _, w := range m.entries {
				if w.mode != ModeService && w.state == StateAwaiting && len(w.tasks) == 0 && len(w.steering) == 0 {
					idle = w
					break
				}
			}
			if idle == nil {
				m.mu.Unlock()
				return fmt.Errorf("%w: %d live chat session(s), none idle; finish one or raise --max-active-sessions",
					ErrCapacity, m.max)
			}
			idle.state = StateStopped
			idle.cancel()
			done := idle.done
			m.mu.Unlock()
			<-done
			continue
		}
		ctx, cancel := context.WithCancel(m.ctx)
		w := &worker{m: m, name: name, workingDir: cwd, ctx: ctx, cancel: cancel, done: make(chan struct{}), wake: make(chan struct{}, 1), queueCap: queueLimit, state: StateStarting, phase: "starting", subs: make(map[chan Event]struct{})}
		w.queueSeq++
		w.tasks = append(w.tasks, queuedItem{ID: w.queueSeq, Text: text})
		m.clearFailureLocked(name)
		m.entries[name] = w
		m.wg.Add(1)
		m.mu.Unlock()
		go w.run()
		return nil
	}
}

// chatWorkersLocked counts live chat runtimes. The caller holds m.mu.
func (m *Manager) chatWorkersLocked() int {
	n := 0
	for _, w := range m.entries {
		if w.mode != ModeService {
			n++
		}
	}
	return n
}

func (m *Manager) Steer(name, text string) error {
	if err := validate(text); err != nil {
		return err
	}
	// Slash commands have no command-dispatch semantics at steering safe points.
	if strings.HasPrefix(strings.TrimSpace(text), "/") {
		return errors.New("slash commands cannot steer")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	w := m.entries[name]
	if w == nil {
		return ErrNotFound
	}
	if w.state == StateStopped {
		return ErrNotFound
	}
	if w.state == StateAwaiting {
		if err := w.enqueueTaskLocked(text); err != nil {
			return err
		}
		w.state = StateBusy
		w.emitLocked("queued", nil)
		return nil
	}
	if err := w.enqueueSteerLocked(text); err != nil {
		return err
	}
	w.emitLocked("queued", nil)
	return nil
}
func (m *Manager) Cancel(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	w := m.entries[name]
	if w == nil {
		return ErrNotFound
	}
	w.latestTool = nil
	if w.state != StateAwaiting {
		w.abortPrompts = true
		if w.rt != nil {
			w.rt.Interrupt()
		} else {
			w.cancel()
		}
	}
	if w.pending != nil {
		w.reply <- answer{aborted: true}
		w.pending = nil
		w.emitLocked("prompt_cancelled", nil)
	}
	return nil
}
func (m *Manager) Reply(name, id, text string, choice core.TrustChoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	w := m.entries[name]
	if w == nil {
		return ErrNotFound
	}
	if w.pending == nil || w.pending.ID != id {
		return ErrPrompt
	}
	w.reply <- answer{text: text, choice: choice}
	if w.pending.Kind == "confirm" && w.activeTool != nil {
		w.phase = "tool"
	} else {
		w.phase = "waiting_model"
	}
	w.pending = nil
	w.emitLocked("prompt_replied", nil)
	return nil
}

// SetModel retires the idle runtime before persisting settings, so the next
// instruction uses the new model.
func (m *Manager) SetModel(name, model string) error {
	b, ok := m.backend.(ModelBackend)
	if !ok {
		return errors.New("backend does not support models")
	}
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()
	if err := b.SetModel(name, model); err != nil {
		return err
	}
	m.clearFailureLocked(name)
	return nil
}

// SetRole retires the idle runtime before persisting the new role, so the next
// instruction rebuilds its prompt and tool set with the new role.
func (m *Manager) SetRole(name, role string) error {
	b, ok := m.backend.(RoleSetter)
	if !ok {
		return errors.New("backend does not support changing roles")
	}
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()
	if err := b.SetRole(name, role); err != nil {
		return err
	}
	if r, ok := m.residentLocked(name); ok {
		// SetRole also rewrites the stored manifest's role; drop the cached spec
		// so the next activation re-reads it. m.mu is held by reserveIdle here.
		r.spec = ""
		m.setResidentLocked(r)
	}
	m.clearFailureLocked(name)
	return nil
}

// SetWorkingDir retires the idle runtime before persisting its workspace, so the
// next instruction rebuilds the runtime without changing process cwd.
func (m *Manager) SetWorkingDir(name, cwd string) error {
	if strings.TrimSpace(cwd) == "" {
		return errors.New("working directory is required")
	}
	if m.isService(name) {
		return errors.New("a service's workspace comes from its manifest; recreate the service to change it")
	}
	dir, err := ResolveWorkingDir(cwd)
	if err != nil {
		return err
	}
	b, ok := m.backend.(WorkingDirSetter)
	if !ok {
		return errors.New("backend does not support changing working directories")
	}
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()
	if err := b.SetWorkingDir(name, dir); err != nil {
		return err
	}
	m.clearFailureLocked(name)
	return nil
}

// Rename retires the idle runtime before renaming the session, so no live worker
// keeps serving under the old name, and moves every cached name-keyed entry to the
// new one: the manager reads a service's kind, identity, spec, and stopped state by
// name, so a rename that only changed the store would leave start/stop answering
// ErrNotFound for both names.
//
// Membership is deliberately unaffected. Groups, mail, and the board address a
// session by its immutable id, so a renamed member keeps its place, its mail, and
// its tasks.
func (m *Manager) Rename(name, newName string) error {
	b, ok := m.backend.(RenameBackend)
	if !ok {
		return errors.New("backend does not support renaming")
	}
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()

	// A rename changes every name-keyed piece of state the manager caches, and
	// none of the identity: group membership, mail routing, and the board address
	// a session by its immutable id, so a renamed member is still that member.
	//
	// The scheduler moves first. It is the one step that can refuse mid-flight,
	// and doing it before the store means a refusal leaves both unchanged.
	if !m.scheduler.Rename(name, newName) {
		return fmt.Errorf("%w: this service is running an activation; wait for it to finish", ErrBusy)
	}
	if err := b.Rename(name, newName); err != nil {
		m.scheduler.Rename(newName, name)
		return err
	}
	m.clearFailureLocked(name)
	m.clearFailureLocked(newName)
	delete(m.entries, name)
	// The row carries its star and trust-all columns across the rename, so the
	// manager's cache follows the name instead of dropping it.
	if m.trustAll[name] {
		delete(m.trustAll, name)
		m.trustAll[newName] = true
	}
	if m.acceptsMail[name] {
		delete(m.acceptsMail, name)
		m.acceptsMail[newName] = true
	}
	if ps, ok := m.remotePeers[name]; ok {
		delete(m.remotePeers, name)
		m.remotePeers[newName] = ps
	}
	if v, ok := m.compactAfter[name]; ok {
		delete(m.compactAfter, name)
		m.compactAfter[newName] = v
	}
	// A rename needs no per-map migration: the record carries its own name, so the
	// move is one delete and one insert and identity, spec, and stopped state all
	// travel with it.
	if r, ok := m.residentLocked(name); ok {
		delete(m.residents, name)
		r.name = newName
		m.setResidentLocked(r)
	}
	// The session's own prompt file travels with its name.
	if err := config.MoveSessionPrompt(name, newName); err != nil {
		m.diag(Diagnostic{Session: newName, Kind: "session", Subject: "prompt", Outcome: "failed",
			Detail: "move session prompt: " + err.Error()})
	}
	return nil
}

// Delete retires the idle runtime before removing the session from storage, so no
// live worker keeps serving a deleted session, and drops the orphaned entry.
func (m *Manager) Delete(name string) error {
	b, ok := m.backend.(DeleteBackend)
	if !ok {
		return errors.New("backend does not support deleting")
	}
	m.mu.Lock()
	sessionID := ""
	if r, ok := m.residentLocked(name); ok {
		sessionID = r.id
	}
	m.mu.Unlock()
	// A session that never became resident still has an id in the directory, and
	// the lead guard below must not depend on residency: look it up when the
	// in-memory resident record has none.
	if sessionID == "" {
		if metas, err := m.backend.List(); err == nil {
			for _, meta := range metas {
				if meta.Name == name {
					sessionID = meta.ID
					break
				}
			}
		}
	}
	// Leading a group is an address other members still hold. Reads tolerate a
	// dangling lead, but silently leaving one behind is worse than asking the
	// operator to decide, so the delete is refused with the way out in the message.
	// `pai service rm` carries the same guard: the CLI writes while serve is off.
	if groups, ok := m.backend.(GroupBackend); ok && sessionID != "" {
		g, in, err := groups.GroupBySession(sessionID)
		switch {
		case err != nil:
			return fmt.Errorf("look up its group: %w", err)
		case in && g.LeadID == sessionID:
			return fmt.Errorf("%s leads group %q; delete the group or choose another lead first", name, g.Name)
		}
	}
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()
	// Work the session held returns to the board instead of vanishing with the
	// row, so another member can pick it up.
	if ts, ok := m.backend.(TaskBackend); ok && sessionID != "" {
		if _, err := ts.OrphanTasksOwnedBy(sessionID, time.Now()); err != nil {
			m.diag(Diagnostic{Session: name, Kind: "board", Outcome: "failed",
				Detail: "release tasks: " + err.Error()})
		}
	}
	if err := b.Delete(name); err != nil {
		return err
	}
	m.clearFailureLocked(name)
	delete(m.entries, name)
	delete(m.trustAll, name)
	delete(m.acceptsMail, name)
	delete(m.remotePeers, name)
	delete(m.compactAfter, name)
	// A deleted session's own prompt file goes with it.
	if err := config.RemoveSessionPrompt(name); err != nil {
		m.diag(Diagnostic{Session: name, Kind: "session", Subject: "prompt", Outcome: "failed",
			Detail: "remove session prompt: " + err.Error()})
	}
	// A deleted session must stop being scheduled; otherwise its timer would wake
	// a name that no longer exists. reserveIdle left m.mu held for this update.
	if _, ok := m.residentLocked(name); ok {
		delete(m.residents, name)
		m.scheduler.Unregister(name)
	}
	return nil
}

// Rewind drops every persisted turn from index keep onward, retiring the idle
// runtime so the next instruction re-prepares from the truncated history.
func (m *Manager) Rewind(name string, keep int, backup *bool) error {
	if keep < 0 {
		return errors.New("keep must be non-negative")
	}
	b, ok := m.backend.(RewindBackend)
	if !ok {
		return errors.New("backend does not support rewinding")
	}
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()
	if err := b.Rewind(name, keep, backup); err != nil {
		return err
	}
	m.clearFailureLocked(name)
	return nil
}

func (m *Manager) Models() ([]string, string, error) {
	if b, ok := m.backend.(ModelBackend); ok {
		return b.Models()
	}
	return nil, "", errors.New("backend does not support models")
}

func (m *Manager) Roles() ([]string, string, error) {
	if b, ok := m.backend.(RoleBackend); ok {
		return b.Roles()
	}
	return nil, "", errors.New("backend does not support roles")
}

// Reasoning returns a session's effective reasoning effort: its in-memory
// override if set, otherwise the backend's configured default.
func (m *Manager) Reasoning(name string) (string, error) {
	m.mu.Lock()
	v := m.reasoning[name]
	m.mu.Unlock()
	if v != "" {
		return v, nil
	}
	if b, ok := m.backend.(ReasoningBackend); ok {
		return b.ReasoningDefault()
	}
	return string(provider.ReasoningEffortNone), nil
}

// SetReasoning stores a per-session reasoning override and retires the idle
// worker so the next run picks it up. The override is in-memory only: it is not
// persisted and is lost when the process restarts.
func (m *Manager) SetReasoning(name, effort string) error {
	switch provider.ReasoningEffort(effort) {
	case provider.ReasoningEffortNone, provider.ReasoningEffortLow, provider.ReasoningEffortMedium, provider.ReasoningEffortHigh:
	default:
		return fmt.Errorf("invalid reasoning effort %q", effort)
	}
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()
	if m.reasoning == nil {
		m.reasoning = make(map[string]string)
	}
	m.reasoning[name] = effort
	return nil
}

// CompactAfter returns the token count at which a session summarizes older turns:
// its own override when set, otherwise the configured default. Zero means the
// session does not compact automatically.
func (m *Manager) CompactAfter(name string) (int, error) {
	m.mu.Lock()
	v, ok := m.compactAfter[name]
	m.mu.Unlock()
	if ok {
		return v, nil
	}
	if b, ok := m.backend.(ContextLimitBackend); ok {
		return b.CompactAfterDefault()
	}
	return 0, nil
}

// SetCompactAfter stores a per-session compaction threshold and retires the idle
// worker so the next run reads it. Zero disables automatic compaction for that
// session; /compact still works on demand.
//
// The value outlives the worker recreated per instruction and is persisted
// through the optional CompactAfterBackend, so a serve restart keeps it.
func (m *Manager) SetCompactAfter(name string, tokens int) error {
	// reserveIdle returns holding m.mu: the map writes below happen under that same
	// lock, and finish releases it. Locking again here would deadlock.
	finish, err := m.reserveIdle(name)
	if err != nil {
		return err
	}
	defer finish()
	if m.compactAfter == nil {
		m.compactAfter = make(map[string]int)
	}
	prev, had := m.compactAfter[name]
	if tokens < 0 {
		// A negative value clears the session's own threshold, which is a
		// different request from setting it to 0: 0 means "never compact", and
		// clearing means "use whatever the configuration says".
		delete(m.compactAfter, name)
		if b, ok := m.backend.(CompactAfterBackend); ok {
			if err := b.SetCompactAfter(name, -1); err != nil {
				if had {
					m.compactAfter[name] = prev
				}
				return err
			}
		}
		return nil
	}
	m.compactAfter[name] = tokens
	if b, ok := m.backend.(CompactAfterBackend); ok {
		if err := b.SetCompactAfter(name, tokens); err != nil {
			if had {
				m.compactAfter[name] = prev
			} else {
				delete(m.compactAfter, name)
			}
			return err
		}
	}
	return nil
}

// HasCompactAfter reports whether the session carries its own compaction
// threshold, so the UI can say "session value" instead of "default".
func (m *Manager) HasCompactAfter(name string) bool {
	_, ok := m.compactAfterOverride(name)
	return ok
}

// compactAfterOverride reports the session's own threshold and whether it has one.
func (m *Manager) compactAfterOverride(name string) (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.compactAfter[name]
	return v, ok
}

func (m *Manager) Snapshot(name string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if w := m.entries[name]; w != nil {
		return w.snapshotLocked(), nil
	}
	for _, s := range m.failures {
		if s.Name == name {
			return cloneSnapshot(s), nil
		}
	}
	return Snapshot{}, ErrNotFound
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.cancel()
	for _, w := range m.entries {
		w.cancel()
	}
	m.mu.Unlock()
	if m.scheduler != nil {
		m.scheduler.Close()
	}
	m.wg.Wait()
	m.mu.Lock()
	defer m.mu.Unlock()
	for ch := range m.activities {
		delete(m.activities, ch)
		close(ch)
	}
	for ch := range m.diagnostics {
		delete(m.diagnostics, ch)
		close(ch)
	}
}

// reserveIdle marks name as changing and retires its idle runtime, so the next
// instruction re-prepares with fresh metadata. On success m.mu is held and the
// caller must call the returned finish (typically deferred) after the backend
// change. The reservation survives releasing mu for the join, so no send can
// start a runtime that would load stale metadata (Send returns ErrBusy).
func (m *Manager) reserveIdle(name string) (func(), error) {
	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		m.mu.Unlock()
		return nil, ErrClosed
	}
	if m.changing[name] {
		m.mu.Unlock()
		return nil, ErrBusy
	}
	w := m.entries[name]
	if w != nil {
		// A chat worker waits in StateAwaiting; a resident service waits in
		// StateSuspended or StateParked. Both are idle enough to retire for a
		// settings change. A pending confirmation still blocks.
		idle := w.state == StateAwaiting || w.state == StateSuspended || w.state == StateParked
		if !idle || w.pending != nil || len(w.tasks) != 0 || len(w.steering) != 0 {
			m.mu.Unlock()
			return nil, ErrBusy
		}
	}
	if m.changing == nil {
		m.changing = make(map[string]bool)
	}
	m.changing[name] = true
	if w != nil {
		w.state = StateStopped
		w.cancel()
		m.mu.Unlock()
		<-w.done
		m.mu.Lock()
	}
	if m.closed || m.ctx.Err() != nil {
		delete(m.changing, name)
		m.mu.Unlock()
		return nil, ErrClosed
	}
	return func() {
		delete(m.changing, name)
		m.mu.Unlock()
	}, nil
}

func validate(text string) error {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return errors.New("instruction is empty")
	}
	line := strings.TrimSpace(text)
	if strings.HasPrefix(line, "/") && !strings.HasPrefix(line, "//") {
		command := strings.Fields(strings.TrimPrefix(line, "/"))
		if len(command) > 0 {
			switch strings.ToLower(command[0]) {
			case "new", "rename":
				return errors.New("session binding commands are unavailable in runner")
			}
		}
	}
	return nil
}

func (m *Manager) clearFailureLocked(name string) {
	for i, s := range m.failures {
		if s.Name == name {
			m.failures = slices.Delete(m.failures, i, i+1)
			return
		}
	}
}

func (m *Manager) rememberFailureLocked(s Snapshot) {
	m.clearFailureLocked(s.Name)
	if len(m.failures) == failureSnapshotLimit {
		m.failures = slices.Delete(m.failures, 0, 1)
	}
	// The queued instructions died with the worker and cannot be delivered.
	s.Queued = 0
	m.failures = append(m.failures, cloneSnapshot(s))
}
