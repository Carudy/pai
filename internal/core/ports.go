// Package core defines the ports the agent loop needs from its host.
//
// It has no dependency on presentation or storage: adapters (tui, webui,
// session, ...) implement these interfaces and cli wires them together. Events
// carried across the Observer port are semantic — styling never crosses it, so
// a different front-end can render the same events differently.
package core

import (
	"errors"
	"io"
	"time"
)

// Version is PAI's version string. Release builds override it at link time with
// -ldflags "-X github.com/Carudy/pai/internal/core.Version=<tag>", so a released
// binary reports the exact tag it was built from. The value here is the fallback
// for local builds (`go build` / `go install`); keep it at the latest release.
var Version = "v0.10.0"

// ErrAborted is returned by a Prompter when the user cancels a prompt (Ctrl+C,
// Ctrl+D) rather than the prompt failing. Callers treat it as a clean stop.
var ErrAborted = errors.New("prompt aborted")

// Kind values for Turn.Kind (and provider.Message.Kind).
const (
	KindInput      = "input"
	KindOutput     = "output"
	KindToolResult = "tool_result"
	KindUserAnswer = "user_answer"
	KindNote       = "note"
	// KindSummary marks a model-written summary that stands in for older turns.
	KindSummary = "summary"
	// KindMail is a message from another session. It rides the user role so the
	// model reads it as speech, but it is deliberately not a turn start: a peer
	// cannot answer the human's question, approve a tool, or consume the
	// keep_turns window.
	KindMail = "mail"
)

// Context override actions: a user's surgery on one turn. Shared vocabulary for
// the store that keeps it, the projection that reports it, and the loop that
// applies it. The transcript is never rewritten — only what a run sends.
const (
	OverrideReplace = "replace"
	OverrideDrop    = "drop"
)

// Turn is one conversation turn, as persisted and replayed.
type Turn struct {
	Role    string // "user" | "assistant"
	Kind    string // see Kind* above
	Content string
	At      time.Time
	// Seq is the turn's dense, 1-based position within its session, assigned by
	// the store. It is a stable identity: turns are only appended or truncated
	// from the tail, so a Seq never shifts. Callers that annotate or edit a turn
	// (context overrides) key on it. Zero means "not persisted yet".
	Seq int
	// Essential marks a turn the user needs preserved: replay never elides it and a
	// summary must keep its content. It is per-turn, revocable, and persisted.
	Essential bool `json:"essential,omitempty"`
	// EventID links a restored user/mail turn to the durable event that produced
	// it. It is internal bookkeeping, not conversation content.
	EventID int64 `json:"-"`
}

// Recorder persists conversation turns. A nil Recorder means "ephemeral".
type Recorder interface {
	AppendTurn(t Turn) error
}

// UsageRecorder is implemented by recorders whose store can also hold token
// accounting: the prompt size a provider reported next to the estimate made for that
// same prompt. The loop type-asserts it, so a recorder that cannot is still valid, and
// the ratio it stores is what calibrates every later estimate (see
// session.Meta.TokenScale).
type UsageRecorder interface {
	SetUsage(reported, estimate int) error
}

// Sessions gives the agent loop control over where the conversation is stored,
// so in-session commands can name a temporary conversation, rename it, or start
// a fresh one. It is nil when no store is configured; the commands then report
// that rather than failing.
type Sessions interface {
	// Persist makes the conversation durable under name, backfilling turns when
	// it was not being stored, and returns the recorder for later turns.
	Persist(name string, turns []Turn) (Recorder, error)
	// New starts a fresh conversation, optionally named, returning its recorder
	// (nil when the new conversation is ephemeral).
	New(name string) (Recorder, error)
	// SetRole updates the stored session's role without changing its history.
	// It errors for an ephemeral conversation or when storage is unavailable, so
	// the caller can report that a change applies to this run only.
	SetRole(role string) error
}

// Mailer delivers a message from the current session to another session. The
// host owns routing: which targets are reachable, how the message is queued, and
// when the target wakes. A nil Mailer means the host cannot deliver session mail;
// the tool reports that rather than failing the run. Delivery never grants trust
// or widens the sender's or receiver's tool set.
type Mailer interface {
	// DeliverMail queues a message and returns how many sessions received a copy
	// (one for an addressed message, one per other member for a group address).
	DeliverMail(to, text string, meta MailMeta) (int, error)
}

// MailMeta is the provenance of one message: the chain of work it belongs to and
// how many cross-session deliveries led to it. The host assigns both from the
// current activation; the model never supplies them, so a sender cannot reset a
// chain it is being asked to stop lengthening.
type MailMeta struct {
	Trace string
	Hops  int
}

// RemoteMailer sends a message to a session on another host by its remote
// address "<session>@<host>". It is separate from Mailer because its addressing
// is explicit and its delivery leaves the host; a host without an address book
// leaves it nil and the remote_mail tool reports that.
type RemoteMailer interface {
	DeliverRemoteMail(from, to, text string, meta MailMeta) (int, error)
}

