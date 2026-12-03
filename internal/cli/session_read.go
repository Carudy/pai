package cli

// Read-only transcript commands: tail, grep, export.
//
// They exist because the question "what did that session actually say" is asked
// far more often than any write, and answering it used to mean hand-written SQL
// against sessions.db. They never write: while `pai serve` holds the store's
// exclusive lock they read through the server instead, exactly like `list` and
// `show` (see readSource).

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Carudy/pai/internal/conn"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/session"
	"github.com/Carudy/pai/internal/tui"
)

// readPage bounds one fetch. The server accepts up to 200 per history request,
// so this is both the local slice size and the remote page size.
const readPage = 200

// transcript is the read-only view both paths provide: a total and a window.
//
// The two sources have different shapes — the local store hands over every turn
// at once, the server hands over one window per request — so the commands are
// written against this interface and never against either.
type transcript interface {
	Total() int
	// Read returns turns [offset, offset+limit), clamped to the range.
	Read(ctx context.Context, offset, limit int) ([]core.Turn, error)
}

// localTranscript reads a session that the local store already loaded.
type localTranscript struct{ turns []core.Turn }

func (t localTranscript) Total() int { return len(t.turns) }

func (t localTranscript) Read(_ context.Context, offset, limit int) ([]core.Turn, error) {
	start := min(max(0, offset), len(t.turns))
	end := min(len(t.turns), start+max(0, limit))
	return t.turns[start:end], nil
}

// remoteTranscript pages a running server's history endpoint.
type remoteTranscript struct {
	client *conn.Client
	name   string
	total  int
}

func (t remoteTranscript) Total() int { return t.total }

func (t remoteTranscript) Read(ctx context.Context, offset, limit int) ([]core.Turn, error) {
	if limit <= 0 || offset >= t.total {
		return nil, nil
	}
	h, err := t.client.History(ctx, t.name, offset, min(limit, readPage))
	if err != nil {
		return nil, err
	}
	out := make([]core.Turn, len(h.Turns))
	for i, turn := range h.Turns {
		out[i] = turn.Turn
	}
	return out, nil
}

// openTranscript resolves the read source the same way `list`/`show` do: the
// store when it is free, the server when `pai serve` owns it.
func openTranscript(ctx context.Context, name string, stdout io.Writer, log *tui.Logger) (transcript, func(), bool) {
	store, client, ok := readSource(log)
	if !ok {
		return nil, nil, false
	}
	if client != nil {
		// Total comes from the history header; one call is the existence check.
		h, err := client.History(ctx, name, 0, 1)
		if err != nil {
			log.Errorf("Error: %v\n", err)
			return nil, func() {}, false
		}
		return remoteTranscript{client: client, name: name, total: h.Total}, func() {}, true
	}
	sess, err := store.Get(name)
	if err != nil {
		store.Close()
		log.Errorf("Error: %v\n", err)
		return nil, nil, false
	}
	return localTranscript{turns: sess.Turns}, func() { store.Close() }, true
}

// parseReadArgs splits a read command's arguments into positionals and flags.
// Flags may come before or after a positional, like every other subcommand here,
// and `--flag=value` is accepted alongside `--flag value`.
//
// It returns the positionals in order rather than one named slot: `tail` and
// `export` take a session name, while `grep` takes a pattern and an optional
// session, and forcing both through one field made the caller's code a puzzle.
func parseReadArgs(args []string, flags map[string]*string, bools map[string]*bool) (positional []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}
		key, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if b, ok := bools[key]; ok {
			*b = true
			continue
		}
		dst, ok := flags[key]
		if !ok {
			return positional, fmt.Errorf("unknown flag %q", arg)
		}
		if !hasValue {
			i++
			if i >= len(args) {
				return positional, fmt.Errorf("flag %q needs a value", arg)
			}
			value = args[i]
		}
		*dst = value
	}
	return positional, nil
}

// sessionTail prints the last turns in full. `show` clips every turn to a table
// row and stops at 20; this is for reading what was actually said, so nothing is
// clipped and the count is the caller's.
func sessionTail(ctx context.Context, args []string, stdout io.Writer, log *tui.Logger) int {
	count := "10"
	positional, err := parseReadArgs(args, map[string]*string{"n": &count, "lines": &count, "limit": &count}, nil)
	if err != nil {
		log.Errorf("Error: %v\n", err)
		return 1
	}
	if len(positional) != 1 {
		log.Errorf("Usage: pai session tail <name> [-n 10]\n")
		return 1
	}
	name := positional[0]
	n := 10
	if _, err := fmt.Sscanf(count, "%d", &n); err != nil || n < 1 {
		log.Errorf("Error: -n needs a positive count, not %q\n", count)
		return 1
	}

	src, done, ok := openTranscript(ctx, name, stdout, log)
	if !ok {
		return 1
	}
	defer done()
	total := src.Total()
	offset := max(0, total-n)
	turns, err := src.Read(ctx, offset, n)
	if err != nil {
		log.Errorf("Error: %v\n", err)
		return 1
	}
	if offset > 0 {
		fmt.Fprintf(stdout, "… %d earlier turn(s) omitted; -n %d for all of them …\n", offset, total)
	}
	writeTurns(stdout, turns, offset)
	return 0
}

