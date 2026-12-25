package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/provider"
	"github.com/Carudy/pai/internal/role"
)

type answer struct {
	text    string
	choice  core.TrustChoice
	aborted bool
}
type worker struct {
	m          *Manager
	name       string
	workingDir string
	model      string
	lastUsed   time.Time
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	// The chat input queue. It is a slice rather than a channel so the snapshot
	// can list it and the user can edit or delete a row; wake is the signal that
	// work arrived. Callers that mutate it hold m.mu.
	tasks         []queuedItem
	steering      []queuedItem
	queueSeq      int64
	queueCap      int
	wake          chan struct{}
	rt            *role.Runtime
	state         string
	phase         string
	reasoning     string
	usage         core.Usage
	totalUsage    core.Usage
	usageCalls    int
	rounds        int // model replies since the current instruction arrived
	longWarned    bool
	contextTokens int      // compaction trigger from config; 0 = disabled
	cfgTrusted    []string // config trusted_cmds as of the last prepare, for the probe gate
	activeTool    *core.ToolCall
	toolStarted   time.Time
	toolMs        int64 // cumulative tool wall time in this worker runtime
	toolCalls     int   // finished tool calls in this worker runtime
	failure       string
	instruction   bool
	abortPrompts  bool
	latestTool    *core.ToolCall
	pending       *Prompt
	reply         chan answer
	subs          map[chan Event]struct{}

	// Service mode. mode is "" for chat; a service worker keeps the runtime
	// alive across wakes and blocks in RunService. inbox is the worker side of
	// the scheduler; activation carries the end of one wake back to Activate.
	mode      string
	sessionID string
	inbox     *ServiceInbox
	parked    bool // waiting for a human answer; suppress the report heartbeat
	// softRetries counts consecutive soft (model/transport) failures; a success
	// resets it. It is the retry budget for the service, separate from events.
	softRetries int
	// groupDirty asks Activate to retire this worker so its next preparation
	// rebuilds the frozen prompt head (roster, shared goal, group tools). A group
	// write sets it; only Activate consumes it, because that is the one point where
	// the worker is known to be between activations.
	groupDirty bool
	ready      chan struct{}
	readyErr   error
	activation chan serviceResult
}

func (w *worker) run() {
	defer w.m.wg.Done()
	defer w.finishRun()
	cfg, p, rec, history, cleanup, meta, cwd, err := w.prepare()
	if cleanup != nil {
		defer cleanup()
	}
	if err == nil && w.ctx.Err() == nil {
		copyCfg := *cfg
		if v := w.reasoningOverride(); v != "" {
			copyCfg.ReasoningEffort = provider.ReasoningEffort(v)
		}
		// A session whose model holds more or less context says so here; the
		// configured value is only the default for sessions with no opinion.
		if v, ok := w.m.compactAfterOverride(w.name); ok {
			copyCfg.Context.SummarizeAfterTokens = v
		}
		rt := &role.Runtime{WorkingDir: cwd, SessionBirth: meta.CreatedAt, TokenScale: meta.TokenScale, Provider: p, Recorder: rec, Observer: observer{w}, Prompter: w, Logger: w, Interactive: true, SessionName: w.name, Mailer: sessionMailer{m: w.m, from: w.name}}
		rt.RemoteHosts = w.m.SetRemoteMailer(rt, w.name)
		if archiver, ok := w.m.backend.(ArchiveBackend); ok {
			rt.ArchiveDir = archiver.ArchiveDir(w.name)
		}
		// The board is for work that outlives one activation. A solo session gets
		// one too, so a compaction can restate what is still open instead of
		// trusting the note; the host decides whether it has a scope to offer.
		if _, ok := w.m.backend.(BoardBackend); ok {
			rt.Tasks = sessionTasks{m: w.m, from: w.name}
		}
		w.m.mu.Lock()
		// The board tools address a session by its immutable id, so a chat worker
		// records it too: without this a solo session's own board is unreachable even
		// though the port is bound.
		w.sessionID = meta.ID
		if meta.ID != "" {
			// m.mu is already held above: this block used to lock again, and Go's
			// mutex is not reentrant, so the first message of a chat session with an
			// id deadlocked this worker and froze the whole manager with it.
			// Presence is the board's address; it carries no residency, because a
			// chat-only session has no wake and must not look schedulable.
			if r, ok := w.m.residentLocked(w.name); ok {
				r.id = meta.ID
				w.m.setResidentLocked(r)
			} else {
				w.m.setResidentLocked(resident{name: w.name, id: meta.ID})
			}
		}
		w.rt = rt
		// Seed the conversation's grants, so a command the user already trusted for
		// this session does not ask again just because the runtime was retired.
		rt.TrustedCmds = w.m.commandTrustLocked(w.name)
		rt.TrustedTools = w.m.toolTrustLocked(w.name)
		w.model = copyCfg.DefaultModel
		w.workingDir = cwd
		w.contextTokens = copyCfg.Context.SummarizeAfterTokens
		if w.state != StateStopped {
			w.state = StateBusy
			w.phase = "waiting_model"
			w.emitLocked(StateBusy, nil)
		}
		w.m.mu.Unlock()
		text, takeErr := w.takeTask(w.ctx)
		if takeErr != nil {
			err = takeErr
		} else {
			err = role.Run(w.ctx, &copyCfg, rt, history, text)
		}
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		w.m.mu.Lock()
		w.failure = err.Error()
		w.emitLocked("error", err.Error())
		w.m.mu.Unlock()
	}
}