// Usage is token accounting for a single model call. Cached is the part of Prompt
// the provider served from its prefix cache; it stays 0 for providers that report no
// cache accounting, which a renderer should show as nothing rather than as a miss.
type Usage struct {
	Prompt     int
	Completion int
	Total      int
	Cached     int
}

// ToolCall describes a tool about to run.
type ToolCall struct {
	Name    string // "execute" | "remote" | "websearch" | "read" | "edit" | custom
	Target  string // shell name, SSH host, executable, or file path (empty for websearch)
	Dir     string // for execute/custom CLI, the working directory (empty when unset)
	Detail  string // the command, query, rendered argv, or change summary
	Reason  string // why the model chose it
	Trusted bool   // ran without confirmation
	// Source names where a custom tool definition came from (layer and path). Empty
	// for built-ins; an approval card shows it when present.
	Source string
	// Body is an optional request-body preview for an HTTP tool, rendered before
	// the confirmation so the user reviews what will be sent. Empty otherwise.
	Body string

	// Diff is an optional preview of what a file-modifying tool (edit) is about
	// to change, rendered before the confirmation so the user reviews it. Empty
	// for every other tool.
	Diff string

	// CommandSegments is a chained command's split segments (verbatim, per
	// tool.SplitSegments), so a non-Go UI can render the same breakdown without
	// re-implementing the parser. UntrustedSegments indexes into it.
	CommandSegments []string

	// UntrustedSegments lists the 0-based command-chain segments (per
	// tool.SplitSegments) that are not covered by the trusted list, so a UI can
	// mark which parts need approval. Empty when the command is fully trusted.
	UntrustedSegments []int
}

// ToolResult is the outcome reported after a tool call.
type ToolResult struct {
	OK      bool   // succeeded
	Skipped bool   // user declined to run it
	Message string // one-line status
	Detail  string // optional secondary content (e.g. a search answer/preview)
}

// Observer receives semantic events from the agent loop.
type Observer interface {
	// Agent channel.
	Reason(text string)      // the model's stated reason
	Done(summary string)     // task completed
	Terminate(reason string) // task cannot complete
	Ask(question string)     // about to ask the user
	Awaiting()               // waiting for the next instruction
	Compacting()             // older turns are being summarized into one message
	User(text string)        // echo of the user's input
	Session(name string)     // the conversation's storage changed ("" = ephemeral)

	// Streaming and accounting.
	Reasoning(delta string)
	Usage(u Usage)

	// Tool channel.
	ToolCall(c ToolCall)
	ToolOutput(chunk string)
	ToolResult(r ToolResult)

	// Miscellaneous.
	Notice(text string) // non-fatal warning
	Output(text string) // informational output, e.g. a command's result
	Separator()
}

// Prompter asks the user for input. Implementations may block (line mode) or
// queue asynchronously (TUI with steering).
type Prompter interface {
	Ask(title string) (string, error)
	Confirm(title string) (bool, error)
}

// TrustChoice answers a command confirmation that can also extend trust.
type TrustChoice int

const (
	// TrustDeny does not run the command.
	TrustDeny TrustChoice = iota
	// TrustOnce runs it this time only.
	TrustOnce
	// TrustSession runs it and trusts the flagged command names for this run.
	TrustSession
	// TrustPersist runs it and trusts them for future runs too.
	TrustPersist
)

// CommandConfirmer is an optional Prompter capability: a command confirmation
// that also offers to trust the flagged command names. untrusted holds those
// names (the already-untrusted first words of the command's segments). A
// prompter without it gets a plain Confirm instead, so the UI can offer this
// without every adapter having to.
type CommandConfirmer interface {
	ConfirmCommand(title string, untrusted []string) (TrustChoice, error)
}

// PathConfirmer is the file-tool counterpart: a confirmation that offers to
// trust the directory (dir) containing the file being changed. Like
// CommandConfirmer it is optional, and prompters without it get a plain Confirm.
type PathConfirmer interface {
	ConfirmPath(title, dir string) (TrustChoice, error)
}

// ToolConfirmer is the custom-tool counterpart: a confirmation that offers to
// trust the tool name for this run or future runs. The grant unit is the tool
// name, never the underlying executable or endpoint. persistent is false for a
// project tool (session-only); trustAll is false when the session trust-all
// switch must not auto-approve this definition. It is optional; prompters
// without it get a plain Confirm.
type ToolConfirmer interface {
	ConfirmTool(title string, untrusted []string, persistent, trustAll bool) (TrustChoice, error)
}

// Steerer is an optional Prompter capability: a non-blocking poll for a message
// the user sent while the agent was working, meant to be delivered at the next
// safe point (between steps) rather than only when the agent stops for input.
// The loop type-asserts, so prompters that cannot steer need not implement it.
type Steerer interface {
	Steer() (string, bool)
}

// Logger is the loop's diagnostic sink.
type Logger interface {
	Debugf(format string, a ...any)
	Errorf(format string, a ...any)
}

// WriterFunc adapts a function to io.Writer, so a tool's streamed output can be
// routed through an Observer.
type WriterFunc func([]byte) (int, error)

func (f WriterFunc) Write(p []byte) (int, error) { return f(p) }

var _ io.Writer = WriterFunc(nil)
