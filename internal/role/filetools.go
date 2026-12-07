package role

// Handlers own approval and observations; the file helpers own bounded reads,
// edit planning, and guarded publication without presentation dependencies.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/format"

	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/tool"
)

func (rt *Runtime) resolvePath(path string) string {
	if rt.WorkingDir != "" && !filepath.IsAbs(path) {
		return filepath.Join(rt.WorkingDir, path)
	}
	return path
}

const defaultReadLimit = 2000

// pathField is one path or a list of them.
//
// Reading several files at once is ordinary (the shell idiom is `cat a; cat b`),
// and a second key for it would be the kind of "which shape is this" mistake that
// edit's three forms already cost. So the one field takes either form.
type pathField struct{ List []string }

func (p *pathField) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return json.Unmarshal(trimmed, &p.List)
	}
	var one string
	if err := json.Unmarshal(trimmed, &one); err != nil {
		return err
	}
	p.List = []string{one}
	return nil
}

// MarshalJSON keeps the wire form the field accepted: one path stays a bare
// string, because a tool result or a diagnostic that showed `{"List":[…]}` would
// be describing the Go type instead of the payload.
func (p pathField) MarshalJSON() ([]byte, error) {
	if len(p.List) == 1 {
		return json.Marshal(p.List[0])
	}
	return json.Marshal(p.List)
}

// onePath builds a single-entry field, for callers that know they have one.
func onePath(path string) pathField { return pathField{List: []string{path}} }

type readPayload struct {
	Path   pathField `json:"path"`
	Offset int       `json:"offset"`
	Limit  int       `json:"limit"`
}

type editPayload struct {
	Path       string          `json:"path"`
	OldString  string          `json:"old_string"`
	NewString  string          `json:"new_string"`
	ReplaceAll bool            `json:"replace_all"`
	Edits      []fileEdit      `json:"edits,omitempty"`
	Files      []batchEditFile `json:"files,omitempty"`
}

// batchEditFile is one file's share of a multi-file edit.
type batchEditFile struct {
	Path  string     `json:"path"`
	Edits []fileEdit `json:"edits"`
}

// Bounds on a multi-file edit. They exist for the same reason the per-file ones
// do: one approval must stay reviewable, and a batch must not become a script.
const (
	batchEditMaxFiles   = 10
	batchEditMaxEdits   = 50
	batchEditPreviewMax = 32 << 10
	batchEditReportMax  = 8 << 10
)

type writePayload struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// envelopeKeys are the fields that belong beside "payload" in the reply, not
// inside it. A model that nests one of them is not guessing at the tool's shape;
// it is confusing the two levels, and naming that is the whole fix.
var envelopeKeys = map[string]string{
	"action":   "action belongs at the top level of the reply, not inside payload",
	"toolname": "toolname belongs at the top level of the reply, not inside payload",
	"reason":   "reason belongs at the top level of the reply, not inside payload",
	"calls":    "calls belongs at the top level of the reply, not inside payload",
}

// payloadHint turns a decode failure into something the next reply can act on.
//
// Two mistakes account for most rejected file-tool calls, and both are invisible
// in a bare "unknown field" / "missing required field": putting an envelope key
// inside the payload, and sending a nested shape without the outer key it needs.
// The message therefore carries the shape to send, not just the field it disliked.
func payloadHint(tool string, fields map[string]json.RawMessage, err error) error {
	for key, hint := range envelopeKeys {
		if _, ok := fields[key]; ok {
			return fmt.Errorf("%w (%s)", err, hint)
		}
	}
	if shapes := payloadShapes[tool]; shapes != "" {
		return fmt.Errorf("%w — %s takes %s", err, tool, shapes)
	}
	return err
}

// payloadShapes is the one-line remedy quoted on a rejected file-tool payload.
// Kept beside the decoders rather than only in the TOML because the model that
// just failed is reading an error string, not the tool's description.
var payloadShapes = map[string]string{
	"read":  `{"path": "<file>", "offset": <n>, "limit": <n>}`,
	"write": `{"path": "<file>", "content": "<exact bytes>"}`,
	"edit":  `{"path": "<file>", "old_string": "...", "new_string": "..."}` + ` — or ` + `{"path": "<file>", "edits": [{"old_string": "...", "new_string": "..."}]}` + ` — or ` + `{"files": [{"path": "<file>", "edits": [...]}]}`,
}