// prepare resolves the backend resources shared by a chat run and a service
// activation. The caller owns cleanup.
func (w *worker) prepare() (*config.UserConfig, provider.Provider, core.Recorder, []provider.Message, func(), Meta, string, error) {
	var (
		cfg     *config.UserConfig
		p       provider.Provider
		rec     core.Recorder
		history []provider.Message
		cleanup func()
		meta    Meta
		err     error
	)
	if b, ok := w.m.backend.(WorkspaceBackend); ok {
		cfg, p, rec, history, cleanup, meta, err = b.PrepareWorkspace(w.name, w.workingDir)
	} else {
		cfg, p, rec, history, cleanup, err = w.m.backend.Prepare(w.name)
	}
	if err == nil && (cfg == nil || p == nil) {
		err = errors.New("backend returned incomplete runtime")
	}
	return cfg, p, rec, history, cleanup, meta, meta.Cwd, err
}

// finishRun is the one cleanup path for both modes. It closes the worker's
// events and removes it from the manager's entries.
func (w *worker) finishRun() {
	w.cancel()
	w.m.mu.Lock()
	w.state = StateStopped
	w.phase = "stopped"
	w.activeTool = nil
	w.latestTool = nil
	w.pending = nil
	w.emitLocked(StateStopped, nil)
	for ch := range w.subs {
		delete(w.subs, ch)
		close(ch)
	}
	if w.failure != "" {
		w.m.rememberFailureLocked(w.snapshotLocked())
	}
	delete(w.m.entries, w.name)
	close(w.done)
	w.m.mu.Unlock()
}

func (w *worker) snapshotLocked() Snapshot {
	s := Snapshot{Name: w.name, Model: w.model, State: w.state, Queued: len(w.tasks) + len(w.steering), QueuedItems: w.queuedItemsLocked(), Error: w.failure}
	s.Phase = w.phase
	s.Reasoning = w.reasoning
	s.TrustAll = w.m.trustAll[w.name]
	s.AcceptsMail = w.m.acceptsMail[w.name]
	if ps := w.m.remotePeers[w.name]; len(ps) > 0 {
		s.RemotePeers = append([]string(nil), ps...)
	}
	s.TrustedCmds = w.m.commandTrustLocked(w.name)
	s.TrustedTools = w.m.toolTrustLocked(w.name)
	s.Usage, s.TotalUsage, s.UsageCalls = w.usage, w.totalUsage, w.usageCalls
	s.ContextTokens = w.contextTokens
	if w.activeTool != nil {
		s.ActiveTool = cloneToolCall(w.activeTool)
		// While a confirmation waits on the reader the tool is not running: the
		// clock starts when the answer arrives, so the wait is not billed to it.
		if w.pending == nil {
			s.ToolMs = w.toolMs + time.Since(w.toolStarted).Milliseconds()
		} else {
			s.ToolMs = w.toolMs
		}
	} else {
		s.ToolMs = w.toolMs
	}
	s.ToolCalls = w.toolCalls
	s.Pending = clonePrompt(w.pending)
	if w.pending != nil {
		if w.pending.Kind == "confirm" {
			s.Phase = "waiting_approval"
		} else {
			s.Phase = "waiting_question"
		}
	}
	return s
}

