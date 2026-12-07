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
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ScanSpec is one bounded search. Empty Glob or Path means "everywhere in Dir",
// and a negative Context means "the default number of context lines".
type ScanSpec struct {
	Pattern string
	Glob    string
	Path    string
	Context int
	Limit   int
	Dir     string
	Timeout time.Duration
}

// ScanHit is one match: where it is, the matching line, and the context around
// it, already bounded.
type ScanHit struct {
	File   string
	Line   int
	Text   string
	Before []string
	After  []string
}

// ScanResult is the bounded answer. More reports that the limit cut the list, so
// an observation can say so instead of looking complete.
type ScanResult struct {
	Program string // "rg" or "grep": which one actually ran
	Hits    []ScanHit
	Files   int
	More    bool
}

// Search bounds. A search that returns everything is not a search; the limits live
// here rather than in the caller's discipline, which is the point of having a tool.
const (
	scanDefaultLimit   = 20
	scanMaxLimit       = 100
	scanDefaultContext = 2
	scanMaxContext     = 10
	scanDefaultTimeout = 30 * time.Second
)

// scanBackend is the resolved program. Probing is done once: installing a
// searcher mid-session is not a case worth paying a LookPath per call for.
type scanBackend struct {
	name string // "rg", "grep", or "" when neither is on PATH
	path string
}

var (
	scanOnce   sync.Once
	scanPicked scanBackend
)

// scanProgram resolves which searcher to use, preferring ripgrep: it honours
// .gitignore, so a search in a repo does not wade through vendored code or build
// output that the repository already declared uninteresting.
func scanProgram() scanBackend {
	scanOnce.Do(func() {
		for _, candidate := range []string{"rg", "grep"} {
			if path, err := exec.LookPath(candidate); err == nil {
				scanPicked = scanBackend{name: candidate, path: path}
				return
			}
		}
	})
	return scanPicked
}

// IsScanAvailable reports whether a searcher exists, so a role can decide whether
// to offer the tool at all rather than failing on first use.
func IsScanAvailable() bool { return scanProgram().name != "" }

// Search runs the resolved searcher with a fixed argv and parses its output into
// bounded hits. No matches is not an error: it is an answer.
func Scan(ctx context.Context, spec ScanSpec) (ScanResult, error) {
	pattern := strings.TrimSpace(spec.Pattern)
	if pattern == "" {
		return ScanResult{}, errors.New(`search needs a "pattern"`)
	}
	backend := scanProgram()
	if backend.name == "" {
		// Name the way out: the model can still search with execute, and saying how
		// is more useful than refusing.
		return ScanResult{}, errors.New("no searcher on this host: neither rg nor grep is on PATH. " +
			"Install ripgrep, or use execute with a bounded command (rg/grep -n -A2 …) instead")
	}

	limit := spec.Limit
	switch {
	case limit <= 0:
		limit = scanDefaultLimit
	case limit > scanMaxLimit:
		limit = scanMaxLimit
	}
	// Context is how many lines around each match. A negative value means the
	// caller did not care, so the tool's default applies; an explicit 0 is a real
	// request for none, which is why "unset" cannot be spelled 0.
	lines := spec.Context
	switch {
	case lines < 0:
		lines = scanDefaultContext
	case lines > scanMaxContext:
		lines = scanMaxContext
	}

	dir := spec.Dir
	if dir == "" {
		dir = "."
	}
	target := spec.Path
	if strings.TrimSpace(target) == "" {
		target = "."
	}
	// Validate the path before running the searcher. rg and grep are started with
	// --no-messages, because their warnings on a successful search would otherwise
	// be parsed as matches; the cost is that a bad path exits 2 with no explanation,
	// which reads to the model as "the searcher crashed". A stat here is cheap,
	// backend-independent, and can say what is actually wrong.
	if err := checkScanTarget(dir, target); err != nil {
		return ScanResult{}, err
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = scanDefaultTimeout
	}

	result, err := ExecuteArgv(ctx, ArgvSpec{
		Argv:    scanArgv(backend.name, pattern, spec.Glob, target, lines),
		Dir:     dir,
		Timeout: timeout,
	}, nil)
	if err != nil {
		return ScanResult{}, err
	}
	// rg and grep both answer 1 for "no matches": that is a result, not a failure.
	if result.ExitCode != 0 && result.ExitCode != 1 {
		trimmed := strings.TrimSpace(result.Output)
		if trimmed == "" {
			// --no-messages suppressed the reason. Name the likely one instead of
			// handing back a bare exit code the model can only retry.
			trimmed = "no message from the searcher; the path may be unreadable"
		}
		return ScanResult{}, fmt.Errorf("%s exited %d: %s", backend.name, result.ExitCode, clip(firstLine(trimmed), 300))
	}

	hits, more := parseScanOutput(result.Output, limit)
	files := make(map[string]bool, len(hits))
	for _, hit := range hits {
		files[hit.File] = true
	}
	return ScanResult{Program: backend.name, Hits: hits, Files: len(files), More: more}, nil
}

// checkScanTarget reports why a target cannot be searched, before the searcher
// runs. It resolves a relative target against the search directory, because that
// is where the searcher will look for it.
func checkScanTarget(dir, target string) error {
	if strings.TrimSpace(target) == "." {
		return nil
	}
	path := target
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("scan target %q does not exist (resolved to %s); check the path, or omit it to search the whole workspace", target, path)
		}
		return fmt.Errorf("scan target %q: %w", target, err)
	}
	if info.IsDir() {
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("scan target %q is not a regular file or directory", target)
	}
	return nil
}

// scanArgv builds the argv for one backend. Both get the pattern through `-e` so
// a pattern that begins with a dash is data, never a flag.
func scanArgv(program, pattern, glob, target string, contextLines int) []string {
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

// parseScanOutput turns "file:line:text" matches and "file-line-text" context
// lines into hits. It stops after limit matches, so a broad pattern costs bounded
// work here even if the searcher printed far more.
func parseScanOutput(output string, limit int) ([]ScanHit, bool) {
	var (
		hits    []ScanHit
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
		file, num, text, isMatch, ok := splitScanLine(line)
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
			if len(pending) > scanMaxContext {
				pending = pending[len(pending)-scanMaxContext:]
			}
			hits = append(hits, ScanHit{File: file, Line: num, Text: text, Before: pending})
			pending = nil
			current = len(hits) - 1
			continue
		}
		// A context line is either before the next match or after the last one.
		if current >= 0 && num > hits[current].Line {
			if len(hits[current].After) < scanMaxContext {
				hits[current].After = append(hits[current].After, text)
			}
			continue
		}
		if len(pending) < scanMaxContext {
			pending = append(pending, text)
		} else {
			pending = append(pending[1:], text)
		}
	}
	return hits, more
}

// splitScanLine finds "file<sep>line<sep>text", where sep is ':' for a matching
// line and '-' for a context line. A file name may contain either character, so
// the split is the first place where the same separator appears twice around a
// number — not simply the first colon.
func splitScanLine(line string) (file string, num int, text string, isMatch bool, ok bool) {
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