// Missing replacement/content fields must not silently become empty strings:
// an explicit empty string is a deletion/empty file, a typo is not.
func decodeFilePayload(payload json.RawMessage, target any, required ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, fmt.Errorf("payload must be an object")
	}
	for _, key := range required {
		value, ok := fields[key]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fields, fmt.Errorf("missing required field %q", key)
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fields, err
	}
	return fields, nil
}

func runRead(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	var p readPayload
	// A bare string is the path, the same courtesy execute gives a bare command:
	// the common call needs no braces, so it costs no escaping mistakes.
	if trimmed := bytes.TrimSpace(payload); len(trimmed) > 0 && trimmed[0] == '"' {
		var one string
		if err := json.Unmarshal(trimmed, &one); err != nil {
			return "", fmt.Errorf("read payload: %w", err)
		}
		p.Path = onePath(one)
	} else if fields, err := decodeFilePayload(payload, &p, "path"); err != nil {
		return "", fmt.Errorf("read payload: %w", payloadHint("read", fields, err))
	}
	if p.Offset < 0 || p.Limit < 0 {
		return "", fmt.Errorf("read offset and limit must not be negative")
	}
	if len(p.Path.List) == 0 {
		return "", fmt.Errorf("read requires a non-empty path")
	}
	// Several files are one call but several observations, each with its own
	// approval and identity check: the point is the round saved, not a weaker
	// check on any single file.
	parts := make([]string, 0, len(p.Path.List))
	for _, path := range p.Path.List {
		out, err := readOne(ctx, cfg, rt, reason, path, p.Offset, p.Limit)
		if err != nil {
			return "", err
		}
		parts = append(parts, out)
	}
	return strings.Join(parts, "\n\n"), nil
}