// reasoningOverride returns the session's in-memory reasoning effort, or "" when
// it has none (the run then keeps the configured default).
func (w *worker) reasoningOverride() string {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	return w.m.reasoning[w.name]
}

func (w *worker) Compacting() {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	// The summarizer call does not stream, so without this event the client would
	// sit on the previous phase until the compaction finished.
	w.phase = "compacting"
	w.emitLocked("compacting", nil)
}

func (w *worker) Awaiting() {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	w.instruction = true
	w.latestTool = nil
	w.activeTool = nil
	w.phase = "awaiting"
	w.abortPrompts = false
	if w.state != StateStopped {
		w.state = StateAwaiting
	}
	w.emitLocked(StateAwaiting, nil)
}
func (w *worker) Ask(title string) (string, error) {
	w.m.mu.Lock()
	instruction := w.instruction
	w.instruction = false
	w.m.mu.Unlock()
	if !instruction {
		a, err := w.prompt("ask", title, nil, "", true)
		return a.text, err
	}
	text, takeErr := w.takeAny(w.ctx)
	if takeErr != nil {
		return "", core.ErrAborted
	}
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	if w.ctx.Err() != nil {
		return "", core.ErrAborted
	}
	w.state = StateBusy
	w.phase = "waiting_model"
	w.activeTool = nil
	w.emitLocked(StateBusy, nil)
	return text, nil
}
func (w *worker) prompt(kind, title string, untrusted []string, target string, persist bool) (answer, error) {
	w.m.mu.Lock()
	tool := w.latestTool
	w.latestTool = nil // A tool can belong to only its immediately following prompt.
	if w.ctx.Err() != nil || w.abortPrompts {
		w.m.mu.Unlock()
		return answer{}, core.ErrAborted
	}
	if kind == "ask" {
		w.activeTool = nil
		w.phase = "waiting_model"
	}
	w.m.sequence++
	w.pending = &Prompt{ID: fmt.Sprint(w.m.sequence), Kind: kind, Title: title, TrustTarget: target, Persist: persist}
	if kind == "confirm" {
		w.pending.Tool = cloneToolCall(tool)
	}
	if len(untrusted) > 0 {
		w.pending.Untrusted = append([]string(nil), untrusted...)
	}
	ch := make(chan answer, 1)
	w.reply = ch
	w.emitLocked("prompt", *w.pending)
	w.m.mu.Unlock()
	var a answer
	select {
	case a = <-ch:
	case <-w.ctx.Done():
		a.aborted = true
	}
	w.m.mu.Lock()
	if w.reply == ch {
		w.pending = nil
		w.reply = nil
	}
	// The clock starts when the answer arrives, not when the tool was announced:
	// waiting on the reader is not the machine working.
	if w.activeTool != nil {
		w.toolStarted = time.Now()
	}
	w.m.mu.Unlock()
	if a.aborted {
		return a, core.ErrAborted
	}
	return a, nil
}
func (w *worker) Confirm(title string) (bool, error) {
	if w.approved() {
		return true, nil
	}
	a, err := w.prompt("confirm", title, nil, "", true)
	return a.choice != core.TrustDeny, err
}

// approved reports whether the session is in trust-all mode, in which every
// confirmation is granted without asking. The flag lives on the manager keyed by
// session name, so it outlives the worker that is recreated between instructions.
func (w *worker) approved() bool {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	return w.m.trustAll[w.name]
}

