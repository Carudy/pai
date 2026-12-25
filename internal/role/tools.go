package role

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Carudy/pai/internal/chat"
	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/prompts"
	"github.com/Carudy/pai/internal/tool"
)

// confirmTitle annotates a confirmation with how many commands it covers, so a
// long "aa && bb && conv" is obvious at the moment of approving it.
func confirmTitle(verb, cmd string) string {
	if n := len(tool.SplitSegments(cmd)); n > 1 {
		return fmt.Sprintf("%s (%d commands)", verb, n)
	}
	return verb
}

// trustedList merges the run's session-trusted names with the config list,
// without mutating cfg.TrustedCmds.
func (rt *Runtime) trustedList(cfg *config.UserConfig) []string {
	if len(rt.TrustedCmds) == 0 {
		return cfg.TrustedCmds
	}
	return append(append([]string{}, cfg.TrustedCmds...), rt.TrustedCmds...)
}

// trustedPaths merges the run's session-trusted directories with the config list.
func (rt *Runtime) trustedPaths(cfg *config.UserConfig) []string {
	if len(rt.TrustedPaths) == 0 {
		return cfg.TrustedPaths
	}
	return append(append([]string{}, cfg.TrustedPaths...), rt.TrustedPaths...)
}

// segmentTexts returns a chained command's segments verbatim, for display by a UI
// that cannot run tool.SplitSegments itself.
func segmentTexts(cmd string) []string {
	segs := tool.SplitSegments(cmd)
	out := make([]string, len(segs))
	for i, s := range segs {
		out[i] = s.Src
	}
	return out
}

// confirmCommand asks about an untrusted command, offering the trust choices when
// the prompter supports them and a plain yes/no otherwise. With no trustable names
// — a loop, a group, a heredoc to an interpreter — there is nothing to scope a
// "trust from now on" to, so it asks a plain yes/no rather than offering a grant
// that could not be limited.
func confirmCommand(rt *Runtime, title string, untrusted []string) (core.TrustChoice, error) {
	if rt.TrustAll {
		return core.TrustSession, nil
	}
	if len(untrusted) > 0 {
		if conv, ok := rt.Prompter.(core.CommandConfirmer); ok {
			return conv.ConfirmCommand(title, untrusted)
		}
	}
	ok, err := rt.Prompter.Confirm(title)
	if err != nil {
		return core.TrustDeny, err
	}
	if ok {
		return core.TrustOnce, nil
	}
	return core.TrustDeny, nil
}

// unsafeTrustNames are interpreters and wrappers: trusting one of them would let
// anything run, so "trust from now on" is downgraded to session scope for them.
var unsafeTrustNames = map[string]bool{
	"sudo": true, "doas": true, "su": true, "env": true, "xargs": true,
	"sh": true, "bash": true, "zsh": true, "fish": true, "eval": true,
	"exec": true, "nohup": true, "nice": true, "timeout": true, "stdbuf": true, "command": true,
}

// confirmPath asks about a file change outside the trusted paths, offering the
// trust choices when the prompter supports them and a plain yes/no otherwise.
func confirmPath(rt *Runtime, title, dir string) (core.TrustChoice, error) {
	if rt.TrustAll {
		return core.TrustSession, nil
	}
	if pc, ok := rt.Prompter.(core.PathConfirmer); ok {
		return pc.ConfirmPath(title, dir)
	}
	ok, err := rt.Prompter.Confirm(title)
	if err != nil {
		return core.TrustDeny, err
	}
	if ok {
		return core.TrustOnce, nil
	}
	return core.TrustDeny, nil
}