// readOne is one file's read: resolve, approve, pin, window. Split out because a
// list of files must not weaken any of those steps for the files in it.
func readOne(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason, path string, offset, limit int) (string, error) {
	p := readPayload{Path: onePath(path), Offset: offset, Limit: limit}
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("read requires a non-empty path")
	}
	p.Path = onePath(rt.resolvePath(path))
	if p.Offset == 0 {
		p.Offset = 1
	}
	if p.Limit == 0 {
		p.Limit = defaultReadLimit
	}
	p.Limit = min(p.Limit, defaultReadLimit)
	path = p.Path.List[0]
	announced := false
	fail := func(err error) (string, error) {
		if !announced {
			rt.Observer.ToolCall(core.ToolCall{Name: "read", Target: path, Reason: reason})
		}
		rt.Observer.ToolResult(core.ToolResult{Message: err.Error()})
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	// Pin the resolved name before approval so a symlink retarget cannot change
	// which file the user authorized. Reads may follow links; mutations do not.
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fail(fmt.Errorf("read %s: %w", path, err))
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return fail(fmt.Errorf("read %s: %w", path, err))
	}
	if !info.Mode().IsRegular() {
		return fail(fmt.Errorf("read %s: text tools require a regular file", path))
	}
	trusted := tool.IsTrustedPathAt(resolved, rt.trustedPaths(cfg), rt.WorkingDir)
	rt.Observer.ToolCall(core.ToolCall{Name: "read", Target: path, Detail: fmt.Sprintf("from line %d, up to %d lines", p.Offset, p.Limit), Reason: reason, Trusted: trusted})
	announced = true
	if cfg.ConfirmRead && !trusted {
		ok, err := rt.Prompter.Confirm(fmt.Sprintf("Read %s?", path))
		if err != nil {
			return fail(fmt.Errorf("user interaction error: %w", err))
		}
		if !ok {
			rt.Observer.ToolResult(core.ToolResult{Skipped: true, Message: "Skipped"})
			return fmt.Sprintf("[read skipped]\nFILE: %s\nUSER DECLINED: the file was not read.", path), nil
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	latest, err := filepath.EvalSymlinks(path)
	if err != nil || latest != resolved {
		return fail(fmt.Errorf("read %s: path changed during approval; retry the read", path))
	}
	current, err := os.Lstat(resolved)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) {
		return fail(fmt.Errorf("read %s: file changed during approval; retry the read", path))
	}
	f, err := os.Open(resolved)
	if err != nil {
		return fail(fmt.Errorf("read %s: %w", path, err))
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return fail(fmt.Errorf("read %s: %w", path, err))
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return fail(fmt.Errorf("read %s: file changed during approval; retry the read", path))
	}
	window, err := readTextWindow(ctx, f, p.Offset, p.Limit, cfg.Context.ExecLimit)
	if err != nil {
		return fail(fmt.Errorf("read %s: %w", path, err))
	}
	if window.EOF && window.Scanned == 0 {
		rt.Observer.ToolResult(core.ToolResult{OK: true, Message: "read empty file"})
		return fmt.Sprintf("[read result]\nFILE: %s\n(empty file)", path), nil
	}
	if window.Included == 0 && window.OversizeLine == 0 {
		return fail(fmt.Errorf("read offset %d is beyond end of file (%d lines)", p.Offset, window.Scanned))
	}
	var header strings.Builder
	fmt.Fprintf(&header, "FILE: %s\n", path)
	if window.OversizeLine > 0 {
		fmt.Fprintf(&header, "Line %d exceeds the numbered-read byte budget; no partial line was returned. Use execute for a bounded, targeted extraction of that line, or increase context.exec_limit.", window.OversizeLine)
	} else {
		fmt.Fprintf(&header, "LINES: %d–%d", p.Offset, p.Offset+window.Included-1)
		if window.EOF && !window.More {
			fmt.Fprintf(&header, " of %d", window.Scanned)
		}
		if window.More {
			fmt.Fprintf(&header, "\n… file continues beyond line %d or the read budget was reached; read again with offset=%d", p.Offset+window.Included-1, p.Offset+window.Included)
		}
	}
	// Format the path, not p.Path: the field is a struct so the status line would
	// read `read {[a.go]} (12 lines)` and show the Go type to the operator.
	rt.Observer.ToolResult(core.ToolResult{OK: true, Message: fmt.Sprintf("read %s (%d lines)", path, window.Included)})
	return "[read result]\n" + header.String() + "\n" + window.Body, nil
}