// ConfirmCommand implements core.CommandConfirmer: a command confirmation that
// also offers to trust the flagged command names for this run or future runs.
func (w *worker) ConfirmCommand(title string, untrusted []string) (core.TrustChoice, error) {
	if w.approved() {
		return core.TrustOnce, nil
	}
	a, err := w.prompt("confirm", title, untrusted, "command", true)
	if err != nil {
		return core.TrustDeny, err
	}
	// The loop applies the choice to its own runtime, which any settings change
	// retires; the answer was about this conversation, so record it here too.
	if a.choice == core.TrustSession || a.choice == core.TrustPersist {
		w.m.grantCommandTrust(w.name, untrusted)
	}
	return a.choice, err
}

// ConfirmPath implements core.PathConfirmer: a file confirmation that also offers
// to trust the containing directory.
func (w *worker) ConfirmPath(title, dir string) (core.TrustChoice, error) {
	if w.approved() {
		return core.TrustOnce, nil
	}
	a, err := w.prompt("confirm", title, []string{dir}, "path", true)
	if err != nil {
		return core.TrustDeny, err
	}
	return a.choice, nil
}

// ConfirmTool implements core.ToolConfirmer: a custom-tool confirmation that
// also offers to trust the tool name. The manager records the grant so a
// runtime recreated for the next instruction keeps it. trustAll is false for
// project tools, which the session's trust-all switch must not auto-approve.
func (w *worker) ConfirmTool(title string, untrusted []string, persistent, trustAll bool) (core.TrustChoice, error) {
	if trustAll && w.approved() {
		return core.TrustOnce, nil
	}
	a, err := w.prompt("confirm", title, untrusted, "tool", persistent)
	if err != nil {
		return core.TrustDeny, err
	}
	if a.choice == core.TrustSession || a.choice == core.TrustPersist {
		w.m.grantToolTrust(w.name, untrusted)
	}
	return a.choice, nil
}
func (w *worker) Steer() (string, bool) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	if len(w.steering) == 0 {
		return "", false
	}
	it := w.steering[0]
	w.steering = w.steering[1:]
	return it.Text, true
}
func (w *worker) Reason(s string)    { w.modelPhase("reason", s) }
func (w *worker) Done(s string)      { w.finish("done", s) }
func (w *worker) Terminate(s string) { w.finish("terminate", s) }

func (w *worker) finish(kind, s string) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	w.phase = "awaiting"
	w.activeTool = nil
	w.latestTool = nil
	w.emitLocked(kind, s)
}

func (w *worker) modelPhase(kind string, data any) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	// Usage ends provider streaming, not the action or the whole run.
	if w.activeTool == nil {
		w.phase = "waiting_model"
		if kind == "reasoning" {
			w.phase = "reasoning"
		}
	}
	w.emitLocked(kind, data)
}
func (w *worker) AskEvent(s string) { w.emit("ask", s) }
func (w *worker) User(s string) {
	w.m.mu.Lock()
	// A new instruction starts a new turn, so the round count is per instruction,
	// not per session: it answers "is this one taking too long", not "how much
	// has this session cost".
	w.rounds = 0
	w.longWarned = false
	w.m.mu.Unlock()
	w.emit("user", s)
}

// longTurnRounds is where a turn is reported as long. One session measured here
// spent 82% of its rounds in 13 of 35 instructions, and nothing in the harness
// noticed while it happened; a diagnostic line is the cheapest way to see which
// instructions do that without changing how the loop behaves.
const longTurnRounds = 25

