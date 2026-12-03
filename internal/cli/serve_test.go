package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/chat"
	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/runner"
	"github.com/Carudy/pai/internal/session"
)

func TestServeModelsIncludePresets(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	if err := os.MkdirAll(filepath.Join(cfgDir, "pai"), 0700); err != nil {
		t.Fatal(err)
	}
	body := "[app]\ndefault_model = 'deepseek:first'\npreset_models = ['openai:gpt-4o', 'deepseek:first']\n[providers.deepseek]\napi_key = ''\n"
	if err := os.WriteFile(filepath.Join(cfgDir, "pai", "config.toml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	b := &serveBackend{store: store, cwd: t.TempDir()}
	models, def, err := b.Models()
	if err != nil {
		t.Fatal(err)
	}
	if def != "deepseek:first" {
		t.Fatalf("default = %q", def)
	}
	// The default is de-duplicated against the preset of the same name.
	if strings.Join(models, ",") != "deepseek:first,openai:gpt-4o" {
		t.Fatalf("models = %v", models)
	}
}

func TestServeFlags(t *testing.T) {
	for _, args := range [][]string{{}, {"--ip", "127.0.0.1", "--port", "9384"}, {"-ip", "127.0.0.1", "-p", "9384"}} {
		f, err := parseServeFlags(args)
		if err != nil || f.ip != "127.0.0.1" || f.port != 9384 || f.maxActiveSet || f.maxResidentSet || f.activityLog || f.debugLog {
			t.Fatalf("%v: %+v %v", args, f, err)
		}
		// With no flag the limits come from config, which defaults to the built-in
		// numbers: the parser only records that the flag was absent.
		maxActive, maxResident := serveLimits(f, nil)
		if maxActive != config.DefaultMaxActiveSessions || maxResident != config.DefaultMaxResident {
			t.Fatalf("%v: limits = %d/%d", args, maxActive, maxResident)
		}
	}
	for _, args := range [][]string{{"--ip", "localhost"}, {"-p", "0"}, {"--port", "65536"}, {"--max-active-sessions", "0"}, {"--max-resident", "-1"}, {"extra"}, {"--unknown"}} {
		if _, err := parseServeFlags(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	for _, arg := range []string{"-h", "--help"} {
		if code := Run(context.Background(), io.Discard, []string{"serve", arg}); code != 0 {
			t.Fatalf("help: %d", code)
		}
	}
}

// The two bounds come from config.toml unless the corresponding flag is given.
// A zero max-resident is a real value (unbounded), so "unset" cannot be inferred
// from the number itself.
func TestServeLimitsPrecedence(t *testing.T) {
	cfg := &config.UserConfig{Serve: config.ServeConfig{MaxActiveSessions: 6, MaxResident: 9}}

	f, err := parseServeFlags(nil)
	if err != nil {
		t.Fatal(err)
	}
	if maxActive, maxResident := serveLimits(f, cfg); maxActive != 6 || maxResident != 9 {
		t.Fatalf("config limits = %d/%d, want 6/9", maxActive, maxResident)
	}

	f, err = parseServeFlags([]string{"--max-active-sessions", "20", "--max-resident", "0"})
	if err != nil {
		t.Fatal(err)
	}
	if maxActive, maxResident := serveLimits(f, cfg); maxActive != 20 || maxResident != 0 {
		t.Fatalf("flag limits = %d/%d, want 20/0", maxActive, maxResident)
	}
}

func TestServeDebugLogFlag(t *testing.T) {
	for _, args := range [][]string{{"--debug-log"}, {"--debug-log=true"}} {
		f, err := parseServeFlags(args)
		if err != nil || !f.debugLog {
			t.Fatalf("debug flag: %+v %v", f, err)
		}
	}
	f, err := parseServeFlags([]string{"--debug-log=false"})
	if err != nil || f.debugLog {
		t.Fatalf("disabled flag: %+v %v", f, err)
	}
	if !strings.Contains(serveHelp(), "--debug-log") {
		t.Fatal("missing help")
	}
	// The two logs are independent: the activity log stays concise and says
	// nothing about a probe's verdict.
	f, err = parseServeFlags([]string{"--activity-log", "--debug-log"})
	if err != nil || !f.activityLog || !f.debugLog {
		t.Fatalf("both flags: %+v %v", f, err)
	}
	// The stream is wired end to end: closing the manager ends the writer.
	m := runner.New(context.Background(), nil, 1)
	var out bytes.Buffer
	stop, err := startServeDiagnostics(m, &out)
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
	stop()
	if out.Len() != 0 {
		t.Fatal("unexpected output")
	}
}

func TestServeActivityLog(t *testing.T) {
	for _, args := range [][]string{{"--activity-log"}, {"--activity-log=true"}} {
		f, err := parseServeFlags(args)
		if err != nil || !f.activityLog {
			t.Fatalf("activity flag: %+v %v", f, err)
		}
	}
	f, err := parseServeFlags([]string{"--activity-log=false"})
	if err != nil || f.activityLog {
		t.Fatalf("disabled flag: %+v %v", f, err)
	}
	if !strings.Contains(serveHelp(), "--activity-log") {
		t.Fatal("missing help")
	}
	for _, tc := range []struct {
		e    runner.Event
		want string
	}{
		{runner.Event{Type: "tool_call", Data: core.ToolCall{Name: "execute", Target: "sh", Detail: "echo hello\nworld", Reason: "private"}}, "[one]: tool_exec execute sh echo hello world\n"},
		{runner.Event{Type: "tool_call", Data: core.ToolCall{Name: "edit", Target: "file.go", Detail: "private", Diff: "secret"}}, "[one]: tool_exec edit file.go\n"},
		{runner.Event{Type: "prompt", Data: runner.Prompt{Kind: "confirm", Title: "private"}}, "[one]: prompt confirm\n"},
		{runner.Event{Type: "done", Data: "private"}, "[one]: done\n"},
		{runner.Event{Type: "awaiting"}, "[one]: awaiting\n"},
		{runner.Event{Type: "terminate", Data: "private"}, "[one]: terminate\n"},
		{runner.Event{Type: "prompt_cancelled"}, "[one]: prompt_cancelled\n"},
		{runner.Event{Type: "reason", Data: "private"}, ""},
		{runner.Event{Type: "tool_output", Data: "secret"}, ""},
		{runner.Event{Type: "notice", Data: "secret"}, ""},
	} {
		if got := serveActivityLine(runner.Activity{Name: "one", Event: tc.e}); got != tc.want {
			t.Fatalf("%s: %q want %q", tc.e.Type, got, tc.want)
		}
	}
	if got := serveActivityText("a\n\x1bb\u202ec"); got != "a bc" {
		t.Fatalf("controls: %q", got)
	}
	if got := serveActivityText(strings.Repeat("x", 600)); len([]rune(got)) != 513 {
		t.Fatal("unbounded line")
	}
	m := runner.New(context.Background(), nil, 1)
	var out bytes.Buffer
	stop, err := startServeActivityLog(m, &out)
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
	stop()
	if out.Len() != 0 {
		t.Fatal("unexpected output")
	}
}

type blockedActivityWriter struct {
	started chan struct{}
	release chan struct{}
}

func (w blockedActivityWriter) Write(p []byte) (int, error) {
	close(w.started)
	<-w.release
	return len(p), nil
}

func TestServeActivityShutdownBound(t *testing.T) {
	m := runner.New(context.Background(), &serveBackend{}, 1)
	defer m.Close()
	w := blockedActivityWriter{make(chan struct{}), make(chan struct{})}
	defer close(w.release)
	stop, err := startServeActivityLog(m, w)
	if err != nil {
		t.Fatal(err)
	}
	// Preparation fails, but its final stopped event must reach the logger.
	if err := m.Send("bad/name", "task"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.started:
	case <-time.After(5 * time.Second):
		t.Fatal("logger did not write")
	}
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown blocked on stdout")
	}
}

// --allow-origin is repeatable, canonicalized and de-duplicated, and a value that
// is not an origin is rejected loudly rather than ignored.
func TestServeAllowOrigin(t *testing.T) {
	f, err := parseServeFlags([]string{
		"--allow-origin", "http://192.168.1.5:9384/",
		"--allow-origin", "HTTP://Pai.Lan:9384",
		"--allow-origin", "http://192.168.1.5:9384",
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"http://192.168.1.5:9384", "http://pai.lan:9384"}; !reflect.DeepEqual([]string(f.allowOrigins), want) {
		t.Fatalf("allowOrigins = %v, want %v", f.allowOrigins, want)
	}

	// An extra equal to the canonical origin adds nothing, so it is dropped.
	f, err = parseServeFlags([]string{"--public-origin", "https://pai.example.com", "--allow-origin", "https://pai.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.allowOrigins) != 0 {
		t.Fatalf("allowOrigins = %v, want none", f.allowOrigins)
	}

	for _, raw := range []string{"", "pai.example.com", "http://192.168.1.5:9384/path", "ftp://192.168.1.5", "https://user@192.168.1.5"} {
		if _, err := parseServeFlags([]string{"--allow-origin", raw}); err == nil {
			t.Errorf("accepted --allow-origin %q", raw)
		}
	}
	if help := serveHelp(); !strings.Contains(help, "--allow-origin") {
		t.Error("help does not mention --allow-origin")
	}
}

func TestServePublicOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://pai.example.com":  "https://pai.example.com",
		"https://PAI.example.com/": "https://pai.example.com",
		"http://localhost:9384/":   "http://localhost:9384",
		"https://[::1]:8443/":      "https://[::1]:8443",
	} {
		f, err := parseServeFlags([]string{"--public-origin", raw})
		if err != nil || f.publicOrigin != want {
			t.Fatalf("%q: %+v %v", raw, f, err)
		}
	}
	for _, raw := range []string{"", "pai.example.com", "//pai.example.com", "ftp://pai.example.com", "https://", "https://user:pass@pai.example.com", "https://pai.example.com/path", "https://pai.example.com//", "https://pai.example.com/%2f", "https://pai.example.com?", "https://pai.example.com?q=x", "https://pai.example.com#", "https://pai.example.com#fragment", "https://pai.example.com:", "https://pai.example.com:0", "https://pai.example.com:65536", "https://pai.example.com:abc", "https://pai.example.com:0443", "https://[example.com]", "https://::1", "https://bad host", " https://pai.example.com", "https://pai.example.com\n"} {
		if _, err := parseServeFlags([]string{"--public-origin", raw}); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	f, err := parseServeFlags([]string{"--public-origin", "https://pai.example.com/"})
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"", strings.Repeat("x", 31)} {
		t.Setenv("PAI_SERVE_TOKEN", token)
		if _, err := serveToken(f); err == nil {
			t.Fatal("public origin accepted missing/short token on loopback")
		}
	}
	token := strings.Repeat("x", 32)
	t.Setenv("PAI_SERVE_TOKEN", token)
	if got, err := serveToken(f); err != nil || got != token {
		t.Fatalf("token: %v", err)
	}
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(token+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PAI_SERVE_TOKEN", "")
	f.tokenFile = path
	if got, err := serveToken(f); err != nil || got != token {
		t.Fatalf("file token: %v", err)
	}
	help := serveHelp()
	for _, text := range []string{"--public-origin", "preserving Host", "forwarded headers are never trusted"} {
		if !strings.Contains(help, text) {
			t.Fatalf("help missing %q", text)
		}
	}
}

func TestServeToken(t *testing.T) {
	t.Setenv("PAI_SERVE_TOKEN", "")
	for _, ip := range []string{"127.0.0.1", "::1"} {
		if _, err := serveToken(serveFlags{ip: ip}); err != nil {
			t.Fatal(err)
		}
	}
	for _, ip := range []string{"0.0.0.0", "::", "192.0.2.1", "localhost"} {
		if _, err := serveToken(serveFlags{ip: ip}); err == nil {
			t.Fatalf("accepted %s", ip)
		}
	}
	t.Setenv("PAI_SERVE_TOKEN", strings.Repeat("x", 31))
	if _, err := serveToken(serveFlags{ip: "0.0.0.0"}); err == nil {
		t.Fatal("short token accepted")
	}
	path := filepath.Join(t.TempDir(), "token")
	token := strings.Repeat("y", 32)
	if err := os.WriteFile(path, []byte(" \n"+token+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := serveToken(serveFlags{ip: "0.0.0.0", tokenFile: path})
	if err != nil || got != token {
		t.Fatalf("file token: %q %v", got, err)
	}
	t.Setenv("PAI_SERVE_TOKEN", "a\nb")
	if _, err := serveToken(serveFlags{ip: "127.0.0.1"}); err == nil {
		t.Fatal("multiline accepted")
	}
}

func TestServeModelSwitch(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	if err := os.MkdirAll(filepath.Join(cfgDir, "pai"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "pai", "config.toml"), []byte("[app]\ndefault_model = 'deepseek:first'\n[providers.deepseek]\napi_key = ''\n[providers.custom]\nbase_url = 'https://example.invalid/v1/chat/completions'\napi_key = ''\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	b := &serveBackend{store: store, cwd: t.TempDir()}
	if _, err := b.Create("one", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.Append("one", core.Turn{Role: "user", Content: "keep me"}); err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"", "deepseek:", "deepseek", "missing:model", "deepseek:bad model"} {
		if err := b.SetModel("one", model); err == nil {
			t.Fatalf("accepted %q", model)
		}
	}
	if err := b.SetModel("missing", "deepseek:custom"); !errors.Is(err, runner.ErrNotFound) {
		t.Fatal(err)
	}
	if err := b.SetModel("one", " custom : free-text-model "); err != nil {
		t.Fatal(err)
	}
	if saved, err := store.Get("one"); err != nil || saved.Meta.Model != "custom:free-text-model" {
		t.Fatalf("custom provider model: %+v %v", saved, err)
	}
	if err := b.SetModel("one", " deepseek : custom "); err != nil {
		t.Fatal(err)
	}
	models, def, err := b.Models()
	if err != nil || def != "deepseek:first" || strings.Join(models, ",") != "deepseek:custom,deepseek:first" {
		t.Fatalf("models: %v %q %v", models, def, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = session.Open()
	if err != nil {
		t.Fatal(err)
	}
	b.store = store
	cfg, _, _, history, cleanup, err := b.Prepare("one")
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if cfg.DefaultModel != "deepseek:custom" || len(history) != 1 || history[0].Content != "keep me" {
		t.Fatalf("resume: %+v %v", cfg, history)
	}
}

func TestServeBackendSetWorkingDir(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	if err := os.MkdirAll(filepath.Join(cfgDir, "pai"), 0700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "pai", "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[app]\ndefault_model = 'deepseek:other'\ndefault_role = 'devops'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	processCwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		actual, err := os.Getwd()
		if err != nil || actual != processCwd {
			t.Errorf("process cwd changed: %q %v", actual, err)
		}
	})
	oldDir, newDir := t.TempDir(), t.TempDir()
	for dir, text := range map[string]string{oldDir: "old project instructions", newDir: "new project instructions"} {
		if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Create(session.Meta{Name: "workspace", Role: "coder", Model: "deepseek:test", Cwd: oldDir, Title: "keep title"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append("workspace", core.Turn{Role: "user", Kind: "input", Content: "keep history"}); err != nil {
		t.Fatal(err)
	}
	before, err := store.Get("workspace")
	if err != nil {
		t.Fatal(err)
	}
	b := &serveBackend{store: store, cwd: processCwd}
	for _, tc := range []struct{ name, session, cwd string }{
		{"empty", "workspace", ""},
		{"blank", "workspace", " \t\n"},
		{"missing directory", "workspace", filepath.Join(newDir, "missing")},
		{"file", "workspace", cfgPath},
		{"invalid name", "bad/name", newDir},
		{"missing session", "missing", newDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := b.SetWorkingDir(tc.session, tc.cwd)
			if err == nil {
				t.Fatal("invalid workspace update accepted")
			}
			if tc.session == "missing" && !errors.Is(err, runner.ErrNotFound) {
				t.Fatalf("missing session error = %v, want runner.ErrNotFound", err)
			}
			got, err := store.Get("workspace")
			if err != nil || !reflect.DeepEqual(got, before) {
				t.Fatalf("failed update changed session: %+v %v", got, err)
			}
		})
	}
	if _, err := store.Get("missing"); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("missing session created: %v", err)
	}
	relative, err := filepath.Rel(processCwd, newDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetWorkingDir("workspace", relative+"/../"+filepath.Base(newDir)); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get("workspace")
	if err != nil {
		t.Fatal(err)
	}
	if got.Meta.Cwd != newDir {
		t.Fatalf("normalized cwd = %q, want %q", got.Meta.Cwd, newDir)
	}
	got.Meta.Cwd, got.Meta.UpdatedAt = before.Meta.Cwd, before.Meta.UpdatedAt
	if !reflect.DeepEqual(got, before) {
		t.Fatalf("workspace update changed other session data: %+v", got)
	}
	cfg, _, _, history, cleanup, meta, err := b.PrepareWorkspace("workspace", "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if meta.Cwd != newDir || cfg.DefaultRole != "coder" || cfg.DefaultModel != "deepseek:test" || len(history) != 1 || history[0].Content != "keep history" {
		t.Fatalf("prepared workspace: %q config=%+v history=%+v", meta.Cwd, cfg, history)
	}
	if meta.CreatedAt.IsZero() {
		t.Fatal("prepared workspace lost the session birth time")
	}
	prompt, err := chat.LoadRolePromptAt(cfg.DefaultRole, cfg.RoleExtra, meta.Cwd, meta.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if prompt.ProjectContext != "new project instructions" || prompt.ContextSource != filepath.Join(newDir, "AGENTS.md") {
		t.Fatalf("prepared project context: %q from %q", prompt.ProjectContext, prompt.ContextSource)
	}
	if !strings.Contains(prompt.Messages(history)[0].Content, "Working Dir: "+newDir+"\n") {
		t.Fatal("prepared prompt does not use new working directory")
	}
	if _, _, _, _, _, _, err := b.PrepareWorkspace("workspace", oldDir); err == nil {
		t.Fatal("old workspace still accepted")
	}
}

func TestServeBackend(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	if err := os.MkdirAll(filepath.Join(cfgDir, "pai"), 0700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "pai", "config.toml")
	writeConfig := func(text string) {
		t.Helper()
		if err := os.WriteFile(cfgPath, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig("[app]\ndefault_model = 'deepseek:test'\ndefault_role = 'devops'\n")
	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	b := &serveBackend{store: store, cwd: cwd}
	cfg, _, rec, _, cleanup, err := b.Prepare("first")
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	for _, content := range []string{"one", "two", "three"} {
		if err := rec.AppendTurn(core.Turn{Role: "user", Kind: "input", Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	h, err := b.History("first", 1, 1)
	if err != nil || h.Total != 3 || len(h.Turns) != 1 || h.Turns[0].Content != "two" {
		t.Fatalf("history: %+v %v", h, err)
	}
	h, err = b.History("first", 100, 1)
	if err != nil || len(h.Turns) != 0 {
		t.Fatalf("past end: %+v %v", h, err)
	}
	for _, page := range [][2]int{{-1, 1}, {0, 0}, {0, 201}, {1000001, 1}} {
		if _, err := b.History("first", page[0], page[1]); err == nil {
			t.Fatal("invalid page accepted")
		}
	}

	// A served turn carries the loop's own parse of an accepted reply, so no
	// frontend parses protocol JSON itself. A separate session keeps this out of
	// the resumable transcript asserted below. A turn the parser rejects keeps its
	// verbatim Content and an empty projection.
	if _, err := store.Create(session.Meta{Name: "projected", Role: "devops", Model: "deepseek:test", Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		content, action, payload string
	}{
		{`{"action":"done","payload":"all set","reason":"finished"}`, "done", "all set"},
		{`{"action":"tool","toolname":"read","payload":{"path":"x.go"},"reason":"look"}`, "tool", `{"path":"x.go"}`},
		// A raw newline inside the payload is invalid JSON but unambiguous; the
		// loop's repair accepts it, and the projection has to agree.
		{"{\"action\":\"done\",\"payload\":\"line one\nline two\"}", "done", "line one\nline two"},
		{`{"action":"done","payload":"half a re`, "", ""},
	} {
		if err := store.Append("projected", core.Turn{Role: "assistant", Kind: core.KindOutput, Content: tc.content}); err != nil {
			t.Fatal(err)
		}
		window, err := b.History("projected", i, 1)
		if err != nil || len(window.Turns) != 1 {
			t.Fatalf("projected history: %+v %v", window, err)
		}
		turn := window.Turns[0]
		if turn.Content != tc.content || turn.Action != tc.action {
			t.Fatalf("projection of %q: %+v", tc.content, turn)
		}
		if tc.payload != "" {
			var s string
			if err := json.Unmarshal(turn.Payload, &s); err == nil {
				if s != tc.payload {
					t.Fatalf("payload of %q = %q, want %q", tc.content, s, tc.payload)
				}
			} else if string(turn.Payload) != tc.payload {
				t.Fatalf("payload of %q = %s, want %s", tc.content, turn.Payload, tc.payload)
			}
		}
	}
	cfg.ProvidersConfigs["sentinel"] = cfg.ProvidersConfigs["deepseek"]
	writeConfig("[app]\ndefault_model = 'deepseek:changed'\ndefault_role = 'coder'\n")
	resumed, _, _, history, _, err := b.Prepare("first")
	if err != nil || resumed.DefaultModel != "deepseek:test" || resumed.DefaultRole != "devops" || len(history) != 3 {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	if _, ok := resumed.ProvidersConfigs["sentinel"]; ok {
		t.Fatal("shared config map")
	}
	fresh, _, _, _, _, err := b.Prepare("fresh")
	if err != nil || fresh.DefaultRole != "coder" || fresh.DefaultModel != "deepseek:changed" {
		t.Fatalf("fresh: %+v %v", fresh, err)
	}
	other := t.TempDir()
	if _, err := store.Create(session.Meta{Name: "elsewhere", Role: "devops", Model: "deepseek:test", Cwd: other}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, meta, err := b.PrepareWorkspace("elsewhere", ""); err != nil || meta.Cwd != other {
		t.Fatalf("saved workspace: %q %v", meta.Cwd, err)
	}
	if _, _, _, _, _, _, err := b.PrepareWorkspace("elsewhere", cwd); err == nil {
		t.Fatal("workspace mismatch accepted")
	}
	roles, defaultRole, err := b.Roles()
	if err != nil || len(roles) == 0 || defaultRole != "coder" {
		t.Fatalf("roles: %v %q %v", roles, defaultRole, err)
	}
	if _, err := b.CreateWithRole("invalid-role", other, "missing-role"); err == nil {
		t.Fatal("invalid role accepted")
	}
	if _, err := store.Get("invalid-role"); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("invalid role persisted: %v", err)
	}
	selected, err := b.CreateWithRole("selected-role", other, "devops")
	if err != nil || selected.Role != "devops" {
		t.Fatalf("selected role: %+v %v", selected, err)
	}
	prepared, _, _, _, _, err := b.Prepare("selected-role")
	if err != nil || prepared.DefaultRole != "devops" {
		t.Fatalf("prepared role: %+v %v", prepared, err)
	}
	meta, err := b.Create("created", other+"/../"+filepath.Base(other))
	if err != nil || meta.Cwd != other {
		t.Fatalf("create: %+v %v", meta, err)
	}
	h, err = b.History("created", 0, 100)
	if err != nil || h.Total != 0 || h.Cwd != other {
		t.Fatalf("empty history: %+v %v", h, err)
	}
	if _, err := b.Create("created", other); err == nil {
		t.Fatal("duplicate creation accepted")
	}
	if _, _, _, _, _, meta, err := b.PrepareWorkspace("created", ""); err != nil || meta.Cwd != other {
		t.Fatalf("created resume: %q %v", meta.Cwd, err)
	}
	for _, dir := range []string{filepath.Join(other, "missing"), cfgPath} {
		if _, err := b.Create("invalid-dir", dir); err == nil {
			t.Fatalf("accepted %q", dir)
		}
		if _, _, _, _, _, _, err := b.PrepareWorkspace("invalid-dir", dir); err == nil {
			t.Fatalf("prepared %q", dir)
		}
	}
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, err := b.Prepare("elsewhere"); err == nil {
		t.Fatal("removed workspace accepted")
	}
	writeConfig("[app]\ndefault_model = 'unknown:test'\n")
	if _, err := b.Create("no-provider", cwd); err != nil {
		t.Fatalf("creation required provider: %v", err)
	}
	writeConfig("[app]\ndefault_model = 'deepseek:test'\ndefault_role = 'devops'\n")
	workspace := t.TempDir()
	relative, err := filepath.Rel(cwd, workspace)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, meta, err := b.PrepareWorkspace("first-workspace", relative); err != nil || meta.Cwd != workspace {
		t.Fatalf("first workspace: %q %v", meta.Cwd, err)
	}
	stored, err := store.Get("first-workspace")
	if err != nil || stored.Meta.Cwd != workspace {
		t.Fatalf("persisted workspace: %+v %v", stored, err)
	}
	for _, text := range []string{"invalid toml !", "[app]\ndefault_role = 'missing-role'\n", "[app]\ndefault_model = 'unknown:test'\n", "[app]\ndefault_model = 'invalid'\n"} {
		writeConfig(text)
		if _, _, _, _, _, err := b.Prepare("failed"); err == nil {
			t.Fatalf("accepted config %q", text)
		}
		if _, err := store.Get("failed"); !errors.Is(err, session.ErrNotFound) {
			t.Fatalf("persisted failure: %v", err)
		}
	}
	if _, _, _, _, _, err := b.Prepare("bad/name"); err == nil {
		t.Fatal("invalid name accepted")
	}
	actual, _ := os.Getwd()
	if actual != cwd {
		t.Fatal("changed cwd")
	}
}

// Rewind truncates the session and copies the pre-rewind turns into a single
// rolling backup, so a later rewind overwrites rather than accumulates.
func TestServeBackendRewindBackup(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cwd, _ := os.Getwd()
	b := &serveBackend{store: store, cwd: cwd}
	if _, err := store.Create(session.Meta{Name: "conv", Role: "devops", Model: "deepseek:test", Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append("conv",
		core.Turn{Role: "user", Kind: "input", Content: "one"},
		core.Turn{Role: "user", Kind: "input", Content: "two"},
		core.Turn{Role: "user", Kind: "input", Content: "three"}); err != nil {
		t.Fatal(err)
	}

	if err := b.Rewind("conv", 1, nil); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get("conv")
	if err != nil || len(got.Turns) != 1 || got.Turns[0].Content != "one" {
		t.Fatalf("rewound: %+v %v", got, err)
	}
	bak, err := store.Get("conv.rewind-backup")
	if err != nil || len(bak.Turns) != 3 || bak.Turns[2].Content != "three" {
		t.Fatalf("backup: %+v %v", bak, err)
	}

	// A second rewind replaces the rolling backup with the newer pre-rewind state.
	if err := store.Append("conv", core.Turn{Role: "user", Kind: "input", Content: "one-b"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Rewind("conv", 1, nil); err != nil {
		t.Fatal(err)
	}
	bak, err = store.Get("conv.rewind-backup")
	if err != nil || len(bak.Turns) != 2 {
		t.Fatalf("rolling backup: %+v %v", bak, err)
	}
}