func runEdit(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	// A multi-file edit is a different shape, so it is detected before the
	// single-file decode: that decode requires "path" and refuses unknown fields,
	// which is exactly what should happen to anything that is neither shape.
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(payload, &probe); err == nil {
		if _, ok := probe["files"]; ok {
			return runBatchEdit(ctx, cfg, rt, reason, probe)
		}
	}
	var p editPayload
	fields, err := decodeFilePayload(payload, &p, "path")
	if err != nil {
		// A payload with "edits" but no "path" is a single-file entry addressed
		// without its file: say so, instead of only reporting the missing field.
		if _, nested := fields["edits"]; nested {
			if _, hasPath := fields["path"]; !hasPath {
				return "", fmt.Errorf("edit payload: %w — send {\"path\": \"<file>\", \"edits\": [...]} for one file, or {\"files\": [{\"path\": ..., \"edits\": [...]}]} for several", err)
			}
		}
		return "", fmt.Errorf("edit payload: %w", payloadHint("edit", fields, err))
	}
	if strings.TrimSpace(p.Path) == "" {
		return "", fmt.Errorf("edit requires a non-empty path")
	}
	p.Path = rt.resolvePath(p.Path)
	announced := false
	fail := func(err error) (string, error) {
		if !announced {
			rt.Observer.ToolCall(core.ToolCall{Name: "edit", Target: p.Path, Reason: reason})
		}
		rt.Observer.ToolResult(core.ToolResult{Message: err.Error()})
		return "", err
	}
	var edits []fileEdit
	if raw, ok := fields["edits"]; ok {
		for _, key := range []string{"old_string", "new_string", "replace_all"} {
			if _, ok := fields[key]; ok {
				return fail(fmt.Errorf("edit cannot mix edits with top-level %s", key))
			}
		}
		var entries []json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return fail(fmt.Errorf("edit edits: %w", err))
		}
		for i, entry := range entries {
			var e fileEdit
			if _, err := decodeFilePayload(entry, &e, "old_string", "new_string"); err != nil {
				return fail(fmt.Errorf("edit %d payload: %w", i+1, err))
			}
			edits = append(edits, e)
		}
	} else {
		for _, key := range []string{"old_string", "new_string"} {
			if value, ok := fields[key]; !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return fail(fmt.Errorf("edit missing required field %q", key))
			}
		}
		edits = []fileEdit{{OldString: p.OldString, NewString: p.NewString, ReplaceAll: p.ReplaceAll}}
	}
	snapshot, err := captureFileSnapshot(ctx, p.Path)
	if err != nil {
		return fail(fmt.Errorf("edit %s: %w", p.Path, err))
	}
	plan, err := planFileEdits(string(snapshot.Data), edits)
	if err != nil {
		return fail(fmt.Errorf("edit %s: %w", p.Path, err))
	}
	trusted := tool.IsTrustedPathAt(snapshot.Path, rt.trustedPaths(cfg), rt.WorkingDir)
	rt.Observer.ToolCall(core.ToolCall{Name: "edit", Target: p.Path, Detail: fmt.Sprintf("replace %s in %d edit(s)", countNoun(plan.Replacements, "occurrence"), len(edits)), Reason: reason, Diff: plan.Diff, Trusted: trusted})
	announced = true
	choice := core.TrustOnce
	dir := filepath.Dir(snapshot.Path)
	if !trusted {
		var err error
		choice, err = confirmPath(rt, fmt.Sprintf("Apply this edit to %s?", p.Path), dir)
		if err != nil {
			return fail(fmt.Errorf("user interaction error: %w", err))
		}
		if choice == core.TrustDeny {
			rt.Observer.ToolResult(core.ToolResult{Skipped: true, Message: "Skipped"})
			return fmt.Sprintf("[edit skipped]\nFILE: %s\nUSER DECLINED: the file was not changed.", p.Path), nil
		}
	}
	if err := snapshot.commit(ctx, []byte(plan.Content)); err != nil {
		return fail(fmt.Errorf("edit %s: %w; read the current file before retrying", p.Path, err))
	}
	grantFilePathTrust(rt, choice, dir, snapshot.parent)
	rt.Observer.ToolResult(core.ToolResult{OK: true, Message: "edited " + p.Path})
	out := fmt.Sprintf("[edit result]\nFILE: %s\nREPLACED: %s\nFIRST_CHANGED_LINE: %d\nLINES: %d",
		p.Path, countNoun(plan.Replacements, "occurrence"), plan.FirstLine, lineCount(plan.Content))
	// Show the region around the change: without it the model reads the file
	// again just to confirm the edit landed where it meant, which is a whole call
	// for bytes it already had.
	if region := changedRegion(plan.Content, plan.FirstLine, 3); region != "" {
		out += "\n" + region
	}
	if plan.LineEndingAdjusted {
		out += "\nMATCH: CRLF/LF differences tolerated; replacement line endings follow the matched range or uniform file style."
	}
	out += gofmtNote(snapshot.Path, plan.Content)
	return out, nil
}