func (w *worker) Session(s string) { w.emit("session", s) }
func (w *worker) Reasoning(s string) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	w.reasoning += s
	if len(w.reasoning) > reasoningLimit {
		start := len(w.reasoning) - reasoningLimit
		// Don't split a UTF-8 token when retaining a bounded tail.
		for start < len(w.reasoning) && w.reasoning[start]&0xc0 == 0x80 {
			start++
		}
		w.reasoning = w.reasoning[start:]
	}
	if w.activeTool == nil {
		w.phase = "reasoning"
	}
	w.emitLocked("reasoning", s)
}
func (w *worker) Usage(u core.Usage) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	// Count observer reports once at the source, never during snapshot replay.
	w.usage = u
	w.totalUsage.Prompt += u.Prompt
	w.totalUsage.Completion += u.Completion
	w.totalUsage.Total += u.Total
	w.totalUsage.Cached += u.Cached
	w.usageCalls++
	w.rounds++
	if w.rounds >= longTurnRounds && !w.longWarned {
		w.longWarned = true
		w.m.diagLocked(Diagnostic{Session: w.name, Kind: "turn", Subject: "rounds", Outcome: "long",
			Detail: fmt.Sprintf("%d", w.rounds)})
	}
	if w.activeTool == nil {
		w.phase = "waiting_model"
	}
	if u.Prompt != 0 || u.Completion != 0 || u.Total != 0 {
		// One line per reported call: the operator can audit model spend without
		// reading the transcript. A provider that reports nothing stays silent.
		detail := fmt.Sprintf("in %d, out %d", u.Prompt, u.Completion)
		if u.Cached > 0 {
			detail += fmt.Sprintf(" (cached %d)", u.Cached)
		}
		w.m.diagLocked(Diagnostic{Session: w.name, Kind: "model", Subject: w.model, Outcome: "usage", Detail: detail})
	}
	w.emitLocked("usage", u)
}
func (w *worker) ToolCall(c core.ToolCall) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	w.latestTool = cloneToolCall(&c)
	active := c
	w.activeTool = &active
	// The wall clock, not the model's: the question this answers is whether time
	// went to a slow command or a slow reply, and only the host knows the former.
	w.toolStarted = time.Now()
	w.phase = "tool"
	w.emitLocked("tool_call", c)
}
func (w *worker) ToolOutput(s string) { w.emit("tool_output", s) }
func (w *worker) ToolResult(r core.ToolResult) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	// One diagnostic per finished tool: its name, how long it held the step, and
	// its outcome. Without it a slow session is indistinguishable from a slow
	// model, which is the first thing an operator needs to know.
	if w.activeTool != nil {
		outcome := "ok"
		switch {
		case r.Skipped:
			outcome = "skipped"
		case !r.OK:
			outcome = "failed"
		}
		dur := time.Since(w.toolStarted)
		w.toolMs += dur.Milliseconds()
		w.toolCalls++
		w.m.diagLocked(Diagnostic{Session: w.name, Kind: "tool", Subject: w.activeTool.Name, Outcome: outcome,
			Detail: dur.Round(time.Millisecond).String()})
	}
	w.latestTool = nil
	w.activeTool = nil
	w.phase = "waiting_model"
	w.emitLocked("tool_result", r)
}
func (w *worker) Notice(s string) { w.emit("notice", s) }
func (w *worker) Output(s string) { w.emit("output", s) }
func (w *worker) Separator()      { w.emit("separator", nil) }

// Debugf forwards the parser's bounded format-error diagnostics to the operator
// log. The full model output stays out of diagnostics; the notice in the
// transcript already carries a tail, and the debug lines name the finish reason,
// byte count, and token counts needed to tell a limit from a dropped stream.
func (w *worker) Debugf(f string, a ...any) {
	msg := fmt.Sprintf(f, a...)
	if !strings.HasPrefix(msg, "[Format Error") && !strings.HasPrefix(msg, "[Format Retry") &&
		!strings.HasPrefix(msg, "[Format Repair") && !strings.HasPrefix(msg, "[Format Feedback") {
		return
	}
	outcome := "format error"
	switch {
	case strings.HasPrefix(msg, "[Format Repair"):
		// A repair kept the answer, so this is a note about the model's habits,
		// not a failure the operator has to fix.
		outcome = "format repaired"
	case strings.HasPrefix(msg, "[Format Feedback"):
		// The guidance the model was handed to correct its reply.
		outcome = "format feedback"
	}
	msg = strings.Join(strings.Fields(msg), " ")
	w.m.diag(Diagnostic{Session: w.name, Kind: "model", Outcome: outcome,
		Detail: boundedPayloadLimit(msg, 1200, "format error")})
}
func (w *worker) Errorf(f string, a ...any) { w.emit("notice", fmt.Sprintf(f, a...)) }

// Observer and Prompter have incompatible Ask methods, so the observer delegates
// every other method to the worker and overrides only the semantic Ask event.
type observer struct{ *worker }

func (o observer) Ask(s string) { o.AskEvent(s) }

var _ core.Observer = observer{}
var _ core.Prompter = (*worker)(nil)
var _ core.Steerer = (*worker)(nil)