// applyPathTrust records a directory trust choice. Trusting the filesystem root
// for every future run is refused (session only), and the outcome is reported.
func applyPathTrust(rt *Runtime, choice core.TrustChoice, dir string) {
	if (choice != core.TrustSession && choice != core.TrustPersist) || dir == "" {
		return
	}
	if choice == core.TrustPersist {
		if dir == string(filepath.Separator) {
			rt.Observer.Notice("refusing to trust the filesystem root for every session; trusted for this one")
		} else if err := config.AddTrustedPath(dir); err != nil {
			rt.Observer.Notice("could not save trusted path: " + err.Error())
		} else {
			rt.Observer.Notice("trusted from now on: " + dir)
		}
	}
	rt.TrustedPaths = append(rt.TrustedPaths, dir)
}

// applyTrust records a trust choice for the flagged command names. Persisting is
// downgraded to session scope when a name is an interpreter, and every outcome
// is reported, so "always" is never silently overbroad.
func applyTrust(rt *Runtime, choice core.TrustChoice, names []string) {
	if (choice != core.TrustSession && choice != core.TrustPersist) || len(names) == 0 {
		return
	}
	if choice == core.TrustPersist {
		var unsafe []string
		for _, n := range names {
			if unsafeTrustNames[n] {
				unsafe = append(unsafe, n)
			}
		}
		switch {
		case len(unsafe) > 0:
			rt.Observer.Notice(fmt.Sprintf("%s can run anything; trusted for this session only", strings.Join(unsafe, ", ")))
		default:
			if err := config.AddTrustedCmds(names...); err != nil {
				rt.Observer.Notice("could not save trusted commands: " + err.Error())
			} else {
				rt.Observer.Notice("trusted from now on: " + strings.Join(names, ", "))
			}
		}
	}
	rt.TrustedCmds = append(rt.TrustedCmds, names...)
}

// toolHandler executes a single tool. It reports progress through the Runtime's
// Observer and returns the observation text to append to the conversation
// history (including its bracketed label), so the model can read the result on
// the next turn.
type toolHandler func(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error)

// toolHandlers maps a tool name to its implementation. Names must match the
// files in internal/prompts/tools/*.toml; checkToolCoverage enforces that a role
// can never declare a tool that has no handler here.
var toolHandlers = map[string]toolHandler{
	"execute":     runExecute,
	"remote":      runRemote,
	"websearch":   runWebsearch,
	"fetch":       runFetch,
	"papersearch": runPapersearch,
	"mail":        runMail,
	"remote_mail": runRemoteMail,
	"task_add":    runTaskAdd,
	"task_claim":  runTaskClaim,
	"task_update": runTaskUpdate,
	"task_list":   runTaskList,
	"read":        runRead,
	"edit":        runEdit,
	"write":       runWrite,
}

// checkToolCoverage fails fast when a role declares a tool that cannot run.
// Built-ins need a Go handler; custom CLI tools need a CLI spec; HTTP tools are
// declared but not executable until Tool P3. A manually constructed prompt with
// no Resolved set falls back to the built-in handler check.
func checkToolCoverage(rp *chat.RolePrompt) error {
	// A tool without a shape renders in the tail as a name and a brief with no
	// payload line, which is the exact case the tail exists to prevent. Fail at
	// startup instead of silently going back to rejected calls.
	missingShape := func(name string) error {
		return fmt.Errorf("tool %q has no payload shape; add `shape` to internal/prompts/tools/%s.toml", name, name)
	}
	if len(rp.Resolved.Tools) == 0 && len(rp.Tools) > 0 {
		for _, t := range rp.Tools {
			if _, ok := toolHandlers[t.Name]; !ok {
				return fmt.Errorf("role %q declares tool %q, which has no handler", rp.Name, t.Name)
			}
			if strings.TrimSpace(t.Shape) == "" {
				return missingShape(t.Name)
			}
		}
		return nil
	}
	for _, t := range rp.Resolved.Tools {
		if strings.TrimSpace(t.Shape) == "" {
			return missingShape(t.Name)
		}
		switch t.Kind {
		case prompts.ToolBuiltin:
			if _, ok := toolHandlers[t.Name]; !ok {
				return fmt.Errorf("role %q declares tool %q, which has no handler", rp.Name, t.Name)
			}
		case prompts.ToolCLI:
			if t.CLI == nil {
				return fmt.Errorf("role %q declares CLI tool %q without a [cli] table", rp.Name, t.Name)
			}
		case prompts.ToolHTTP:
			if t.HTTP == nil {
				return fmt.Errorf("role %q declares HTTP tool %q without an [http] table", rp.Name, t.Name)
			}
		default:
			return fmt.Errorf("role %q declares tool %q with unsupported kind %q", rp.Name, t.Name, t.Kind)
		}
	}
	return nil
}