// runBatchEdit applies one plan across several files. It exists because the
// alternative costs a whole model round trip per file: the same change in three
// places is one decision, and approving it three times teaches the user to stop
// reading the diffs.
//
// The safety model is the single-file one, repeated per file: each snapshot is
// captured and planned BEFORE approval (so the diff the user sees is the plan that
// runs), and each commit rechecks its snapshot. What is different is the failure
// mode: files commit in order, and the first failure stops the batch and reports
// exactly which files were and were not changed. A partial batch is reported, not
// hidden — the alternative is a rollback that would itself need a second approval.
func runBatchEdit(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, fields map[string]json.RawMessage) (string, error) {
	for key := range fields {
		if key != "files" {
			return "", fmt.Errorf("edit payload: a multi-file edit takes only `files`; %q does not belong beside it", key)
		}
	}
	var files []batchEditFile
	if err := json.Unmarshal(fields["files"], &files); err != nil {
		return "", fmt.Errorf("edit payload: files: %w", err)
	}
	if len(files) == 0 || len(files) > batchEditMaxFiles {
		return "", fmt.Errorf("edit files needs 1–%d entries", batchEditMaxFiles)
	}

	type planned struct {
		path     string
		snapshot *fileSnapshot
		plan     editPlan
	}
	var plans []planned
	seen := make(map[string]bool, len(files))
	// The bounds are payload bounds, so they are checked before a single file is
	// read: a refusal discovered after planning file one would report a misleading
	// cause and do needless work.
	totalEdits := 0
	for i, file := range files {
		if strings.TrimSpace(file.Path) == "" {
			return "", fmt.Errorf("edit files[%d] needs a non-empty path", i)
		}
		totalEdits += len(file.Edits)
	}
	if totalEdits > batchEditMaxEdits {
		return "", fmt.Errorf("edit files carries %d edits in total; at most %d per call", totalEdits, batchEditMaxEdits)
	}
	total := 0
	for i, file := range files {
		if strings.TrimSpace(file.Path) == "" {
			return "", fmt.Errorf("edit files[%d] needs a non-empty path", i)
		}
		path := rt.resolvePath(file.Path)
		if seen[path] {
			return "", fmt.Errorf("edit files[%d] repeats %s; give each file one entry with all of its edits", i, path)
		}
		seen[path] = true
		snapshot, err := captureFileSnapshot(ctx, path)
		if err != nil {
			return "", fmt.Errorf("edit %s: %w", path, err)
		}
		plan, err := planFileEdits(string(snapshot.Data), file.Edits)
		if err != nil {
			return "", fmt.Errorf("edit %s: %w", path, err)
		}
		total += plan.Replacements
		plans = append(plans, planned{path: path, snapshot: snapshot, plan: plan})
	}

	// One card for the batch: the target names how many files, the detail how many
	// replacements, and the body concatenates each file's own diff.
	var preview strings.Builder
	for _, p := range plans {
		if preview.Len() > 0 {
			preview.WriteString("\n\n")
		}
		fmt.Fprintf(&preview, "── %s ──\n%s", p.path, p.plan.Diff)
	}
	diff := preview.String()
	if len(diff) > batchEditPreviewMax {
		diff = diff[:batchEditPreviewMax] + "\n… preview truncated; every planned file is still approved as one operation"
	}
	trusted := true
	for _, p := range plans {
		if !tool.IsTrustedPathAt(p.snapshot.Path, rt.trustedPaths(cfg), rt.WorkingDir) {
			trusted = false
			break
		}
	}
	rt.Observer.ToolCall(core.ToolCall{
		Name:    "edit",
		Target:  fmt.Sprintf("%d files", len(plans)),
		Detail:  fmt.Sprintf("replace %s across %s", countNoun(total, "occurrence"), countNoun(len(plans), "file")),
		Reason:  reason,
		Diff:    diff,
		Trusted: trusted,
	})
	choice := core.TrustOnce
	if !trusted {
		dirs := make([]string, 0, len(plans))
		for _, p := range plans {
			dirs = append(dirs, filepath.Dir(p.snapshot.Path))
		}
		var err error
		choice, err = confirmPath(rt, fmt.Sprintf("Apply this edit to %s?", countNoun(len(plans), "file")), commonDir(dirs))
		if err != nil {
			return "", fmt.Errorf("user interaction error: %w", err)
		}
		if choice == core.TrustDeny {
			rt.Observer.ToolResult(core.ToolResult{Skipped: true, Message: "Skipped"})
			return fmt.Sprintf("[edit skipped]\nFILES: %d\nUSER DECLINED: no file was changed.", len(plans)), nil
		}
	}

	// Commit in plan order. A failure stops the batch: the remaining files were
	// planned against a world the failed one was meant to make, and carrying on
	// would apply half a change with no record of the intent.
	committed := 0
	for _, p := range plans {
		if err := p.snapshot.commit(ctx, []byte(p.plan.Content)); err != nil {
			rt.Observer.ToolResult(core.ToolResult{Message: fmt.Sprintf("applied %d of %d files, then %s failed", committed, len(plans), p.path)})
			return "", fmt.Errorf("edit %s: %w; %d of %d file(s) were changed before it and were kept", p.path, err, committed, len(plans))
		}
		committed++
		grantFilePathTrust(rt, choice, filepath.Dir(p.snapshot.Path), p.snapshot.parent)
	}
	rt.Observer.ToolResult(core.ToolResult{OK: true, Message: fmt.Sprintf("edited %s", countNoun(len(plans), "file"))})

	var out strings.Builder
	fmt.Fprintf(&out, "[edit result]\nFILES: %d\nREPLACED: %s", len(plans), countNoun(total, "occurrence"))
	for _, p := range plans {
		fmt.Fprintf(&out, "\n\nFILE: %s\nFIRST_CHANGED_LINE: %d\nLINES: %d", p.path, p.plan.FirstLine, lineCount(p.plan.Content))
		if region := changedRegion(p.plan.Content, p.plan.FirstLine, 2); region != "" {
			out.WriteString("\n")
			out.WriteString(region)
		}
		if p.plan.LineEndingAdjusted {
			out.WriteString("\nMATCH: CRLF/LF differences tolerated for this file.")
		}
		out.WriteString(gofmtNote(p.snapshot.Path, p.plan.Content))
		if out.Len() > batchEditReportMax {
			out.WriteString("\n… report truncated; read the remaining files to confirm their regions")
			break
		}
	}
	return out.String(), nil
}

