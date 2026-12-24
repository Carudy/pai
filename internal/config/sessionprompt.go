package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/Carudy/pai/internal/paths"
)

// SessionPrompt is one session's own prompt addition: text folded into the
// frozen head (instructions that hold for the whole session) and an optional
// short note put in the per-turn tail. It lives in its own file under the
// user's config directory, so it is personal configuration, not repo content,
// and it follows the session name on rename.
type SessionPrompt struct {
	Head string `toml:"head"`
	Tail string `toml:"tail"`
}

const (
	// MaxSessionPromptHead bounds the head addition: it is paid once per worker
	// but cached, and an unbounded blob would bloat every request anyway.
	MaxSessionPromptHead = 8 << 10
	// MaxSessionPromptTail bounds the per-turn addition, which is paid on every
	// turn, so it must stay short.
	MaxSessionPromptTail = 1 << 10
)

// SessionPromptsDir is where per-session prompt files live:
// <config dir>/prompts/sessions, beside prompts/role-extra.toml (the grouped
// prompt directory). Empty when the config directory is unknown.
func SessionPromptsDir() string {
	d := paths.ConfigDir()
	if d == "" {
		return ""
	}
	return filepath.Join(d, "prompts", "sessions")
}

// legacySessionPromptPath is where per-session prompt files lived before the
// sessions/ subdirectory existed: <config dir>/prompts/<name>.toml. It is read
// as a fallback so an existing file keeps working; "role-extra" is reserved
// for prompts/role-extra.toml and never treated as a legacy session file.
func legacySessionPromptPath(name string) string {
	d := paths.ConfigDir()
	if d == "" || !validSessionFile(name) || name == "role-extra" {
		return ""
	}
	return filepath.Join(d, "prompts", name+".toml")
}

// validSessionFile reports whether name can be a session (and so a prompt
// file) name: no path separators, no dot segments, bounded.
func validSessionFile(name string) bool {
	if name == "" || len(name) > 128 || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return false
	}
	return filepath.Base(name) == name
}

// SessionPromptPath returns the prompt file for a session name, or "" when
// the config directory is unknown.
func SessionPromptPath(name string) string {
	dir := SessionPromptsDir()
	if dir == "" || !validSessionFile(name) {
		return ""
	}
	return filepath.Join(dir, name+".toml")
}

// LoadSessionPrompt reads a session's prompt addition. A missing or invalid
// file is no addition (never an error that could break a run); oversized text
// is truncated to the limits with a visible marker.
func LoadSessionPrompt(name string) SessionPrompt {
	path := SessionPromptPath(name)
	if path == "" {
		return SessionPrompt{}
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if old := legacySessionPromptPath(name); old != "" {
			data, err = os.ReadFile(old)
		}
	}
	if err != nil {
		return SessionPrompt{}
	}
	var sp SessionPrompt
	if _, err := toml.Decode(string(data), &sp); err != nil {
		return SessionPrompt{}
	}
	return clampSessionPrompt(sp)
}

func clampSessionPrompt(sp SessionPrompt) SessionPrompt {
	sp.Head = strings.TrimSpace(sp.Head)
	sp.Tail = strings.TrimSpace(sp.Tail)
	if len(sp.Head) > MaxSessionPromptHead {
		sp.Head = strings.ToValidUTF8(sp.Head[:MaxSessionPromptHead], "") + "\n…(truncated)"
	}
	if len(sp.Tail) > MaxSessionPromptTail {
		sp.Tail = strings.ToValidUTF8(sp.Tail[:MaxSessionPromptTail], "") + "\n…(truncated)"
	}
	return sp
}

// SaveSessionPrompt writes a session's prompt addition. An empty head and tail
// removes the file instead of leaving an empty one behind.
func SaveSessionPrompt(name string, sp SessionPrompt) error {
	if !validSessionFile(name) {
		return fmt.Errorf("invalid session name %q", name)
	}
	path := SessionPromptPath(name)
	if path == "" {
		return errors.New("cannot determine the config directory")
	}
	sp.Head = strings.TrimSpace(sp.Head)
	sp.Tail = strings.TrimSpace(sp.Tail)
	if len(sp.Head) > MaxSessionPromptHead {
		return fmt.Errorf("head addition is %d bytes; the limit is %d", len(sp.Head), MaxSessionPromptHead)
	}
	if len(sp.Tail) > MaxSessionPromptTail {
		return fmt.Errorf("tail addition is %d bytes; the limit is %d", len(sp.Tail), MaxSessionPromptTail)
	}
	if sp.Head == "" && sp.Tail == "" {
		return RemoveSessionPrompt(name)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# PAI session prompt for " + name + ".\n")
	b.WriteString("# head = instructions for the whole session (frozen head, cached)\n")
	b.WriteString("# tail = an optional short note repeated each turn\n\n")
	if err := toml.NewEncoder(&b).Encode(sp); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

// RemoveSessionPrompt deletes a session's prompt file; a missing file is not
// an error.
func RemoveSessionPrompt(name string) error {
	path := SessionPromptPath(name)
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if old := legacySessionPromptPath(name); old != "" {
		if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// MoveSessionPrompt renames a session's prompt file. A missing file is not an
// error, so rename works for sessions with no prompt addition.
func MoveSessionPrompt(oldName, newName string) error {
	src, dst := SessionPromptPath(oldName), SessionPromptPath(newName)
	if src == "" || dst == "" || src == dst {
		return nil
	}
	moved := false
	if _, err := os.Stat(src); err == nil {
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		moved = true
	}
	if oldSrc, oldDst := legacySessionPromptPath(oldName), legacySessionPromptPath(newName); oldSrc != "" && oldDst != "" {
		if _, err := os.Stat(oldSrc); err == nil {
			if err := os.Rename(oldSrc, oldDst); err != nil {
				return err
			}
			moved = true
		}
	}
	_ = moved
	return nil
}