// toolStream routes a tool's streamed output through the observer, so the
// adapter owns how it is displayed.
func toolStream(rt *Runtime) core.WriterFunc {
	return func(p []byte) (int, error) {
		rt.Observer.ToolOutput(string(p))
		return len(p), nil
	}
}

// cancelled is the result of a user declining to run a tool.
func cancelled() tool.ExecResult {
	return tool.ExecResult{ExitCode: -1, Output: tool.CancelledOutput}
}

// report renders a tool outcome to the observer.
func report(rt *Runtime, output tool.ExecResult, execErr error, okMsg string) {
	switch {
	case errors.Is(execErr, context.Canceled):
		rt.Observer.ToolResult(core.ToolResult{Message: "Interrupted"})
	case output.Output == tool.CancelledOutput:
		rt.Observer.ToolResult(core.ToolResult{Skipped: true, Message: "Skipped"})
	case output.TimedOut:
		// A timeout has no error, so it would otherwise read as a success.
		rt.Observer.ToolResult(core.ToolResult{Message: "Command timed out", Detail: output.Output})
	case execErr != nil:
		rt.Observer.ToolResult(core.ToolResult{
			Message: fmt.Sprintf("%s: %v", okMsg, execErr),
			Detail:  output.Output,
		})
	default:
		rt.Observer.ToolResult(core.ToolResult{OK: true, Message: okMsg})
	}
}

// execPayload is the object form of the execute tool's payload. The plain string
// form (a bare command) is still accepted and means "no explicit directory".
type execPayload struct {
	Cmd string `json:"cmd"`
	Dir string `json:"dir"`
	// TimeoutMs bounds this one command, overriding the configured CmdTimeout. A
	// long build can ask for more time without raising the limit for every later
	// command in the session; zero keeps the configured behaviour.
	TimeoutMs int `json:"timeout_ms,omitempty"`
}

// parseExecPayload accepts either a JSON string (the command) or the
// {"cmd":...,"dir":...} object, so the common case stays a bare command.
func parseExecPayload(payload json.RawMessage) (execPayload, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var cmd string
		if err := json.Unmarshal(trimmed, &cmd); err != nil {
			return execPayload{}, fmt.Errorf("execute payload: %w", err)
		}
		return execPayload{Cmd: cmd}, nil
	}
	var p execPayload
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return execPayload{}, fmt.Errorf("execute payload: %w", err)
	}
	return p, nil
}

// resolveExecDir resolves the optional directory an execute command runs in. Empty
// means the run's working directory; a relative dir is joined onto it (or the
// process cwd when there is none), so the model can name a subdirectory without
// knowing its absolute path. The result must be an existing directory, so a bad
// dir is reported before the command runs.
func resolveExecDir(workingDir, dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return workingDir, nil
	}
	if !filepath.IsAbs(dir) {
		if workingDir != "" {
			dir = filepath.Join(workingDir, dir)
		} else if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("working directory %q: %w", dir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("working directory %q is not a directory", dir)
	}
	return dir, nil
}