// commonDir is the deepest directory that contains every path, i.e. the narrowest
// grant a multi-file approval can honestly ask for. It walks up from the first
// path while the others no longer share the prefix.
func commonDir(dirs []string) string {
	if len(dirs) == 0 {
		return ""
	}
	common := dirs[0]
	for _, dir := range dirs[1:] {
		for common != "" && !strings.HasPrefix(dir+string(filepath.Separator), common+string(filepath.Separator)) {
			parent := filepath.Dir(common)
			if parent == common {
				return common
			}
			common = parent
		}
		if common == "" {
			return ""
		}
	}
	return common
}

func runWrite(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	var p writePayload
	if fields, err := decodeFilePayload(payload, &p, "path", "content"); err != nil {
		return "", fmt.Errorf("write payload: %w", payloadHint("write", fields, err))
	}
	if strings.TrimSpace(p.Path) == "" {
		return "", fmt.Errorf("write requires a non-empty path")
	}
	p.Path = rt.resolvePath(p.Path)
	announced := false
	fail := func(err error) (string, error) {
		if !announced {
			rt.Observer.ToolCall(core.ToolCall{Name: "write", Target: p.Path, Reason: reason})
		}
		rt.Observer.ToolResult(core.ToolResult{Message: err.Error()})
		return "", err
	}
	if !utf8.ValidString(p.Content) || strings.IndexByte(p.Content, 0) >= 0 {
		return fail(fmt.Errorf("write content must be UTF-8 text without NUL bytes"))
	}
	if len(p.Content) > maxEditableFileBytes {
		return fail(fmt.Errorf("write content exceeds 16 MiB"))
	}
	target, err := captureCreateTarget(ctx, p.Path)
	if err != nil {
		return fail(fmt.Errorf("write %s: %w", p.Path, err))
	}
	n := lineCount(p.Content)
	trusted := tool.IsTrustedPathAt(target.Path, rt.trustedPaths(cfg), rt.WorkingDir)
	rt.Observer.ToolCall(core.ToolCall{Name: "write", Target: p.Path, Detail: fmt.Sprintf("create %s", countNoun(n, "line")), Reason: reason, Diff: diffNewFile(p.Content), Trusted: trusted})
	announced = true
	choice := core.TrustOnce
	dir := filepath.Dir(target.Path)
	if !trusted {
		var err error
		choice, err = confirmPath(rt, fmt.Sprintf("Create %s?", p.Path), dir)
		if err != nil {
			return fail(fmt.Errorf("user interaction error: %w", err))
		}
		if choice == core.TrustDeny {
			rt.Observer.ToolResult(core.ToolResult{Skipped: true, Message: "Skipped"})
			return fmt.Sprintf("[write skipped]\nFILE: %s\nUSER DECLINED: no file was created.", p.Path), nil
		}
	}
	if err := target.commit(ctx, []byte(p.Content)); err != nil {
		return fail(fmt.Errorf("write %s: %w", p.Path, err))
	}
	grantFilePathTrust(rt, choice, dir, target.parent)
	rt.Observer.ToolResult(core.ToolResult{OK: true, Message: "created " + p.Path})
	return fmt.Sprintf("[write result]\nFILE: %s\nCREATED: %s%s", p.Path, countNoun(n, "line"), gofmtNote(p.Path, p.Content)), nil
}

