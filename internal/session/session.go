// Package session persists chat sessions in pure-Go SQLite
// (modernc.org/sqlite), so the build needs no C toolchain.
//
// Callers never branch on the storage engine. Open takes exclusive, nonblocking
// OS ownership of the entire data directory. Even readers must wait until the
// owning Store is closed. This prevents duplicate session runtimes across
// processes. Process exit (including a crash) releases ownership; the persistent
// sessions.lock file is not a stale lock and must not be removed while a store is
// open.
package session

import (
	crand "crypto/rand"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"time"

	"github.com/Carudy/pai/internal/core"
)

var (
	// ErrNotFound is returned when a session does not exist.
	ErrNotFound = errors.New("session not found")
	// ErrExists is returned when creating or renaming onto a taken name.
	ErrExists = errors.New("session already exists")
)

// Session modes. The store treats the mode as an opaque string shared with
// core, so a service created by the CLI is recognized when `pai serve`
// registers resident sessions.
const (
	ModeChat    = core.ModeChat
	ModeService = core.ModeService
)

// Meta describes a session without loading its turns.
type Meta struct {
	// ID is the immutable identity used by events, watchers, mail, and tasks. It
	// survives a rename; Name stays the display key for turns and CLI commands.
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	Model     string    `json:"model"`
	Cwd       string    `json:"cwd"`
	Title     string    `json:"title,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Turns     int       `json:"turns,omitempty"`

	// Mode is "chat" or "service". State is the last persisted runtime state; a
	// service's NextWake is when the scheduler should wake it.
	Mode     string     `json:"mode,omitempty"`
	State    string     `json:"state,omitempty"`
	NextWake *time.Time `json:"next_wake,omitempty"`

	// PromptTokens and PromptEstimate are the last request's prompt size as the
	// provider reported it, and the size PAI's estimator predicted for that same
	// prompt. Their ratio is how the estimate is calibrated against a real tokenizer;
	// see TokenScale. Zero means no request has reported yet.
	PromptTokens   int `json:"prompt_tokens,omitempty"`
	PromptEstimate int `json:"prompt_estimate,omitempty"`

	// Starred pins a session to the top of the list; favorites sort before others
	// and by most recently starred first. TrustAll records the session's
	// auto-approval toggle, which survives a serve restart.
	Starred  bool `json:"starred,omitempty"`
	TrustAll bool `json:"trust_all,omitempty"`
	// AcceptsMail says this session's inbox accepts remote mail from peers on
	// its host's /api/mailbox. Only a persistent (resident) session can receive
	// it, because only a resident session consumes durable events.
	AcceptsMail bool `json:"accepts_mail,omitempty"`
	// RemotePeers is the subset of peers.toml hosts this session may send
	// remote_mail to. Empty means remote mail is off for the session (no tool,
	// no host list in its prompt).
	RemotePeers []string `json:"remote_peers,omitempty"`

	// CompactAfter is the session's own compaction threshold in estimated tokens
	// when it has one: 0 means never compact automatically, positive is the size.
	// Nil means no override, so the configured default applies. It survives a
	// serve restart like TrustAll.
	CompactAfter *int `json:"compact_after,omitempty"`
}

// TokenScale converts PAI's token estimate into the provider's accounting, learned
// from the last request (reported / estimated for the same prompt). It returns 1 when
// there is nothing to learn from, and is clamped so one odd report cannot move a
// budget by more than a factor of two.
func (m Meta) TokenScale() float64 {
	if m.PromptTokens <= 0 || m.PromptEstimate <= 0 {
		return 1
	}
	scale := float64(m.PromptTokens) / float64(m.PromptEstimate)
	return min(max(scale, 0.5), 2)
}

// Session is metadata plus turns, oldest first.
type Session struct {
	Meta  Meta
	Turns []core.Turn
	// Overrides is the user's context surgery keyed by Turn.Seq; nil when none.
	// It changes only what a runtime sends, never the stored turn.
	Overrides map[int]Override
}

// Override is a user's surgery on one stored turn, keyed by Turn.Seq. The turn
// itself is never rewritten.
type Override struct {
	Seq     int
	Action  string // core.OverrideReplace | core.OverrideDrop
	Content string // replacement text for OverrideReplace; empty for OverrideDrop
}

// nameRe restricts session names so they stay portable identifiers: Unicode
// letters and digits from any script, plus . _ -, at most 64 runes. Spaces and
// path separators are excluded because a name is also a CLI argument and a URL
// segment; the ASCII punctuation keeps generated names and the
// "<name>.rewind-backup" convention valid.
var nameRe = regexp.MustCompile(`^[\p{L}\p{M}\p{N}._-]{1,64}$`)

// ValidName reports whether name can be used as a session name.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// NewName returns an auto-generated, collision-unlikely session name.
func NewName() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	suffix := make([]byte, 4)
	for i := range suffix {
		suffix[i] = alphabet[rand.IntN(len(alphabet))]
	}
	return time.Now().Format("20060102-150405") + "-" + string(suffix)
}

// newID returns an immutable session identity. crypto/rand.Text is opaque,
// unguessable, and has no storage or decoding requirements; it is not a name.
func newID() string { return crand.Text() }

// validate returns an error if name is not usable.
func validate(name string) error {
	if !ValidName(name) {
		return fmt.Errorf("invalid session name %q (allowed: letters (any script), digits, . _ -)", name)
	}
	return nil
}

// Recorder appends turns to one session, implementing core.Recorder.
type Recorder struct {
	store Store
	name  string
}

// NewRecorder returns a core.Recorder writing to the named session.
func NewRecorder(store Store, name string) *Recorder {
	return &Recorder{store: store, name: name}
}

func (r *Recorder) AppendTurn(t core.Turn) error { return r.store.Append(r.name, t) }

// HasTurnEvent reports whether this session already recorded the turn produced
// by a durable event.
func (r *Recorder) HasTurnEvent(eventID int64) (bool, error) {
	if eventID == 0 {
		return false, nil
	}
	return r.store.HasTurnEvent(r.name, eventID)
}

// SetUsage records the last request's token accounting, which is what calibrates the
// token estimate (see Meta.TokenScale).
func (r *Recorder) SetUsage(reported, estimate int) error {
	return r.store.SetUsage(r.name, reported, estimate)
}

var (
	_ core.Recorder      = (*Recorder)(nil)
	_ core.UsageRecorder = (*Recorder)(nil)
)