// runExecute runs a shell command locally.
func runExecute(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	p, err := parseExecPayload(payload)
	if err != nil {
		return "", err
	}
	cmd := p.Cmd
	dir, err := resolveExecDir(rt.WorkingDir, p.Dir)
	if err != nil {
		return "", err
	}

	trusted := rt.trustedList(cfg)
	// A read is already unconfirmed (ConfirmRead is off by default), so confirming
	// the same read just because it went through the shell teaches the user to
	// approve without looking. The predicate is name-based and tiny: anything with
	// an execution surface still asks.
	isTrusted := tool.IsTrusted(cmd, trusted) || tool.IsReadOnly(cmd)
	call := core.ToolCall{
		Name:              "execute",
		Target:            tool.Shell(),
		Detail:            cmd,
		Reason:            reason,
		Trusted:           isTrusted,
		CommandSegments:   segmentTexts(cmd),
		UntrustedSegments: tool.UntrustedSegments(cmd, trusted),
	}
	// Surface only a directory the model asked for; the implicit default is not
	// worth a line in every confirmation.
	if strings.TrimSpace(p.Dir) != "" {
		call.Dir = dir
	}
	rt.Observer.ToolCall(call)

	if !isTrusted {
		names := tool.UntrustedNames(cmd, trusted)
		choice, err := confirmCommand(rt, confirmTitle("Execute this command?", cmd), names)
		if err != nil {
			return "", fmt.Errorf("user interaction error: %w", err)
		}
		if choice == core.TrustDeny {
			output := cancelled()
			report(rt, output, nil, "Command succeeded")
			return observation("exec", nil, output, execTruncate(cfg)), nil
		}
		applyTrust(rt, choice, names)
	}

	// Bound one command: a per-call timeout wins, then the configured default. Zero
	// leaves it unbounded; the user's Ctrl+C stops a running command instead.
	if d := p.TimeoutMs; d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(d)*time.Millisecond)
		defer cancel()
	} else if d := cfg.CmdTimeout; d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}

	output, execErr := tool.ExecuteCommandAt(ctx, cmd, dir, toolStream(rt))
	report(rt, output, execErr, "Command succeeded")
	return observation("exec", execErr, output, execTruncate(cfg)), nil
}

// runRemote runs a command on a remote host over SSH.
func runRemote(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	var rp tool.RemotePayload
	if err := json.Unmarshal(payload, &rp); err != nil {
		return "", fmt.Errorf("remote payload: %w", err)
	}
	if rt.Remote == nil {
		rm, err := tool.NewRemoteManager(cfg.RemoteShell)
		if err != nil {
			return "", fmt.Errorf("init remote sessions: %w", err)
		}
		rt.Remote = rm
	}

	trusted := rt.trustedList(cfg)
	isTrusted := tool.IsTrusted(rp.Cmd, trusted)
	rt.Observer.ToolCall(core.ToolCall{
		Name:              "remote",
		Target:            rp.Host,
		Detail:            rp.Cmd,
		Reason:            reason,
		Trusted:           isTrusted,
		CommandSegments:   segmentTexts(rp.Cmd),
		UntrustedSegments: tool.UntrustedSegments(rp.Cmd, trusted),
	})

	if !isTrusted {
		names := tool.UntrustedNames(rp.Cmd, trusted)
		choice, err := confirmCommand(rt, confirmTitle(fmt.Sprintf("Run on %s?", rp.Host), rp.Cmd), names)
		if err != nil {
			return "", fmt.Errorf("user interaction error: %w", err)
		}
		if choice == core.TrustDeny {
			output := cancelled()
			report(rt, output, nil, "Remote command succeeded")
			return observation("remote", nil, output, execTruncate(cfg)), nil
		}
		applyTrust(rt, choice, names)
	}

	// Same budget as a local command; applied after confirmation so the user's
	// deliberation is not counted against the command's time.
	if d := cfg.CmdTimeout; d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}

	output, execErr := rt.Remote.ExecuteRemote(ctx, rp, toolStream(rt))
	report(rt, output, execErr, "Remote command succeeded")
	return observation("remote", execErr, output, execTruncate(cfg)), nil
}