// writeTurns renders turns for reading: a header line per turn, then the content
// verbatim. A stored turn is markdown or JSON, so it is written as-is rather than
// reformatted.
func writeTurns(w io.Writer, turns []core.Turn, offset int) {
	for i, t := range turns {
		seq := t.Seq
		if seq == 0 {
			seq = offset + i + 1
		}
		stamp := ""
		if !t.At.IsZero() {
			stamp = "  " + t.At.Format("2006-01-02 15:04:05")
		}
		mark := ""
		if t.Essential {
			mark = "  ★ essential"
		}
		fmt.Fprintf(w, "── %d · %s · %s%s%s ──\n%s\n\n", seq, t.Role, t.Kind, stamp, mark, strings.TrimRight(t.Content, "\n"))
	}
}

// sessionGrep searches stored turns. With a session it reads that one; without
// one it reads every saved session, which is the question that used to need a
// hand-written SQL query. It never writes.
func sessionGrep(ctx context.Context, args []string, stdout io.Writer, log *tui.Logger) int {
	kind, role := "", ""
	ignoreCase, names := false, false
	positional, err := parseReadArgs(args,
		map[string]*string{"kind": &kind, "role": &role},
		map[string]*bool{"i": &ignoreCase, "names": &names})
	if err != nil {
		log.Errorf("Error: %v\n", err)
		return 1
	}
	if len(positional) == 0 || len(positional) > 2 {
		log.Errorf("Usage: pai session grep <pattern> [session] [-i] [--kind K] [--role R] [--names]\n")
		return 1
	}
	pattern := positional[0]
	spelling := ""
	if len(positional) == 2 {
		spelling = positional[1]
	}

	store, client, ok := readSource(log)
	if !ok {
		return 1
	}
	if store != nil {
		defer store.Close()
	}

	targets, ok := grepTargets(ctx, store, client, spelling, log)
	if !ok {
		return 1
	}
	matches := 0
	for _, target := range targets {
		src, err := openNamed(ctx, store, client, target)
		if err != nil {
			log.Errorf("Error: %s: %v\n", target, err)
			continue
		}
		for offset := 0; offset < src.Total(); offset += readPage {
			turns, err := src.Read(ctx, offset, readPage)
			if err != nil {
				log.Errorf("Error: %s: %v\n", target, err)
				break
			}
			for i, t := range turns {
				if (kind != "" && t.Kind != kind) || (role != "" && t.Role != role) {
					continue
				}
				if !containsFold(t.Content, pattern, ignoreCase) {
					continue
				}
				matches++
				seq := t.Seq
				if seq == 0 {
					seq = offset + i + 1
				}
				if names {
					// One line per hit, for a shell pipeline: name, seq, role, kind.
					fmt.Fprintf(stdout, "%s\t%d\t%s\t%s\n", target, seq, t.Role, t.Kind)
					continue
				}
				fmt.Fprintf(stdout, "%s  %d  %s · %s\n%s\n\n", target, seq, t.Role, t.Kind, grepExcerpt(t.Content, pattern, ignoreCase))
			}
			if len(turns) == 0 {
				break
			}
		}
	}
	if matches == 0 {
		// Stdout, not stderr: the command was used correctly and simply found
		// nothing. Writing it through the supplied writer also keeps the output in
		// one stream for a caller that captures both.
		fmt.Fprintln(stdout, "(no matches)")
		return 1
	}
	return 0
}

// grepTargets resolves which sessions to search: the named one, or all of them.
func grepTargets(ctx context.Context, store session.Store, client *conn.Client, name string, log *tui.Logger) ([]string, bool) {
	if name != "" {
		return []string{name}, true
	}
	return sessionNames(ctx, store, client, log)
}

// openNamed opens one session's transcript from whichever source is live.
func openNamed(ctx context.Context, store session.Store, client *conn.Client, name string) (transcript, error) {
	if client != nil {
		h, err := client.History(ctx, name, 0, 1)
		if err != nil {
			return nil, err
		}
		return remoteTranscript{client: client, name: name, total: h.Total}, nil
	}
	sess, err := store.Get(name)
	if err != nil {
		return nil, err
	}
	return localTranscript{turns: sess.Turns}, nil
}

