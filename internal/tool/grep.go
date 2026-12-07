package tool

// Structured text search: one call that finds matches AND shows their context.
//
// The shell is not involved. A pattern is data, so it is passed as argv and no
// quoting or escaping can reinterpret it; the search is read-only, so it never
// needs confirmation. That is what this replaces: `rg -n 'x' f; echo '==='; sed -n
// 200,260p f` written by hand, which the transcript shows in 61% of searches as a
// defensive `| head` and in 43 cases as a second call to read what the first found.

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GrepSpec is one bounded search. Empty Glob or Path means "everywhere in Dir",
// and a negative Context means "the default number of context lines".
type GrepSpec struct {
	Pattern string
	Glob    string
	Path    string
	Context int
	Limit   int
	Dir     string
	Timeout time.Duration
}

// GrepHit is one match: where it is, the matching line, and the context around
// it, already bounded.
type GrepHit struct {
	File   string
	Line   int
	Text   string
	Before []string
	After  []string
}

// GrepResult is the bounded answer. More reports that the limit cut the list, so
// an observation can say so instead of looking complete.
type GrepResult struct {
	Program string // "rg" or "grep": which one actually ran
	Hits    []GrepHit
	Files   int
	More    bool
}

// Search bounds. A search that returns everything is not a search; the limits live
// here rather than in the caller's discipline, which is the point of having a tool.
const (
	grepDefaultLimit   = 20
	grepMaxLimit       = 100
	grepDefaultContext = 2
	grepMaxContext     = 10
	grepDefaultTimeout = 30 * time.Second
)

// grepBackend is the resolved program. Probing is done once: installing a
// searcher mid-session is not a case worth paying a LookPath per call for.
type grepBackend struct {
	name string // "rg", "grep", or "" when neither is on PATH
	path string
}

var (
	grepOnce   sync.Once
	grepPicked grepBackend
)

// grepProgram resolves which searcher to use, preferring ripgrep: it honours
// .gitignore, so a search in a repo does not wade through vendored code or build
// output that the repository already declared uninteresting.
func grepProgram() grepBackend {
	grepOnce.Do(func() {
		for _, candidate := range []string{"rg", "grep"} {
			if path, err := exec.LookPath(candidate); err == nil {
				grepPicked = grepBackend{name: candidate, path: path}
				return
			}
		}
	})
	return grepPicked
}

// IsGrepAvailable reports whether a searcher exists, so a role can decide whether
// to offer the tool at all rather than failing on first use.
func IsGrepAvailable() bool { return grepProgram().name != "" }

// Search runs the resolved searcher with a fixed argv and parses its output into
// bounded hits. No matches is not an error: it is an answer.
func Grep(ctx context.Context, spec GrepSpec) (GrepResult, error) {
	pattern := strings.TrimSpace(spec.Pattern)
	if pattern == "" {
		return GrepResult{}, errors.New(`search needs a "pattern"`)
	}
	backend := grepProgram()
	if backend.name == "" {
		// Name the way out: the model can still search with execute, and saying how
		// is more useful than refusing.
		return GrepResult{}, errors.New("no searcher on this host: neither rg nor grep is on PATH. " +
			"Install ripgrep, or use execute with a bounded command (rg/grep -n -A2 …) instead")
	}

	limit := spec.Limit
	switch {
	case limit <= 0:
		limit = grepDefaultLimit
	case limit > grepMaxLimit:
		limit = grepMaxLimit
	}
	// Context is how many lines around each match. A negative value means the
	// caller did not care, so the tool's default applies; an explicit 0 is a real
	// request for none, which is why "unset" cannot be spelled 0.
	lines := spec.Context
	switch {
	case lines < 0:
		lines = grepDefaultContext
	case lines > grepMaxContext:
		lines = grepMaxContext
	}

	dir := spec.Dir
	if dir == "" {
		dir = "."
	}
	target := spec.Path
	if strings.TrimSpace(target) == "" {
		target = "."
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = grepDefaultTimeout
	}

	result, err := ExecuteArgv(ctx, ArgvSpec{
		Argv:    grepArgv(backend.name, pattern, spec.Glob, target, lines),
		Dir:     dir,
		Timeout: timeout,
	}, nil)
	if err != nil {
		return GrepResult{}, err
	}
	// rg and grep both answer 1 for "no matches": that is a result, not a failure.
	if result.ExitCode != 0 && result.ExitCode != 1 {
		trimmed := strings.TrimSpace(result.Output)
		if trimmed == "" {
			trimmed = "no output"
		}
		return GrepResult{}, fmt.Errorf("%s exited %d: %s", backend.name, result.ExitCode, clip(firstLine(trimmed), 300))
	}

	hits, more := parseGrepOutput(result.Output, limit)
	files := make(map[string]bool, len(hits))
	for _, hit := range hits {
		files[hit.File] = true
	}
	return GrepResult{Program: backend.name, Hits: hits, Files: len(files), More: more}, nil
}