// mailPayload is the mail tool's object payload.
type mailPayload struct {
	To   string `json:"to"`
	Text string `json:"text"`
}

// runMail hands a short message to another session. The host decides which
// targets exist and when they wake; this handler only validates the shape and
// reports the queue outcome. Mail never grants trust: the receiver's own tools
// and confirmations still apply.
func runMail(_ context.Context, _ *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	var p mailPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return "", fmt.Errorf("mail payload: %w", err)
	}
	to, text := strings.TrimSpace(p.To), strings.TrimSpace(p.Text)
	if to == "" || text == "" {
		return "", errors.New(`mail needs both "to" and "text"`)
	}

	rt.Observer.ToolCall(core.ToolCall{Name: "mail", Target: to, Detail: text, Reason: reason})
	if rt.Mailer == nil {
		rt.Observer.ToolResult(core.ToolResult{Message: "Session mail is unavailable here"})
		return "[tool error]\nTOOL: mail\nERROR: this run cannot deliver session mail", nil
	}
	sent, err := rt.Mailer.DeliverMail(to, text, core.MailMeta{Trace: rt.Trace, Hops: rt.Hops + 1})
	if err != nil {
		rt.Observer.ToolResult(core.ToolResult{Message: "Mail failed: " + err.Error()})
		return fmt.Sprintf("[tool error]\nTOOL: mail\nTO: %s\nERROR: %v", to, err), nil
	}
	rt.Observer.ToolResult(core.ToolResult{OK: true, Message: "queued mail to " + to})
	overview := fmt.Sprintf("TO: %s\n", to)
	if sent > 1 {
		overview = fmt.Sprintf("TO: %s (%d recipients)\n", to, sent)
	}
	return fmt.Sprintf("[mail queued]\n%sHOP: %d/%d\nTEXT:\n%s", overview, rt.Hops+1, core.MaxMailHops, text), nil
}

// remoteMailPayload is the remote_mail tool's object payload: `to` is a full
// remote address "<session>@<host>".
type remoteMailPayload struct {
	To   string `json:"to"`
	Text string `json:"text"`
}

// runRemoteMail sends a message to a session on another host. The sender address
// comes from the host (RemoteSelf), never from the model's payload, so a peer
// knows who actually wrote the message.
func runRemoteMail(_ context.Context, _ *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	var p remoteMailPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return "", fmt.Errorf("remote_mail payload: %w", err)
	}
	to, text := strings.TrimSpace(p.To), strings.TrimSpace(p.Text)
	if to == "" || text == "" {
		return "", errors.New(`remote_mail needs both "to" and "text"`)
	}

	rt.Observer.ToolCall(core.ToolCall{Name: "remote_mail", Target: to, Detail: text, Reason: reason})
	if rt.RemoteMailer == nil {
		rt.Observer.ToolResult(core.ToolResult{Message: "Remote mail is unavailable here"})
		return "[tool error]\nTOOL: remote_mail\nERROR: this run has no remote address book; add peers.toml", nil
	}
	if rt.RemoteSelf == "" {
		rt.Observer.ToolResult(core.ToolResult{Message: "Remote mail needs a host name"})
		return "[tool error]\nTOOL: remote_mail\nERROR: set [host] name in peers.toml so this session has a sender address", nil
	}
	sent, err := rt.RemoteMailer.DeliverRemoteMail(rt.RemoteSelf, to, text, core.MailMeta{Trace: rt.Trace, Hops: rt.Hops + 1})
	if err != nil {
		rt.Observer.ToolResult(core.ToolResult{Message: "Remote mail failed: " + err.Error()})
		return fmt.Sprintf("[tool error]\nTOOL: remote_mail\nTO: %s\nERROR: %v", to, err), nil
	}
	rt.Observer.ToolResult(core.ToolResult{OK: true, Message: "queued remote mail to " + to})
	return fmt.Sprintf("[remote mail queued]\nFROM: %s\nTO: %s (%d reply)\nHOP: %d/%d\nTEXT:\n%s",
		rt.RemoteSelf, to, sent, rt.Hops+1, core.MaxMailHops, text), nil
}