// containsFold is strings.Contains with the optional case fold, spelled once so
// the two search paths cannot disagree about what a match is.
func containsFold(haystack, needle string, fold bool) bool {
	if fold {
		return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
	}
	return strings.Contains(haystack, needle)
}

// grepExcerpt prints the matching lines with a bounded context, so a hit inside a
// long stored turn does not dump the whole turn.
func grepExcerpt(content, pattern string, ignoreCase bool) string {
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	var out []string
	for i, line := range lines {
		hay := line
		if ignoreCase {
			hay = strings.ToLower(hay)
		}
		needle := pattern
		if ignoreCase {
			needle = strings.ToLower(needle)
		}
		if !strings.Contains(hay, needle) {
			continue
		}
		if i > 0 {
			out = append(out, "  "+clip(lines[i-1], 160))
		}
		out = append(out, "> "+clip(line, 160))
		if i+1 < len(lines) {
			out = append(out, "  "+clip(lines[i+1], 160))
		}
	}
	if len(out) == 0 {
		return "> " + clip(content, 200)
	}
	return strings.Join(out, "\n")
}

// sessionExport writes a transcript for another tool to consume. jsonl is the
// default because it streams and is line-oriented; json is one array; md renders
// the same header shape `tail` prints.
func sessionExport(ctx context.Context, args []string, stdout io.Writer, log *tui.Logger) int {
	format := "jsonl"
	positional, err := parseReadArgs(args, map[string]*string{"format": &format, "f": &format}, nil)
	if err != nil {
		log.Errorf("Error: %v\n", err)
		return 1
	}
	if len(positional) != 1 {
		log.Errorf("Usage: pai session export <name> [--format jsonl|json|md]\n")
		return 1
	}
	name := positional[0]
	switch format {
	case "jsonl", "json", "md":
	default:
		log.Errorf("Error: unknown format %q; use jsonl, json, or md\n", format)
		return 1
	}

	src, done, ok := openTranscript(ctx, name, stdout, log)
	if !ok {
		return 1
	}
	defer done()

	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	if format == "json" {
		fmt.Fprintln(stdout, "[")
	}
	first := true
	for offset := 0; offset < src.Total(); offset += readPage {
		turns, err := src.Read(ctx, offset, readPage)
		if err != nil {
			log.Errorf("Error: %v\n", err)
			return 1
		}
		if len(turns) == 0 {
			break
		}
		switch format {
		case "jsonl":
			for _, t := range turns {
				if err := enc.Encode(exportTurn{Name: name, Seq: t.Seq, Role: t.Role, Kind: t.Kind, At: t.At, Essential: t.Essential, Content: t.Content}); err != nil {
					log.Errorf("Error writing export: %v\n", err)
					return 1
				}
			}
		case "json":
			for _, t := range turns {
				if !first {
					fmt.Fprintln(stdout, ",")
				}
				first = false
				if err := enc.Encode(exportTurn{Name: name, Seq: t.Seq, Role: t.Role, Kind: t.Kind, At: t.At, Essential: t.Essential, Content: t.Content}); err != nil {
					log.Errorf("Error writing export: %v\n", err)
					return 1
				}
			}
		case "md":
			writeTurns(stdout, turns, offset)
		}
	}
	if format == "json" {
		fmt.Fprintln(stdout, "]")
	}
	return 0
}

// exportTurn is the exported shape of one turn: the stored fields, without the
// internal event link.
type exportTurn struct {
	Name      string    `json:"name"`
	Seq       int       `json:"seq"`
	Role      string    `json:"role"`
	Kind      string    `json:"kind"`
	At        time.Time `json:"at,omitempty"`
	Essential bool      `json:"essential,omitempty"`
	Content   string    `json:"content"`
}

// sessionNames lists every session's name from whichever source is live. The
// server caps a page at 200, so it is paged: asking for 1000 is a 400, and a
// command that silently searched only the first page would be worse than one that
// failed.
func sessionNames(ctx context.Context, store session.Store, client *conn.Client, log *tui.Logger) ([]string, bool) {
	if client == nil {
		metas, err := store.List()
		if err != nil {
			log.Errorf("Error listing sessions: %v\n", err)
			return nil, false
		}
		out := make([]string, len(metas))
		for i, m := range metas {
			out[i] = m.Name
		}
		return out, true
	}
	var out []string
	for offset := 0; ; {
		metas, total, err := client.Sessions(ctx, offset, readPage)
		if err != nil {
			log.Errorf("Error listing sessions: %v\n", err)
			return nil, false
		}
		for _, m := range metas {
			out = append(out, m.Name)
		}
		if offset += len(metas); len(metas) == 0 || offset >= total {
			return out, true
		}
	}
}