// A rejected/stale operation must not grant trust to a substituted directory.
func grantFilePathTrust(rt *Runtime, choice core.TrustChoice, dir string, parent fileParent) {
	if choice != core.TrustSession && choice != core.TrustPersist {
		return
	}
	if err := parent.verify(context.Background()); err != nil {
		rt.Observer.Notice("file committed, but directory trust was not granted: " + err.Error())
		return
	}
	applyPathTrust(rt, choice, dir)
}

func diffNewFile(content string) string {
	var w fileEditPreviewWriter
	w.line("", "@@ new file @@")
	w.block("+ ", content)
	if w.truncated {
		w.body.WriteString(fileEditPreviewNotice)
	}
	return strings.TrimRight(w.body.String(), "\n")
}

// changedRegion renders the lines around a change, numbered like the read tool's
// output, so the model can see the landing without a follow-up read. It is a
// window, not the file: three lines either side, and "" when there is nothing to
// show (a line number outside the content, which a plan should never produce).
func changedRegion(content string, firstLine, context int) string {
	if firstLine < 1 {
		return ""
	}
	lines := strings.Split(content, "\n")
	// A trailing newline yields a final empty element; it is not a line.
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	if len(lines) == 0 {
		// Deleting the file's only content leaves nothing to window. Say so: the
		// header still reports the line count, and silence next to "LINES: 0" is a
		// puzzle the model resolves by reading the file again.
		return "CHANGED: the file is now empty"
	}
	// Deleting at the end of a file leaves FirstLine past the last surviving line.
	// Clamp instead of giving up: returning nothing showed the model "changed line
	// 151" beside "150 lines", which reads as a contradiction and sends it back to
	// read the file — the very round trip this window exists to save.
	firstLine = min(firstLine, len(lines))
	start := max(1, firstLine-context)
	end := min(len(lines), firstLine+context)
	var b strings.Builder
	b.WriteString("CHANGED:\n")
	for i := start; i <= end; i++ {
		marker := " "
		if i == firstLine {
			marker = ">"
		}
		fmt.Fprintf(&b, "%s %5d\t%s\n", marker, i, lines[i-1])
	}
	return strings.TrimRight(b.String(), "\n")
}

func lineCount(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

func countNoun(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// gofmtNote reports whether a .go file the tool just wrote is not gofmt-clean.
//
// It reports rather than rewrites: the user approved exact bytes, and reformatting
// them after approval would silently break that review. A note costs one line and
// removes the "did it land formatted?" read — `make verify` still fails the build
// later if it was missed, but this catches it in the same step.
func gofmtNote(path, content string) string {
	if filepath.Ext(path) != ".go" {
		return ""
	}
	formatted, err := format.Source([]byte(content))
	if err != nil {
		return "\nGOFMT: file does not parse; formatting was not checked"
	}
	if !bytes.Equal(formatted, []byte(content)) {
		return "\nGOFMT: not formatted; run gofmt -w " + path
	}
	return ""
}