// grepArgv builds the argv for one backend. Both get the pattern through `-e` so
// a pattern that begins with a dash is data, never a flag.
func grepArgv(program, pattern, glob, target string, contextLines int) []string {
	if program == "rg" {
		argv := []string{"rg", "--line-number", "--with-filename", "--no-heading", "--color", "never", "--no-messages"}
		if contextLines > 0 {
			argv = append(argv, "-C", strconv.Itoa(contextLines))
		}
		if glob != "" {
			argv = append(argv, "-g", glob)
		}
		return append(argv, "-e", pattern, "--", target)
	}
	// grep: -r recurse, -n numbers, -E aligns its regex dialect with ripgrep's,
	// -I skips binary files. The excluded directories are the ones a repository
	// has already declared uninteresting; rg reads .gitignore for this, grep cannot.
	argv := []string{"grep", "-rnE", "--color=never", "-I",
		"--exclude-dir=.git", "--exclude-dir=node_modules", "--exclude-dir=vendor"}
	if contextLines > 0 {
		argv = append(argv, "-C", strconv.Itoa(contextLines))
	}
	if glob != "" {
		argv = append(argv, "--include="+glob)
	}
	return append(argv, "-e", pattern, "--", target)
}

// parseGrepOutput turns "file:line:text" matches and "file-line-text" context
// lines into hits. It stops after limit matches, so a broad pattern costs bounded
// work here even if the searcher printed far more.
func parseGrepOutput(output string, limit int) ([]GrepHit, bool) {
	var (
		hits    []GrepHit
		current = -1     // index into hits of the match the context belongs to
		pending []string // context lines seen before the next match
		more    bool
	)
	for _, line := range strings.Split(output, "\n") {
		if line == "--" {
			// The separator ends a block. Context lines still pending belong to
			// nothing, which happens when the window before a match was cut off.
			current = -1
			pending = nil
			continue
		}
		file, num, text, isMatch, ok := splitGrepLine(line)
		if !ok {
			continue
		}
		if isMatch {
			if len(hits) >= limit {
				more = true
				break
			}
			// Context lines for THIS match arrive before it, so they are attached
			// here rather than being dropped; only the last MaxContext lines survive,
			// which is exactly the window the searcher printed.
			if len(pending) > grepMaxContext {
				pending = pending[len(pending)-grepMaxContext:]
			}
			hits = append(hits, GrepHit{File: file, Line: num, Text: text, Before: pending})
			pending = nil
			current = len(hits) - 1
			continue
		}
		// A context line is either before the next match or after the last one.
		if current >= 0 && num > hits[current].Line {
			if len(hits[current].After) < grepMaxContext {
				hits[current].After = append(hits[current].After, text)
			}
			continue
		}
		if len(pending) < grepMaxContext {
			pending = append(pending, text)
		} else {
			pending = append(pending[1:], text)
		}
	}
	return hits, more
}

// splitGrepLine finds "file<sep>line<sep>text", where sep is ':' for a matching
// line and '-' for a context line. A file name may contain either character, so
// the split is the first place where the same separator appears twice around a
// number — not simply the first colon.
func splitGrepLine(line string) (file string, num int, text string, isMatch bool, ok bool) {
	for i := 0; i < len(line); i++ {
		if line[i] != ':' && line[i] != '-' {
			continue
		}
		sep := line[i]
		j := i + 1
		for j < len(line) && line[j] >= '0' && line[j] <= '9' {
			j++
		}
		if j == i+1 || j >= len(line) || line[j] != sep {
			continue
		}
		n, err := strconv.Atoi(line[i+1 : j])
		if err != nil {
			continue
		}
		return line[:i], n, line[j+1:], sep == ':', true
	}
	return "", 0, "", false, false
}

// firstLine is the first non-empty line, for an error message that stays one line.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// clip shortens s to at most n bytes without splitting a UTF-8 sequence.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// utf8Start reports whether b begins a rune (i.e. is not a continuation byte).
func utf8Start(b byte) bool { return b&0xC0 != 0x80 }
