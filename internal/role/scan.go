package role

// The scan handler: decode, search, render. Approval plays no part — a search
// changes nothing — so this is the one file tool with no confirmation path.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Carudy/pai/internal/chat"
	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/tool"
)

type scanPayload struct {
	Pattern string `json:"pattern"`
	Glob    string `json:"glob"`
	Context *int   `json:"context"` // pointer: an explicit 0 means "no context"
	Limit   int    `json:"limit"`
	Path    string `json:"path"`
}

func runScan(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	var p scanPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return "", fmt.Errorf("scan payload: %w", err)
	}
	if strings.TrimSpace(p.Pattern) == "" {
		return "", fmt.Errorf(`scan needs a "pattern"`)
	}
	// A path is resolved like every other file tool's, so "src/a.go" means the
	// session's workspace rather than wherever the process happens to be.
	if p.Path != "" {
		p.Path = rt.resolvePath(p.Path)
	}
	contextLines := -1 // -1: use the tool's default
	if p.Context != nil {
		contextLines = *p.Context
	}

	rt.Observer.ToolCall(core.ToolCall{Name: "scan", Target: p.Glob, Detail: p.Pattern, Reason: reason, Trusted: true})
	res, err := tool.Scan(ctx, tool.ScanSpec{
		Pattern: p.Pattern,
		Glob:    p.Glob,
		Path:    p.Path,
		Context: contextLines,
		Limit:   p.Limit,
		Dir:     rt.WorkingDir,
	})
	if err != nil {
		rt.Observer.ToolResult(core.ToolResult{Message: err.Error()})
		return "", err
	}
	if len(res.Hits) == 0 {
		rt.Observer.ToolResult(core.ToolResult{OK: true, Message: "no matches"})
		return fmt.Sprintf("[scan result] 0 matches (searcher: %s)\nPATTERN: %s", res.Program, p.Pattern), nil
	}
	rt.Observer.ToolResult(core.ToolResult{OK: true, Message: fmt.Sprintf("%d match(es) in %d file(s)", len(res.Hits), res.Files)})
	return renderScan(res, p.Pattern, searchTruncate(cfg)), nil
}

// renderScan is the observation the model reads: a header stating the bound, then
// one block per match. The `>` marker is the match itself, so the output stays
// scannable when several blocks follow each other.
//
// The result is cut to the search byte budget before it reaches history. limit and
// context bound the number of lines, not their size: 100 matches with 10 context
// lines each is about 2100 raw file lines, and every other observation-producing
// tool already has a byte cap. Leaving this one uncapped made a broad pattern the
// cheapest way to flood the context, which is the opposite of what a bound is for.
func renderScan(res tool.ScanResult, pattern string, trunc chat.Truncate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[scan result] %d match(es) in %s (searcher: %s)\nPATTERN: %s",
		len(res.Hits), pluralFiles(res.Files), res.Program, pattern)
	if res.More {
		b.WriteString("\nMORE: the limit cut the match list; narrow the pattern or raise limit (max 100)")
	}
	lastFile := ""
	for _, hit := range res.Hits {
		if hit.File != lastFile {
			// The searcher prints paths relative to the search root; a leading "./"
			// is noise in an observation the model has to read many times.
			fmt.Fprintf(&b, "\n\n%s", strings.TrimPrefix(hit.File, "./"))
			lastFile = hit.File
		}
		for _, line := range hit.Before {
			fmt.Fprintf(&b, "\n       %s", line)
		}
		fmt.Fprintf(&b, "\n> %5d  %s", hit.Line, hit.Text)
		for _, line := range hit.After {
			fmt.Fprintf(&b, "\n       %s", line)
		}
	}
	return trunc.Apply(b.String())
}

func pluralFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}