// runWebsearch searches the web for current information. A search failure is
// non-fatal: the error is fed back so the agent can adapt.
func runWebsearch(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	req, err := tool.DecodeSearchRequest(payload)
	if err != nil {
		return "", fmt.Errorf("websearch payload: %w", err)
	}

	rt.Observer.ToolCall(core.ToolCall{
		Name:   "websearch",
		Detail: req.Query,
		Reason: reason,
	})

	sr, err := tool.Search(ctx, req, tool.SearchKeys{
		Order:   cfg.SearchOrder(),
		Brave:   cfg.BraveAPIKey,
		Tavily:  cfg.TavilyAPIKey,
		Searxng: cfg.SearxngURL,
	})
	if err != nil {
		rt.Observer.ToolResult(core.ToolResult{Message: fmt.Sprintf("Web search failed: %v", err)})
		return fmt.Sprintf("[search error]\nSEARCH QUERY: %s\nERROR: %v", req.Query, err), nil
	}

	// The provider is asked for the number of results it should show; an answer
	// that came up shorter than requested is the provider's, not a slice we made.
	message := fmt.Sprintf("%s · %d results in %.2fs", sr.Provider, len(sr.Results), sr.ResponseTime)
	if len(sr.Attempted) > 0 {
		message += " (fell back: " + strings.Join(sr.Attempted, "; ") + ")"
	}
	rt.Observer.ToolResult(core.ToolResult{
		OK:      true,
		Message: message,
		Detail:  searchPreview(sr),
	})

	observation := fmt.Sprintf("SEARCH QUERY: %s\nRESULTS:\n%s",
		req.Query, searchTruncate(cfg).Apply(sr.Format()))
	return "[search result]\n" + observation, nil
}

// runFetch GETs a public web page and returns its readable text. Failures are
// observations, not loop errors, so the model can try another URL.
func runFetch(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	req, err := tool.DecodeFetchRequest(payload)
	if err != nil {
		return "", fmt.Errorf("fetch payload: %w", err)
	}

	rt.Observer.ToolCall(core.ToolCall{
		Name:   "fetch",
		Target: req.URL,
		Reason: reason,
	})
	res, err := tool.FetchPage(ctx, req)
	if err != nil {
		rt.Observer.ToolResult(core.ToolResult{Message: fmt.Sprintf("Fetch failed: %v", err)})
		return fmt.Sprintf("[fetch error]\nURL: %s\nERROR: %v", req.URL, err), nil
	}

	message := fmt.Sprintf("Fetched %s", res.FinalURL)
	if res.Title != "" {
		message += " (" + res.Title + ")"
	}
	rt.Observer.ToolResult(core.ToolResult{OK: true, Message: message})
	return "[fetch result]\n" + res.Format(), nil
}

// Paper metadata stays in complete records rather than using command-style
// head/tail truncation, which can separate an abstract from its identifier.
func runPapersearch(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage) (string, error) {
	key := cfg.OpenAlexAPIKey
	return runPapersearchWith(ctx, cfg, rt, reason, payload, func(ctx context.Context, req tool.PaperSearchRequest, email string) (*tool.PaperSearchResult, error) {
		return tool.PaperSearchWithKey(ctx, req, email, key)
	})
}

func runPapersearchWith(ctx context.Context, cfg *config.UserConfig, rt *Runtime, reason string, payload json.RawMessage,
	search func(context.Context, tool.PaperSearchRequest, string) (*tool.PaperSearchResult, error)) (string, error) {
	var req tool.PaperSearchRequest
	err := json.Unmarshal(payload, &req)
	if err == nil {
		err = req.Normalize(cfg.PaperSearchSource)
	}
	rt.Observer.ToolCall(core.ToolCall{Name: "papersearch", Target: req.Source, Detail: req.Query, Reason: reason})
	if err != nil {
		rt.Observer.ToolResult(core.ToolResult{Message: fmt.Sprintf("Paper search failed: %v", err)})
		return fmt.Sprintf("[tool error]\nTOOL: papersearch\nERROR: %v", err), nil
	}

	sr, err := search(ctx, req, cfg.PaperSearchEmail)
	if err != nil {
		rt.Observer.ToolResult(core.ToolResult{Message: fmt.Sprintf("Paper search failed: %v", err)})
		return fmt.Sprintf("[papersearch error]\nSOURCE: %s\nQUERY: %s\nERROR: %v", req.Source, req.Query, err), nil
	}
	var preview strings.Builder
	for i, p := range sr.Papers {
		fmt.Fprintf(&preview, "%d. %s\n", i+1, p.Title)
	}
	// A fallback means the strict query matched nothing; say so in the user's
	// transcript rather than only inside the model's observation.
	if sr.Fallback {
		rt.Observer.Notice(fmt.Sprintf("papersearch %s: the strict query matched nothing; searched any-of keywords instead (%d candidates)", sr.Source, sr.Candidates))
	}
	message := fmt.Sprintf("%d papers from %s", len(sr.Papers), sr.Source)
	if sr.Candidates > len(sr.Papers) {
		message = fmt.Sprintf("%d of %d papers from %s", len(sr.Papers), sr.Candidates, sr.Source)
	}
	if len(sr.Sources) > 0 {
		var parts []string
		for _, s := range sr.Sources {
			if s.OK {
				parts = append(parts, fmt.Sprintf("%s %d", s.Source, s.Papers))
			} else {
				parts = append(parts, s.Source+" failed")
			}
		}
		message = fmt.Sprintf("%d papers (%s)", len(sr.Papers), strings.Join(parts, ", "))
	}
	rt.Observer.ToolResult(core.ToolResult{
		OK: true, Message: message,
		Detail: strings.TrimSpace(preview.String()),
	})
	return "[papersearch result]\n" + sr.Format(cfg.Context.PaperLimit), nil
}

// observation formats the history entry fed back to the model. The tool and its outcome
// share one header line, so an elided observation still says which tool ran and how it
// ended in a single line; the body is the output alone.
//
// The command is deliberately not repeated. The action that ran it is always the message
// before — assistant turns are never elided, and the over-run trim keeps the action — so
// the pair stays readable, and after elision the header is one line instead of three.
func observation(name string, execErr error, output tool.ExecResult, trunc chat.Truncate) string {
	status := fmt.Sprintf("exit code %d", output.ExitCode)
	switch {
	case output.TimedOut:
		status = "timed out"
	case execErr != nil:
		status = "error: " + execErr.Error()
	}
	return fmt.Sprintf("[%s result]: %s\n%s", name, status, trunc.Apply(output.Output))
}

// execTruncate builds the observation budget for local/remote command output.
func execTruncate(cfg *config.UserConfig) chat.Truncate {
	return chat.Truncate{
		MaxBytes:  cfg.Context.ExecLimit,
		HeadLines: cfg.Context.HeadLines,
		TailLines: cfg.Context.TailLines,
	}
}

// searchTruncate builds the observation budget for web-search results.
func searchTruncate(cfg *config.UserConfig) chat.Truncate {
	return chat.Truncate{
		MaxBytes:  cfg.Context.SearchLimit,
		HeadLines: cfg.Context.HeadLines,
		TailLines: cfg.Context.TailLines,
	}
}

// searchPreview renders the short, human-facing summary of a search (the AI
// answer plus result titles).
func searchPreview(sr *tool.SearchResult) string {
	var b strings.Builder
	if sr.Answer != "" {
		b.WriteString(sr.Answer)
		b.WriteString("\n")
	}
	for i, r := range sr.Results {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, r.Title)
	}
	return strings.TrimRight(b.String(), "\n")
}
