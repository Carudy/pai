package web

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/provider"
	"github.com/Carudy/pai/internal/runner"
)

func TestPinnedMarkdownAssets(t *testing.T) {
	h := New(nil, Options{})
	for _, asset := range []struct{ path, version, digest string }{
		{"/vendor/marked.min.js", "18.1.0", "f424dcb508fdf93e0137a970cfce8f3207ea2e3f37eca5f7556a52875683632a"},
		{"/vendor/purify.min.js", "3.4.16", "2c90a9b46d6463f26038a29b686e82bc91de01fdac9d5229e7cfe3b360134ea2"},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, asset.path, nil))
		if w.Code != 200 || w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
			t.Fatalf("asset %s: status %d, headers %v", asset.path, w.Code, w.Header())
		}
		if !strings.Contains(w.Body.String(), asset.version) || fmt.Sprintf("%x", sha256.Sum256(w.Body.Bytes())) != asset.digest {
			t.Errorf("asset %s: pinned version/integrity mismatch", asset.path)
		}
		for _, header := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Cache-Control", "Referrer-Policy"} {
			if w.Header().Get(header) == "" {
				t.Errorf("asset %s missing %s", asset.path, header)
			}
		}
	}
	for _, path := range []string{"/vendor/README.md", "/vendor/marked.LICENSE", "/vendor/unknown.js"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != 404 {
			t.Errorf("%s: got %d", path, w.Code)
		}
	}
}

type backend struct {
	confirm bool
	// applied records the context surgery the endpoint asked for, keyed by turn,
	// as "action:content". A shared map behind a value receiver is enough because
	// the endpoint test only needs to observe the calls.
	applied map[int]string
}

func (backend) List() ([]runner.Meta, error) {
	return []runner.Meta{{Name: "one", Cwd: "/fixed"}, {Name: "two", Cwd: "/fixed"}}, nil
}
func (backend) History(name string, offset, limit int) (runner.History, error) {
	turns := []core.Turn{{Role: "user", Content: "hello"}, {Role: "assistant", Content: `{"action":"done","payload":"ok","reason":"ok"}`}}
	start := min(offset, len(turns))
	end := min(start+limit, len(turns))
	kept := turns[start:end]
	projected := make([]runner.HistoryTurn, len(kept))
	for i, t := range kept {
		projected[i] = runner.HistoryTurn{Turn: t}
	}
	return runner.History{Meta: runner.Meta{Name: name, Cwd: "/fixed"}, Turns: projected, Total: len(turns)}, nil
}
func (b backend) Prepare(string) (*config.UserConfig, provider.Provider, core.Recorder, []provider.Message, func(), error) {
	return &config.UserConfig{DefaultRole: "devops", DefaultModel: "test:model"}, &questionProvider{confirm: b.confirm}, nil, nil, nil, nil
}
func (backend) Context(name string, offset, limit int) (runner.ContextView, error) {
	if name == "missing" {
		return runner.ContextView{}, runner.ErrNotFound
	}
	cards := []runner.ContextCard{{Seq: 1, Role: "user", Kind: "input", Original: "hello", Sent: "hello", State: "sent"}}
	start := min(offset, len(cards))
	end := min(start+limit, len(cards))
	return runner.ContextView{
		Head:   "SYSTEM HEAD",
		Tail:   "SYSTEM TAIL",
		Model:  "test:model",
		Total:  len(cards),
		Offset: start,
		Cards:  cards[start:end],
		Config: runner.ContextSettings{KeepTurns: 3, MaxTurns: 20},
		// A fixed estimate, so the endpoint test pins the JSON field name.
		EstimatedTokens: 1234,
	}, nil
}
func (b backend) SetOverride(name string, seq int, action, content string) error {
	if name == "missing" {
		return runner.ErrNotFound
	}
	if b.applied != nil {
		b.applied[seq] = action + ":" + content
	}
	return nil
}
func (b backend) DeleteOverride(name string, seq int) error {
	if name == "missing" {
		return runner.ErrNotFound
	}
	if b.applied != nil {
		delete(b.applied, seq)
	}
	return nil
}
func (b backend) SetEssential(name string, seq int, on bool) error {
	if name == "missing" {
		return runner.ErrNotFound
	}
	if b.applied != nil {
		action := "unessential"
		if on {
			action = "essential"
		}
		b.applied[seq] = action + ":"
	}
	return nil
}

// A non-browser client authenticates with a bearer token and is not held to the
// browser's same-origin gate; without the token, the same mutation is refused.
func TestBearerAuthAllowsNonBrowserMutations(t *testing.T) {
	m := runner.New(context.Background(), backend{}, 1)
	t.Cleanup(m.Close)
	const token = "0123456789abcdef0123456789abcdef"
	h := New(m, Options{Token: token})

	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"name":"one","text":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token) // no Origin: a CLI is not a browser
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("bearer send = %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"name":"one","text":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("unauthenticated mutation = %d, want 403", rec.Code)
	}
}

var _ runner.ContextBackend = backend{}
var _ runner.ContextSetter = backend{}

type failedPreparationBackend struct{ backend }

func (failedPreparationBackend) Prepare(string) (*config.UserConfig, provider.Provider, core.Recorder, []provider.Message, func(), error) {
	return nil, nil, nil, nil, nil, errors.New("session working directory: directory does not exist")
}

func TestSendPreparationFailureSnapshot(t *testing.T) {
	m := runner.New(context.Background(), failedPreparationBackend{}, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})
	w := request(h, http.MethodPost, "/api/send", `{"name":"one","text":"hello"}`, nil, "http://pai.test")
	if w.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", w.Code, w.Body.String())
	}

	// Subscribe only after the failed worker has gone: this is the browser's
	// startup race, where the error event itself can no longer be received.
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, unsubscribe, err := m.Subscribe("one")
		if errors.Is(err, runner.ErrNotFound) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		unsubscribe()
		if time.Now().After(deadline) {
			t.Fatal("failed worker was not removed")
		}
		time.Sleep(time.Millisecond)
	}
	w = request(h, http.MethodGet, "/api/snapshot?name=one", "", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("snapshot: %d %s", w.Code, w.Body.String())
	}
	var s runner.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.State != "stopped" || !strings.Contains(s.Error, "directory does not exist") {
		t.Fatalf("failure was lost: %+v", s)
	}
}

// The context inspector endpoint returns the view the backend supplies, and the
// POST form records surgery on one turn (or clears it, with reset).
func TestInfoAPI(t *testing.T) {
	m := runner.New(context.Background(), backend{}, 1)
	defer m.Close()
	h := New(m, Options{Identity: "dev@pai-host"})
	w := request(h, http.MethodGet, "/api/info", "", nil, "")
	var body struct {
		Identity string `json:"identity"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK || body.Identity != "dev@pai-host" {
		t.Fatalf("info: %d %s", w.Code, w.Body.String())
	}
	if w := request(h, http.MethodPost, "/api/info", `{}`, nil, "http://pai.test"); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d, want 405", w.Code)
	}
	if w := request(New(m, Options{Token: "secret"}), http.MethodGet, "/api/info", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated = %d, want 401", w.Code)
	}
}

func TestContextAPI(t *testing.T) {
	applied := map[int]string{}
	m := runner.New(context.Background(), backend{applied: applied}, 2)
	t.Cleanup(m.Close)
	h := New(m, Options{})
	w := request(h, http.MethodGet, "/api/context?name=one", "", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("context: %d %s", w.Code, w.Body.String())
	}
	var v runner.ContextView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Head == "" || v.Tail == "" || len(v.Cards) != 1 || v.Cards[0].Seq != 1 || v.Config.MaxTurns != 20 || v.Total != 1 || v.Offset != 0 || v.EstimatedTokens != 1234 {
		t.Fatalf("view = %+v", v)
	}
	if w := request(h, http.MethodGet, "/api/context?name=one&offset=1&limit=5", "", nil, ""); w.Code != http.StatusOK {
		t.Errorf("windowed context = %d", w.Code)
	} else {
		var windowed runner.ContextView
		if err := json.Unmarshal(w.Body.Bytes(), &windowed); err != nil {
			t.Fatal(err)
		}
		if windowed.Offset != 1 || len(windowed.Cards) != 0 || windowed.Total != 1 {
			t.Errorf("windowed view = %+v", windowed)
		}
	}
	if w := request(h, http.MethodGet, "/api/context?name=one&limit=0", "", nil, ""); w.Code != http.StatusBadRequest {
		t.Errorf("limit 0 = %d, want 400", w.Code)
	}
	if w := request(h, http.MethodGet, "/api/context?name=missing", "", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("missing session = %d, want 404", w.Code)
	}

	post := func(body string) int {
		t.Helper()
		return request(h, http.MethodPost, "/api/context", body, nil, "http://pai.test").Code
	}
	if code := post(`{"name":"one","seq":1,"action":"replace","content":"trimmed"}`); code != http.StatusOK {
		t.Fatalf("replace = %d", code)
	}
	if applied[1] != core.OverrideReplace+":trimmed" {
		t.Errorf("replace not recorded: %+v", applied)
	}
	if code := post(`{"name":"one","seq":1,"action":"drop","content":"ignored"}`); code != http.StatusOK {
		t.Fatalf("drop = %d", code)
	}
	if applied[1] != core.OverrideDrop+":" {
		t.Errorf("drop not recorded: %+v", applied)
	}
	if code := post(`{"name":"one","seq":1,"action":"reset"}`); code != http.StatusOK {
		t.Fatalf("reset = %d", code)
	}
	if _, ok := applied[1]; ok {
		t.Errorf("reset did not clear: %+v", applied)
	}
	if code := post(`{"name":"one","seq":1,"action":"essential"}`); code != http.StatusOK {
		t.Fatalf("essential = %d", code)
	}
	if applied[1] != "essential:" {
		t.Errorf("essential not recorded: %+v", applied)
	}
	if code := post(`{"name":"one","seq":1,"action":"unessential"}`); code != http.StatusOK {
		t.Fatalf("unessential = %d", code)
	}
	if applied[1] != "unessential:" {
		t.Errorf("unessential not recorded: %+v", applied)
	}
	if code := post(`{"name":"one","seq":1,"action":"bogus"}`); code != http.StatusBadRequest {
		t.Errorf("bad action = %d, want 400", code)
	}
	if code := post(`{"name":"one","seq":0,"action":"drop"}`); code != http.StatusBadRequest {
		t.Errorf("zero seq = %d, want 400", code)
	}
	if code := post(`{"name":"missing","seq":1,"action":"drop"}`); code != http.StatusNotFound {
		t.Errorf("missing session = %d, want 404", code)
	}
	if w := request(h, http.MethodPut, "/api/context", "", nil, "http://pai.test"); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT = %d, want 405", w.Code)
	}
}

type questionProvider struct {
	calls   int
	confirm bool
}

func (p *questionProvider) Completion(ctx context.Context, _ provider.CompletionParams) (*provider.ChatCompletion, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.calls++
	content := `{"action":"done","payload":"finished","reason":"ok"}`
	if p.calls == 1 {
		content = `{"action":"ask","payload":"Which target?","reason":"clarify"}`
		if p.confirm {
			content = `{"action":"tool","toolname":"execute","payload":"printf web-confirmation","reason":"test approval"}`
		}
	}
	return &provider.ChatCompletion{Choices: []provider.Choice{{Message: provider.Message{Role: "assistant", Content: content}}}}, nil
}
func (*questionProvider) CompletionStream(context.Context, provider.CompletionParams) (<-chan provider.ChatCompletionChunk, <-chan error) {
	panic("unexpected streaming")
}
func setup(t *testing.T, token string) (http.Handler, *runner.Manager) {
	t.Helper()
	m := runner.New(context.Background(), backend{}, 2)
	t.Cleanup(m.Close)
	return New(m, Options{Token: token}), m
}
func request(h http.Handler, method, path, body string, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://pai.test"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

type creationBackend struct{ backend }

func (creationBackend) Create(name, cwd string) (runner.Meta, error) {
	dir, err := runner.ResolveWorkingDir(cwd)
	return runner.Meta{Name: name, Cwd: dir}, err
}

type modelBackend struct {
	backend
	model   string
	role    string
	renamed string
	deleted string
}

func (*modelBackend) Models() ([]string, string, error) {
	return []string{"test:model", "test:saved"}, "test:model", nil
}
func (b *modelBackend) SetModel(name, model string) error {
	if model != "test:custom" {
		return errors.New("model must use a configured provider: test")
	}
	b.model = model
	return nil
}
func (b *modelBackend) SetRole(name, role string) error {
	if name != "one" {
		return runner.ErrNotFound
	}
	if role != "coder" {
		return errors.New("unknown role")
	}
	b.role = role
	return nil
}
func (b *modelBackend) Rename(name, newName string) error {
	if name != "one" {
		return runner.ErrNotFound
	}
	if newName == "taken" {
		return errors.New("a session with that name already exists")
	}
	b.renamed = newName
	return nil
}
func (b *modelBackend) Delete(name string) error {
	if name != "one" {
		return runner.ErrNotFound
	}
	b.deleted = name
	return nil
}
func (b *modelBackend) History(name string, offset, limit int) (runner.History, error) {
	h, err := b.backend.History(name, offset, limit)
	h.Model = b.model
	return h, err
}

type workingDirBackend struct {
	backend
	mu       sync.Mutex
	dir      string
	starts   int
	cleanups int
}

// bornAt is the session birth the fake backend reports; the runtime pins it into
// the prompt head so a fresh runtime resends the same prefix.
var bornAt = time.Date(2026, 1, 1, 9, 30, 0, 0, time.UTC)

func (b *workingDirBackend) SetWorkingDir(name, cwd string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if name != "one" {
		return runner.ErrNotFound
	}
	b.dir = cwd
	return nil
}

func (b *workingDirBackend) History(name string, offset, limit int) (runner.History, error) {
	h, err := b.backend.History(name, offset, limit)
	b.mu.Lock()
	h.Cwd = b.dir
	b.mu.Unlock()
	return h, err
}

func (b *workingDirBackend) PrepareWorkspace(name, cwd string) (*config.UserConfig, provider.Provider, core.Recorder, []provider.Message, func(), runner.Meta, error) {
	b.mu.Lock()
	dir := b.dir
	b.starts++
	b.mu.Unlock()
	dir, err := runner.ResolveWorkingDir(dir)
	if err != nil {
		return nil, nil, nil, nil, nil, runner.Meta{}, err
	}
	cfg, p, rec, history, _, err := b.backend.Prepare(name)
	return cfg, p, rec, history, func() { b.mu.Lock(); b.cleanups++; b.mu.Unlock() }, runner.Meta{Cwd: dir, CreatedAt: bornAt}, err
}

func TestWorkingDirAPI(t *testing.T) {
	dir := t.TempDir()
	b := &workingDirBackend{backend: backend{confirm: true}, dir: t.TempDir()}
	m := runner.New(context.Background(), b, 1)
	defer m.Close()
	h := New(m, Options{})
	body := func(name, cwd string) string {
		data, err := json.Marshal(map[string]string{"name": name, "working_dir": cwd})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, method, body, origin string
		status                     int
	}{
		{"method", "GET", "", "", 405},
		{"missing origin", "POST", body("one", dir), "", 403},
		{"foreign origin", "POST", body("one", dir), "http://evil.test", 403},
		{"blank name", "POST", body(" \t", dir), "http://pai.test", 400},
		{"long name", "POST", body(strings.Repeat("x", 257), dir), "http://pai.test", 400},
		{"missing session", "POST", body("missing", dir), "http://pai.test", 404},
		{"missing directory", "POST", `{"name":"one"}`, "http://pai.test", 400},
		{"blank directory", "POST", body("one", " \t"), "http://pai.test", 400},
		{"nonexistent directory", "POST", body("one", filepath.Join(dir, "missing")), "http://pai.test", 400},
		{"file", "POST", body("one", file), "http://pai.test", 400},
		{"unknown field", "POST", `{"name":"one","working_dir":".","extra":true}`, "http://pai.test", 400},
		{"multiple values", "POST", `{} {}`, "http://pai.test", 400},
		{"malformed JSON", "POST", `{`, "http://pai.test", 400},
		{"wrong type", "POST", `{"name":"one","working_dir":42}`, "http://pai.test", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := request(h, tc.method, "/api/working-dir", tc.body, nil, tc.origin)
			if w.Code != tc.status {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		})
	}
	r := httptest.NewRequest("POST", "http://pai.test/api/working-dir", strings.NewReader(body("one", dir)))
	r.Header.Set("Origin", "http://pai.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatalf("content type: %d %s", w.Code, w.Body.String())
	}
	if err := m.Send("one", "task"); err != nil {
		t.Fatal(err)
	}
	pending := wait(t, m, func(s runner.Snapshot) bool { return s.Pending != nil })
	if w := request(h, "POST", "/api/working-dir", body("one", dir), nil, "http://pai.test"); w.Code != 409 {
		t.Fatalf("busy: %d %s", w.Code, w.Body.String())
	}
	if err := m.Reply("one", pending.Pending.ID, "", core.TrustDeny); err != nil {
		t.Fatal(err)
	}
	wait(t, m, func(s runner.Snapshot) bool { return s.State == "awaiting" })
	before, err := m.History("one", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	w = request(h, "POST", "/api/working-dir", body("one", dir+string(os.PathSeparator)+"."), nil, "http://pai.test")
	var result map[string]bool
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || !result["ok"] {
		t.Fatalf("switch: %d %s", w.Code, w.Body.String())
	}
	if w := request(h, "GET", "/api/snapshot?name=one", "", nil, ""); w.Code != 404 {
		t.Fatalf("retirement: %d %s", w.Code, w.Body.String())
	}
	w = request(h, "GET", "/api/history?name=one", "", nil, "")
	var after runner.History
	if err := json.Unmarshal(w.Body.Bytes(), &after); err != nil || w.Code != 200 || after.Cwd != dir || after.Total != before.Total || !reflect.DeepEqual(after.Turns, before.Turns) {
		t.Fatalf("persisted workspace/history: %d %s", w.Code, w.Body.String())
	}
	b.mu.Lock()
	starts, cleanups := b.starts, b.cleanups
	b.mu.Unlock()
	if starts != 1 || cleanups != 1 {
		t.Fatalf("switch did not retire lazily: starts=%d cleanups=%d", starts, cleanups)
	}
	if w := request(h, "POST", "/api/send", `{"name":"one","text":"again"}`, nil, "http://pai.test"); w.Code != 202 {
		t.Fatalf("send after switch: %d %s", w.Code, w.Body.String())
	}
	wait(t, m, func(s runner.Snapshot) bool { return s.Pending != nil })
	b.mu.Lock()
	starts = b.starts
	b.mu.Unlock()
	if starts != 2 {
		t.Fatal("next send did not reconstruct runtime")
	}
}

func TestWorkingDirAPIAuthentication(t *testing.T) {
	b := &workingDirBackend{dir: t.TempDir()}
	m := runner.New(context.Background(), b, 1)
	defer m.Close()
	h := New(m, Options{Token: "secret"})
	data, err := json.Marshal(map[string]string{"name": "one", "working_dir": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if w := request(h, "POST", "/api/working-dir", body, nil, "http://pai.test"); w.Code != 401 {
		t.Fatalf("unauthenticated: %d %s", w.Code, w.Body.String())
	}
	login := request(h, "POST", "/api/login", `{"token":"secret"}`, nil, "http://pai.test")
	cookies := login.Result().Cookies()
	if login.Code != 200 || len(cookies) != 1 {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	if w := request(h, "POST", "/api/working-dir", body, cookies[0], "http://evil.test"); w.Code != 403 {
		t.Fatalf("authenticated foreign origin: %d", w.Code)
	}
	r := httptest.NewRequest("POST", "http://pai.test/api/working-dir", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://pai.test")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	r.AddCookie(cookies[0])
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("cross-site: %d", w.Code)
	}
	if w := request(h, "POST", "/api/working-dir", body, cookies[0], "http://pai.test"); w.Code != 200 {
		t.Fatalf("authenticated switch: %d %s", w.Code, w.Body.String())
	}
}

func TestModelsAPI(t *testing.T) {
	b := &modelBackend{backend: backend{confirm: true}}
	m := runner.New(context.Background(), b, 1)
	defer m.Close()
	h := New(m, Options{})
	w := request(h, "GET", "/api/models", "", nil, "")
	var discovery struct {
		Models  []string `json:"models"`
		Default string   `json:"default_model"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &discovery); err != nil || w.Code != 200 || len(discovery.Models) != 2 || discovery.Default != "test:model" {
		t.Fatalf("models: %d %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		method, path, body, origin string
		status                     int
	}{
		{"POST", "/api/models", `{}`, "http://pai.test", 405},
		{"GET", "/api/model", "", "", 405},
		{"POST", "/api/model", `{"name":"one","model":"test:custom"}`, "", 403},
		{"POST", "/api/model", `{"name":"one","model":"test:custom"}`, "http://evil.test", 403},
		{"POST", "/api/model", `{"name":"","model":"test:custom"}`, "http://pai.test", 400},
		{"POST", "/api/model", `{"name":"one","model":"invalid"}`, "http://pai.test", 400},
		{"POST", "/api/model", `{"name":"one","model":"test:custom","api_key":"secret"}`, "http://pai.test", 400},
		{"POST", "/api/model", `{} {}`, "http://pai.test", 400},
	} {
		if w := request(h, tc.method, tc.path, tc.body, nil, tc.origin); w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{"/api/models", "/api/model"} {
		method, body := "GET", ""
		if path == "/api/model" {
			method, body = "POST", `{"name":"one","model":"test:custom"}`
		}
		if w := request(New(m, Options{Token: "secret"}), method, path, body, nil, "http://pai.test"); w.Code != 401 {
			t.Fatal(w.Code)
		}
	}
	if err := m.Send("one", "task"); err != nil {
		t.Fatal(err)
	}
	pending := wait(t, m, func(s runner.Snapshot) bool { return s.Pending != nil })
	if w := request(h, "POST", "/api/model", `{"name":"one","model":"test:custom"}`, nil, "http://pai.test"); w.Code != 409 || b.model != "" {
		t.Fatalf("busy: %d %s", w.Code, w.Body.String())
	}
	if err := m.Reply("one", pending.Pending.ID, "target", core.TrustDeny); err != nil {
		t.Fatal(err)
	}
	wait(t, m, func(s runner.Snapshot) bool { return s.State == "awaiting" })
	if w := request(h, "POST", "/api/model", `{"name":"one","model":"test:custom"}`, nil, "http://pai.test"); w.Code != 200 {
		t.Fatalf("switch: %d %s", w.Code, w.Body.String())
	}
	if w := request(h, "GET", "/api/snapshot?name=one", "", nil, ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	w = request(h, "GET", "/api/history?name=one", "", nil, "")
	var history runner.History
	if err := json.Unmarshal(w.Body.Bytes(), &history); err != nil || history.Model != "test:custom" || history.Total != 2 {
		t.Fatalf("persisted: %s", w.Body.String())
	}
}

// The composer's sudo switch is the same session grant a confirmation makes, for
// one name at a time.
func TestCommandTrustAPI(t *testing.T) {
	h, m := setup(t, "")
	if w := request(h, "POST", "/api/trust-cmd", `{"name":"one","cmd":"sudo","on":true}`, nil, "http://pai.test"); w.Code != 200 || !strings.Contains(w.Body.String(), `"trusted_cmds":["sudo"]`) {
		t.Fatalf("grant: %d %s", w.Code, w.Body.String())
	}
	if got := m.CommandTrust("one"); len(got) != 1 || got[0] != "sudo" {
		t.Fatalf("CommandTrust = %v, want [sudo]", got)
	}
	if w := request(h, "POST", "/api/trust-cmd", `{"name":"one","cmd":"sudo rm","on":true}`, nil, "http://pai.test"); w.Code != 400 {
		t.Fatalf("a command line is not a name: %d %s", w.Code, w.Body.String())
	}
	if w := request(h, "POST", "/api/trust-cmd", `{"name":"one","cmd":"sudo","on":false}`, nil, "http://pai.test"); w.Code != 200 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}
	if got := m.CommandTrust("one"); len(got) != 0 {
		t.Fatalf("revoked still granted: %v", got)
	}
	if w := request(h, "GET", "/api/trust-cmd?name=one", "", nil, ""); w.Code != 405 {
		t.Fatalf("GET: %d", w.Code)
	}
}

// The mailbox endpoint is a peer surface: closed unless accept_mail is on, and it
// requires its own bearer token rather than a browser session. The session-level
// inbox switch is a separate per-session setting.
func TestMailboxAndAcceptsMailAPI(t *testing.T) {
	m := runner.New(context.Background(), backend{}, 2)
	t.Cleanup(m.Close)

	// accept_mail off: the endpoint does not exist.
	closed := New(m, Options{Token: "serve-token"})
	if w := requestWithBearer(closed, "/api/mailbox", `{"from":"a@b","to":"one","text":"hi"}`, "serve-token"); w.Code != http.StatusNotFound {
		t.Fatalf("mailbox off = %d %s, want 404", w.Code, w.Body.String())
	}

	// accept_mail on: the dedicated mailbox token opens the gate; the serve
	// token and no token do not.
	h := New(m, Options{Token: "serve-token", AcceptMail: true, MailboxToken: "mail-token"})
	if w := requestWithBearer(h, "/api/mailbox", `{"from":"a@b","to":"one","text":"hi"}`, ""); w.Code != http.StatusForbidden {
		t.Fatalf("no token = %d %s, want 403 (same-origin gate)", w.Code, w.Body.String())
	}
	if w := requestWithBearer(h, "/api/mailbox", `{"from":"a@b","to":"one","text":"hi"}`, "serve-token"); w.Code != http.StatusForbidden {
		t.Fatalf("serve token = %d %s, want 403 (mailbox needs its own token, not the serve one)", w.Code, w.Body.String())
	}
	// With the token, the request reaches delivery; 'one' is not a resident inbox.
	if w := requestWithBearer(h, "/api/mailbox", `{"from":"a@b","to":"one","text":"hi"}`, "mail-token"); w.Code != http.StatusNotFound {
		t.Fatalf("mailbox deliver = %d %s, want 404", w.Code, w.Body.String())
	}
	// A browser cookie (even same-origin) must not reach the mailbox: the peer
	// token is the only credential there. Login, then POST with the cookie and a
	// same-origin Origin but no bearer.
	login := request(h, "POST", "/api/login", `{"token":"serve-token"}`, nil, "http://pai.test")
	cookies := login.Result().Cookies()
	if login.Code != 200 || len(cookies) == 0 {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	if w := request(h, "POST", "/api/mailbox", `{"from":"a@b","to":"one","text":"hi"}`, cookies[0], "http://pai.test"); w.Code != http.StatusForbidden {
		t.Fatalf("cookie mailbox = %d %s, want 403", w.Code, w.Body.String())
	}
	if w := requestWithBearer(h, "/api/mailbox", `{"from":"bad","to":"one","text":"hi"}`, "mail-token"); w.Code != http.StatusBadRequest {
		t.Fatalf("bad sender = %d %s, want 400", w.Code, w.Body.String())
	}

	// The session inbox switch: false by default, refused for a chat session.
	hOpen := New(m, Options{})
	if w := request(hOpen, "GET", "/api/accepts-mail?name=one", "", nil, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"accepts_mail":false`) {
		t.Fatalf("initial read: %d %s", w.Code, w.Body.String())
	}
	if w := request(hOpen, "POST", "/api/accepts-mail", `{"name":"one","accepts_mail":true}`, nil, "http://pai.test"); w.Code != http.StatusBadRequest {
		t.Fatalf("chat session accept = %d %s, want 400", w.Code, w.Body.String())
	}
	if w := request(hOpen, "POST", "/api/accepts-mail", `{"name":"ghost","accepts_mail":true}`, nil, "http://pai.test"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown session accept = %d %s, want 404", w.Code, w.Body.String())
	}
}

func requestWithBearer(h http.Handler, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://pai.test"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestTrustAllAPI(t *testing.T) {
	h, m := setup(t, "")
	if w := request(h, "GET", "/api/trust-all?name=one", "", nil, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"trust_all":false`) {
		t.Fatalf("initial read: %d %s", w.Code, w.Body.String())
	}
	if w := request(h, "POST", "/api/trust-all", `{"name":"one","trust_all":true}`, nil, "http://pai.test"); w.Code != 200 {
		t.Fatalf("enable: %d %s", w.Code, w.Body.String())
	}
	if !m.TrustAll("one") {
		t.Fatal("manager did not record trust-all")
	}
	if w := request(h, "GET", "/api/trust-all?name=one", "", nil, ""); !strings.Contains(w.Body.String(), `"trust_all":true`) {
		t.Fatalf("read back: %s", w.Body.String())
	}
	if w := request(h, "POST", "/api/trust-all", `{"name":"one","trust_all":false}`, nil, "http://pai.test"); w.Code != 200 {
		t.Fatalf("disable: %d %s", w.Code, w.Body.String())
	}
	if m.TrustAll("one") {
		t.Fatal("disable ignored")
	}

	for _, tc := range []struct {
		name, method, body, origin string
		status                     int
	}{
		{"method", "PUT", "", "http://pai.test", 405},
		{"missing origin", "POST", `{"name":"one","trust_all":true}`, "", 403},
		{"foreign origin", "POST", `{"name":"one","trust_all":true}`, "http://evil.test", 403},
		{"blank name", "POST", `{"name":"  ","trust_all":true}`, "http://pai.test", 400},
		{"long name", "POST", `{"name":"` + strings.Repeat("x", 257) + `","trust_all":true}`, "http://pai.test", 400},
		{"missing session", "POST", `{"name":"ghost","trust_all":true}`, "http://pai.test", 404},
		{"unknown field", "POST", `{"name":"one","trust_all":true,"extra":1}`, "http://pai.test", 400},
		{"wrong type", "POST", `{"name":"one","trust_all":"yes"}`, "http://pai.test", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := request(h, tc.method, "/api/trust-all", tc.body, nil, tc.origin); w.Code != tc.status {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

// The composer's trust switch and auto-reply button are load-bearing, so guard
// them in the shipped markup where a Go test can see them (app_test.js only runs
// when Node is present).
func TestComposerControlsPresent(t *testing.T) {
	data, err := assets.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(data)
	for _, want := range []string{`id="trust-all"`, `id="trust-sudo"`, `id="apply-plan"`, `class="switch"`, `class="composer-trust"`, `id="state-icon"`} {
		if !strings.Contains(html, want) {
			t.Errorf("composer markup missing %s", want)
		}
	}
}

// The new-session role control is a radio grid and the timeline carries both jump
// buttons; guard the load-bearing markup where a Go test can see it (app_test.js
// only runs when Node is present).
func TestSessionControlsPresent(t *testing.T) {
	data, err := assets.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(data)
	for _, want := range []string{`id="to-bottom"`, `id="role-fieldset"`, `class="role-options"`, `role="radiogroup"`, `<legend>Role</legend>`} {
		if !strings.Contains(html, want) {
			t.Errorf("session markup missing %s", want)
		}
	}
}

// The workspace shell ships hidden and is revealed only after the first
// authenticated request, so a signed-out load cannot flash it before the login
// form appears.
func TestWorkspaceShellStartsHidden(t *testing.T) {
	data, err := assets.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `<div id="app" hidden>`) {
		t.Error("index.html must ship the workspace shell hidden")
	}
}

func TestDeleteAPI(t *testing.T) {
	b := &modelBackend{}
	m := runner.New(context.Background(), b, 1)
	defer m.Close()
	h := New(m, Options{})
	if w := request(h, "POST", "/api/delete", `{"name":"one"}`, nil, "http://pai.test"); w.Code != 200 {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if b.deleted != "one" {
		t.Fatalf("backend deleted = %q, want one", b.deleted)
	}
	for _, tc := range []struct {
		method, body, origin string
		status               int
	}{
		{"GET", "", "", 405},
		{"POST", `{"name":""}`, "http://pai.test", 400},
		{"POST", `{"name":"one"}`, "", 403},
		{"POST", `{"name":"one","extra":1}`, "http://pai.test", 400},
		{"POST", `{"name":"ghost"}`, "http://pai.test", 404},
	} {
		if w := request(h, tc.method, "/api/delete", tc.body, nil, tc.origin); w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.method, tc.body, w.Code, w.Body.String())
		}
	}
}

func TestRoleAndRenameAPI(t *testing.T) {
	b := &modelBackend{}
	m := runner.New(context.Background(), b, 1)
	defer m.Close()
	h := New(m, Options{})
	if w := request(h, "POST", "/api/role", `{"name":"one","role":"coder"}`, nil, "http://pai.test"); w.Code != 202 {
		t.Fatalf("role: %d %s", w.Code, w.Body.String())
	}
	if b.role != "coder" {
		t.Fatalf("backend role = %q, want coder", b.role)
	}
	if w := request(h, "POST", "/api/rename", `{"name":"one","new_name":"two"}`, nil, "http://pai.test"); w.Code != 200 {
		t.Fatalf("rename: %d %s", w.Code, w.Body.String())
	}
	if b.renamed != "two" {
		t.Fatalf("backend renamed = %q, want two", b.renamed)
	}
	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"/api/role", `{"name":"one","role":""}`, 400},
		{"/api/role", `{"name":"one","role":"ghost"}`, 400},
		{"/api/role", `{"name":"ghost","role":"coder"}`, 404},
		{"/api/rename", `{"name":"one","new_name":""}`, 400},
		{"/api/rename", `{"name":"one","new_name":"taken"}`, 400},
		{"/api/rename", `{"name":"ghost","new_name":"two"}`, 404},
	} {
		if w := request(h, "POST", tc.path, tc.body, nil, "http://pai.test"); w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.path, tc.body, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{"/api/role", "/api/rename"} {
		if w := request(h, "GET", path, "", nil, ""); w.Code != 405 {
			t.Fatalf("GET %s = %d, want 405", path, w.Code)
		}
	}
}

type rewindBackend struct {
	backend
	keep int
}

func (b *rewindBackend) Rewind(name string, keep int, backup *bool) error {
	if name != "one" {
		return runner.ErrNotFound
	}
	b.keep = keep
	return nil
}

func TestRewindAPI(t *testing.T) {
	b := &rewindBackend{}
	m := runner.New(context.Background(), b, 1)
	defer m.Close()
	h := New(m, Options{})
	if w := request(h, "POST", "/api/rewind", `{"name":"one","keep":2}`, nil, "http://pai.test"); w.Code != 202 {
		t.Fatalf("rewind: %d %s", w.Code, w.Body.String())
	}
	if b.keep != 2 {
		t.Fatalf("backend keep = %d, want 2", b.keep)
	}
	if w := request(h, "GET", "/api/rewind", "", nil, ""); w.Code != 405 {
		t.Fatalf("method = %d", w.Code)
	}
	for _, tc := range []struct {
		body   string
		origin string
		status int
	}{
		{`{"name":"one","keep":-1}`, "http://pai.test", 400},
		{`{"name":"","keep":0}`, "http://pai.test", 400},
		{`{"name":"one","keep":0}`, "", 403},
		{`{"name":"ghost","keep":0}`, "http://pai.test", 404},
		{`{"name":"one","keep":0,"extra":1}`, "http://pai.test", 400},
	} {
		if w := request(h, "POST", "/api/rewind", tc.body, nil, tc.origin); w.Code != tc.status {
			t.Fatalf("rewind %s: %d %s", tc.body, w.Code, w.Body.String())
		}
	}
}

// RetryFromHere backs the card's retry pill: it drops the reply at seq and
// every later turn, then answers again. It reuses Rewind plus Send, so the
// endpoint must call both in that order.
type retryOrderBackend struct {
	rewindBackend
	calls []string
}

func (b *retryOrderBackend) Rewind(name string, keep int, backup *bool) error {
	b.calls = append(b.calls, "rewind")
	return b.rewindBackend.Rewind(name, keep, backup)
}

func TestRetryAPI(t *testing.T) {
	b := &retryOrderBackend{rewindBackend: rewindBackend{}}
	m := runner.New(context.Background(), b, 1)
	defer m.Close()
	h := New(m, Options{})
	if w := request(h, "POST", "/api/retry", `{"name":"one","seq":2}`, nil, "http://pai.test"); w.Code != 202 {
		t.Fatalf("retry: %d %s", w.Code, w.Body.String())
	}
	if b.keep != 2 {
		t.Fatalf("rewind keep = %d, want 2", b.keep)
	}
	if w := request(h, "GET", "/api/retry", "", nil, ""); w.Code != 405 {
		t.Fatalf("method = %d", w.Code)
	}
	for _, tc := range []struct {
		body   string
		origin string
		status int
	}{
		{`{"name":"one","seq":-1}`, "http://pai.test", 400},
		{`{"name":"","seq":0}`, "http://pai.test", 400},
		{`{"name":"one","seq":0}`, "", 403},
		{`{"name":"ghost","seq":0}`, "http://pai.test", 404},
		{`{"name":"one","seq":0,"extra":1}`, "http://pai.test", 400},
	} {
		if w := request(h, "POST", "/api/retry", tc.body, nil, tc.origin); w.Code != tc.status {
			t.Fatalf("retry %s: %d %s", tc.body, w.Code, w.Body.String())
		}
	}
}

type roleBackend struct{ creationBackend }

func (roleBackend) Roles() ([]string, string, error) {
	return []string{"custom", "default"}, "default", nil
}
func (b roleBackend) CreateWithRole(name, cwd, role string) (runner.Meta, error) {
	if role == "" {
		role = "default"
	}
	if role != "custom" && role != "default" {
		return runner.Meta{}, errors.New("unknown role")
	}
	meta, err := b.Create(name, cwd)
	meta.Role = role
	return meta, err
}

func TestRolesAPI(t *testing.T) {
	m := runner.New(context.Background(), roleBackend{}, 1)
	defer m.Close()
	h := New(m, Options{})
	w := request(h, "GET", "/api/roles", "", nil, "")
	var body struct {
		Roles   []string `json:"roles"`
		Default string   `json:"default_role"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 200 || len(body.Roles) != 2 || body.Default != "default" {
		t.Fatalf("roles: %d %s", w.Code, w.Body.String())
	}
	if w := request(New(m, Options{Token: "secret"}), "GET", "/api/roles", "", nil, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request(h, "POST", "/api/roles", `{}`, nil, "http://pai.test"); w.Code != 405 {
		t.Fatal(w.Code)
	}
	for _, role := range []string{"", "custom", "invalid"} {
		body, _ := json.Marshal(map[string]string{"name": "selected", "working_dir": t.TempDir(), "role": role})
		w := request(h, "POST", "/api/create", string(body), nil, "http://pai.test")
		if role == "invalid" {
			if w.Code != 400 {
				t.Fatal(w.Code)
			}
			continue
		}
		var meta runner.Meta
		if role == "" {
			role = "default"
		}
		if err := json.Unmarshal(w.Body.Bytes(), &meta); err != nil || w.Code != 201 || meta.Role != role {
			t.Fatalf("create role: %d %s", w.Code, w.Body.String())
		}
	}
}

// settingsBackend creates sessions and remembers the model a create request
// applied, so the create-with-settings path can be observed end to end.
type settingsBackend struct {
	creationBackend
	model   string
	removed []string
}

func (*settingsBackend) Models() ([]string, string, error) {
	return []string{"test:custom"}, "test:custom", nil
}
func (b *settingsBackend) SetModel(name, model string) error {
	if model != "test:custom" {
		return errors.New("unknown provider")
	}
	b.model = model
	return nil
}
func (b *settingsBackend) Delete(name string) error {
	b.removed = append(b.removed, name)
	return nil
}

func TestCreateWithSettingsAPI(t *testing.T) {
	b := &settingsBackend{}
	m := runner.New(context.Background(), b, 1)
	defer m.Close()
	h := New(m, Options{})
	dir := t.TempDir()
	body, _ := json.Marshal(map[string]string{
		"name": "fresh", "working_dir": dir, "model": "test:custom", "reasoning": "high",
	})
	if w := request(h, "POST", "/api/create", string(body), nil, "http://pai.test"); w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if b.model != "test:custom" {
		t.Fatalf("model = %q, want test:custom", b.model)
	}
	if effort, err := m.Reasoning("fresh"); err != nil || effort != "high" {
		t.Fatalf("reasoning = %q, %v", effort, err)
	}

	// A rejected model rolls the fresh session back, so a retry is not blocked by
	// a half-created session.
	body, _ = json.Marshal(map[string]string{
		"name": "rejected", "working_dir": dir, "model": "other:model",
	})
	w := request(h, "POST", "/api/create", string(body), nil, "http://pai.test")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "unknown provider") {
		t.Fatalf("rejected model: %d %s", w.Code, w.Body.String())
	}
	if len(b.removed) != 1 || b.removed[0] != "rejected" {
		t.Fatalf("rollback = %v, want [rejected]", b.removed)
	}
}

func TestCreateAPI(t *testing.T) {
	m := runner.New(context.Background(), creationBackend{}, 1)
	defer m.Close()
	h := New(m, Options{})
	dir := t.TempDir()
	body, _ := json.Marshal(map[string]string{"name": "created", "working_dir": dir})
	w := request(h, "POST", "/api/create", string(body), nil, "http://pai.test")
	var meta runner.Meta
	if err := json.Unmarshal(w.Body.Bytes(), &meta); err != nil || w.Code != 201 || meta.Name != "created" || meta.Cwd != dir {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if _, err := m.Snapshot("created"); !errors.Is(err, runner.ErrNotFound) {
		t.Fatal("creation started worker")
	}
	for _, tc := range []struct {
		method, body, origin string
		code                 int
	}{
		{"GET", "", "", 405},
		{"POST", string(body), "https://evil.test", 403},
		{"POST", `{}`, "http://pai.test", 400},
		{"POST", `{"name":"bad","working_dir":"/nonexistent-pai-workspace"}`, "http://pai.test", 400},
		{"POST", `{"name":"bad","extra":true}`, "http://pai.test", 400},
	} {
		w = request(h, tc.method, "/api/create", tc.body, nil, tc.origin)
		if w.Code != tc.code {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	auth := New(m, Options{Token: "secret"})
	if w := request(auth, "POST", "/api/create", string(body), nil, "http://pai.test"); w.Code != 401 {
		t.Fatal(w.Code)
	}
	legacy, _ := setup(t, "")
	if w := request(legacy, "POST", "/api/send", `{"name":"one","text":"task","working_dir":"`+dir+`"}`, nil, "http://pai.test"); w.Code != 400 || !strings.Contains(w.Body.String(), "does not support working directories") {
		t.Fatalf("send: %d %s", w.Code, w.Body.String())
	}
}

// Assets are gzip-encoded when the client asks, and decompress to the embedded
// bytes unchanged.
func TestAssetsGzip(t *testing.T) {
	h, _ := setup(t, "")
	r := httptest.NewRequest(http.MethodGet, "/css/10-base.css", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("status %d, encoding %q", w.Code, w.Header().Get("Content-Encoding"))
	}
	if w.Header().Get("Vary") != "Accept-Encoding" {
		t.Errorf("missing Vary: Accept-Encoding")
	}
	gz, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	got, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	want, _ := assets.ReadFile("css/10-base.css")
	if string(got) != string(want) {
		t.Error("decompressed body differs from the embedded asset")
	}
}

// The sessions list carries the server's default workspace so the UI can prefill
// a new session's working directory (the user's home directory from `pai serve`).
func TestSessionsExposeDefaultCwd(t *testing.T) {
	m := runner.New(context.Background(), backend{}, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{ServerCwd: "/srv/work"})

	w := request(h, "GET", "/api/sessions", "", nil, "")
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	var body struct {
		DefaultCwd string `json:"default_cwd"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.DefaultCwd != "/srv/work" {
		t.Errorf("default_cwd = %q, want /srv/work", body.DefaultCwd)
	}
}

// allScripts concatenates every JavaScript module the page loads, in the order it
// loads them. The UI is split by concern, so a check that used to read one app.js
// has to read the set: the page is the source of truth for which files those are.
func allScripts(t *testing.T, h http.Handler) string {
	t.Helper()
	page := request(h, "GET", "/", "", nil, "").Body.String()
	var b strings.Builder
	for _, m := range regexp.MustCompile(`<script src="(/js/[^"]+)"`).FindAllStringSubmatch(page, -1) {
		resp := request(h, "GET", m[1], "", nil, "")
		if resp.Code != http.StatusOK {
			t.Fatalf("script %s: %d", m[1], resp.Code)
		}
		b.WriteString(resp.Body.String())
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		t.Fatal("the page names no /js/ modules")
	}
	return b.String()
}

func TestPageLoadsSessionUIAssets(t *testing.T) {
	h, _ := setup(t, "")
	w := request(h, "GET", "/", "", nil, "")
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	for _, markup := range []string{`<script src="/js/10-state.js" defer></script>`, `id="sessions"`} {
		if !strings.Contains(w.Body.String(), markup) {
			t.Fatalf("page missing required markup %q", markup)
		}
	}
	w = request(h, "GET", "/api/sessions", "", nil, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"one"`) {
		t.Fatalf("saved sessions unavailable: %d %s", w.Code, w.Body.String())
	}
}

func TestHTMLJavaScriptIDContract(t *testing.T) {
	h, _ := setup(t, "")
	html := request(h, "GET", "/", "", nil, "").Body.String()
	js := allScripts(t, h)
	ids := make(map[string]bool)
	for _, match := range regexp.MustCompile(`id="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		if ids[match[1]] {
			t.Errorf("duplicate HTML id %q", match[1])
		}
		ids[match[1]] = true
	}
	refs := regexp.MustCompile(`\$\(\s*['"]([^'"]+)['"]\s*\)`).FindAllStringSubmatch(js, -1)
	if len(refs) == 0 {
		t.Fatal("no literal JavaScript id references found")
	}
	for _, match := range refs {
		if !ids[match[1]] {
			t.Errorf("JavaScript references missing HTML id %q", match[1])
		}
	}
	if !strings.Contains(html, "Best partner, PAI!") {
		t.Error("missing welcome")
	}
}

// `element.children` is an HTMLCollection in a browser (no filter/find/map), even
// though the dependency-free test double uses a plain array. Calling an Array
// method on it throws at load and wedges the UI, so guard against it in source.
func TestAppDoesNotCallArrayMethodsOnChildren(t *testing.T) {
	h, _ := setup(t, "")
	js := allScripts(t, h)
	bad := regexp.MustCompile(`\.children(?:\s*\|\|\s*\[\]\))?\s*\.(filter|find|map|some|every|forEach)\s*\(`)
	if m := bad.FindString(js); m != "" {
		t.Fatalf("app.js calls an array method on element.children: %q", m)
	}
}

func TestPageLayoutNesting(t *testing.T) {
	h, _ := setup(t, "")
	page := request(h, "GET", "/", "", nil, "").Body.String()
	if !strings.Contains(page, `class="composer-dock"`) {
		t.Fatal("missing composer container")
	}
	// Browser recovery of malformed container tags can move the activity panel
	// outside the viewport grid, even when all required IDs are present.
	var stack []string
	var containers []string
	parents := make(map[string]string)
	for _, tag := range regexp.MustCompile(`<(/?)([a-z][a-z0-9-]*)\b[^>]*>`).FindAllStringSubmatch(page, -1) {
		name := tag[2]
		if strings.Contains(tag[0][1:], "<") {
			t.Fatalf("malformed tag: %s", tag[0])
		}
		switch name {
		case "meta", "link", "input", "br", "hr", "img":
			continue
		}
		if tag[1] == "" {
			container := name
			if match := regexp.MustCompile(`id="([^"]+)"|class="([^"]+)"`).FindStringSubmatch(tag[0]); match != nil {
				container = match[1] + match[2]
			}
			if len(containers) > 0 {
				parents[container] = containers[len(containers)-1]
			}
			containers = append(containers, container)
			stack = append(stack, name)
			continue
		}
		if len(stack) == 0 || stack[len(stack)-1] != name {
			t.Fatalf("unbalanced layout tag %s (stack %v)", tag[0], stack)
		}
		stack = stack[:len(stack)-1]
		containers = containers[:len(containers)-1]
	}
	if len(stack) != 0 {
		t.Fatalf("unclosed layout containers: %v", stack)
	}
	for child, parent := range map[string]string{
		"conversation-wrapper": "main", "conversation": "conversation-wrapper",
		"pending": "conversation-wrapper", "history": "conversation",
		"composer-dock": "main", "composer": "composer-dock", "activity": "app",
		// The settings live in their own <dialog> card: the header keeps the button and
		// the state line, and nothing that shapes a send takes a standing row.
		"config-panel": "header", "config-body": "config-panel", "config-row": "config-body", "model-form": "config-row", "role-form": "config-row",
		"working-dir-form": "config-row", "reasoning-form": "config-row",
		"apply-model": "model-form", "reasoning-widget": "context-pane", "reasoning-preview": "reasoning-widget", "reasoning-log": "reasoning-widget", "prev-input": "conversation-wrapper",
		"to-bottom": "conversation-wrapper", "session-role": "role-fieldset",
		"session-title-row": "header", "token-usage": "context-usage", "state": "status-row",
		"toggle-config": "session-title-row", "context-pane": "activity", "context-usage": "context-pane", "context-detail": "context-usage", "compress-now": "context-usage",
		"activity-tabs": "header", "notes-widget": "context-pane", "events": "notes-widget", "live-progress": "events", "log-pane": "activity", "diagnostics": "log-pane", "diagnostics-empty": "log-pane",
		"service-queue-box": "service-body", "service-queue": "service-queue-box",
	} {
		if parents[child] != parent {
			t.Errorf("%s parent = %q, want %q", child, parents[child], parent)
		}
	}
	if !strings.Contains(page, `aria-labelledby="pending-title"`) {
		t.Error("pending overlay missing accessible title reference")
	}
}

// An unknown reply choice is rejected before it reaches the manager.
func TestReplyRejectsUnknownChoice(t *testing.T) {
	h, _ := setup(t, "")
	w := request(h, "POST", "/api/reply", `{"name":"one","prompt_id":"1","choice":"bogus"}`, nil, "http://pai.test")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

func TestAuthenticationAndSecurity(t *testing.T) {
	h, _ := setup(t, "secret")
	if w := request(h, "GET", "/api/sessions", "", nil, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	for _, origin := range []string{"", "null", "http://evil.test", "https://pai.test", "http://pai.test/path", "http://user@pai.test"} {
		if w := request(h, "POST", "/api/login", `{"token":"secret"}`, nil, origin); w.Code != 403 {
			t.Fatalf("origin %q: %d", origin, w.Code)
		}
	}
	if w := request(h, "POST", "/api/login", `{"token":"wrong"}`, nil, "http://pai.test"); w.Code != 401 {
		t.Fatal(w.Code)
	}
	w := request(h, "POST", "/api/login", `{"token":"secret"}`, nil, "http://pai.test")
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("missing cookie")
	}
	cookie := cookies[0]
	if cookie.Value == "secret" || len(cookie.Value) != 64 || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Secure {
		t.Fatalf("bad cookie: %+v", cookie)
	}
	if w = request(h, "GET", "/api/sessions", "", cookie, ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	for _, header := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Cache-Control"} {
		if w.Header().Get(header) == "" {
			t.Fatal(header)
		}
	}
	if w = request(h, "GET", "/api/sessions?token=secret", "", cookie, ""); w.Code != 400 {
		t.Fatal(w.Code)
	}
	r := httptest.NewRequest("POST", "http://pai.test/api/login", strings.NewReader(`{"token":"secret"}`))
	r.Header.Set("Origin", "http://pai.test")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	r = httptest.NewRequest("POST", "https://pai.test/api/login", strings.NewReader(`{"token":"secret"}`))
	r.TLS = &tls.ConnectionState{}
	r.Header.Set("Origin", "https://pai.test")
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !w.Result().Cookies()[0].Secure {
		t.Fatal("TLS cookie not secure")
	}
	// Mutations must pass the origin gate even when authentication is disabled.
	open, _ := setup(t, "")
	if w = request(open, "POST", "/api/send", `{"name":"one","text":"hello"}`, nil, ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
}
func TestPendingPromptUI(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable; run node internal/web/app_test.js to check UI regressions")
	}
	output, err := exec.Command(node, "app_test.js").CombinedOutput()
	if err != nil {
		t.Fatalf("pending prompt UI: %v\n%s", err, output)
	}
}

func TestPublicOrigin(t *testing.T) {
	_, m := setup(t, "secret")
	for _, public := range []string{"https://public.example:8443", "http://public.example:8080"} {
		h := New(m, Options{Token: "secret", PublicOrigin: public})
		w := request(h, "POST", "/api/login", `{"token":"secret"}`, nil, public)
		if w.Code != 200 {
			t.Fatalf("public origin login: %d %s", w.Code, w.Body.String())
		}
		cookie := w.Result().Cookies()[0]
		if cookie.Secure != strings.HasPrefix(public, "https://") {
			t.Fatalf("public cookie: %+v", cookie)
		}
		for _, origin := range []string{"http://pai.test", "https://evil.example", public + "/", public + "?", public + "#", ""} {
			w = request(h, "POST", "/api/cancel", `{"name":"missing"}`, cookie, origin)
			if w.Code != 403 {
				t.Fatalf("public %s, origin %q: %d", public, origin, w.Code)
			}
		}
		w = request(h, "POST", "/api/cancel", `{"name":"missing"}`, cookie, public)
		if w.Code != 404 {
			t.Fatalf("public origin mutation: %d", w.Code)
		}
	}
	// Forwarded headers cannot supply either the origin or secure-cookie policy.
	for _, public := range []string{"", "https://public.example"} {
		h := New(m, Options{Token: "secret", PublicOrigin: public})
		r := httptest.NewRequest("POST", "http://pai.test/api/login", strings.NewReader(`{"token":"secret"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://evil.example")
		r.Header.Set("Forwarded", `host=evil.example;proto=https`)
		r.Header.Set("X-Forwarded-Host", "evil.example")
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("trusted forwarded origin")
		}
		if public == "" {
			r.Header.Set("Origin", "http://pai.test")
			w = httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 || w.Result().Cookies()[0].Secure {
				t.Fatal("trusted forwarded TLS")
			}
		}
	}
	for _, public := range []string{"https://public.example/", "ftp://public.example", "https://user@public.example", "https://public.example?", "https://public.example#", "not-an-origin"} {
		h := New(m, Options{PublicOrigin: public})
		w := request(h, "POST", "/api/login", `{"token":""}`, nil, "http://pai.test")
		if w.Code != 403 {
			t.Fatalf("invalid public origin fell back: %s", public)
		}
	}
}

// AllowOrigins accepts extra browser origins for mutations, so one server can
// answer on a second address (a LAN IP, say) while PublicOrigin stays canonical.
// It widens nothing else: another origin still has to authenticate there, and an
// unlisted one is still rejected.
func TestAllowedOrigins(t *testing.T) {
	_, m := setup(t, "secret")
	const public = "https://public.example:8443"
	const extra = "http://192.168.1.5:9384"
	h := New(m, Options{Token: "secret", PublicOrigin: public, AllowOrigins: []string{extra}})

	for _, tc := range []struct {
		origin string
		secure bool
	}{
		{public, true},
		// A plain-HTTP origin must not be handed a Secure cookie: the browser would
		// drop it, so login would succeed and the next request would 401.
		{extra, false},
	} {
		w := request(h, "POST", "/api/login", `{"token":"secret"}`, nil, tc.origin)
		if w.Code != 200 {
			t.Fatalf("origin %q login: %d %s", tc.origin, w.Code, w.Body.String())
		}
		cookie := w.Result().Cookies()[0]
		if cookie.Secure != tc.secure {
			t.Fatalf("origin %q cookie Secure = %v, want %v", tc.origin, cookie.Secure, tc.secure)
		}
		if w = request(h, "POST", "/api/cancel", `{"name":"missing"}`, cookie, tc.origin); w.Code != 404 {
			t.Fatalf("origin %q mutation: %d", tc.origin, w.Code)
		}
	}
	for _, origin := range []string{"http://192.168.1.6:9384", "http://evil.example", ""} {
		if w := request(h, "POST", "/api/cancel", `{"name":"missing"}`, nil, origin); w.Code != 403 {
			t.Fatalf("unlisted origin %q: %d", origin, w.Code)
		}
	}
	// The extra origin is matched strictly: a different scheme or port is not it.
	for _, origin := range []string{"https://192.168.1.5:9384", "http://192.168.1.5:9385", "http://192.168.1.5"} {
		if w := request(h, "POST", "/api/cancel", `{"name":"missing"}`, nil, origin); w.Code != 403 {
			t.Fatalf("near-miss origin %q: %d", origin, w.Code)
		}
	}
}

// A session URL serves the single-page shell, so a link or a reload opens that
// conversation; anything else under the prefix is still a 404, and nothing is
// ever read from disk by that name.
func TestSessionURLServesTheShell(t *testing.T) {
	h, _ := setup(t, "")
	for _, path := range []string{"/", "/session/one", "/session/20260101-120000-abcd"} {
		w := request(h, "GET", path, "", nil, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "<title>PAI workspace</title>") {
			t.Fatalf("GET %s = %d %q", path, w.Code, w.Body.String()[:min(40, len(w.Body.String()))])
		}
	}
	for _, path := range []string{"/session/", "/session/a/b", "/session", "/sessions/one", "/session/one/"} {
		if w := request(h, "GET", path, "", nil, ""); w.Code != 404 {
			t.Fatalf("GET %s = %d, want 404", path, w.Code)
		}
	}
	if w := request(h, "POST", "/session/one", "", nil, ""); w.Code != 405 {
		t.Fatalf("POST /session/one = %d, want 405", w.Code)
	}
}

func TestConfirmationSnapshotRetainsTool(t *testing.T) {
	m := runner.New(context.Background(), backend{confirm: true}, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})
	w := request(h, "POST", "/api/send", `{"name":"one","text":"request confirmation"}`, nil, "http://pai.test")
	if w.Code != 202 {
		t.Fatal(w.Body.String())
	}
	s := wait(t, m, func(s runner.Snapshot) bool { return s.Pending != nil })
	if s.Pending.Kind != "confirm" || s.Pending.Tool == nil {
		t.Fatalf("missing retained tool: %+v", s.Pending)
	}
	for i := 0; i < 2; i++ {
		w = request(h, "GET", "/api/snapshot?name=one", "", nil, "")
		var got runner.Snapshot
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Pending == nil || got.Pending.ID != s.Pending.ID || got.Pending.Tool == nil || got.Pending.Tool.Name != "execute" || got.Pending.Tool.Detail != "printf web-confirmation" {
			t.Fatalf("snapshot lost approval context: %+v", got.Pending)
		}
	}
	server := httptest.NewServer(h)
	defer server.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	for i := 0; i < 2; i++ {
		response, err := client.Get(server.URL + "/api/events?name=one")
		if err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(response.Body).ReadString('\n')
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		var event runner.Event
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
			t.Fatal(err)
		}
		if event.Snapshot.Pending == nil || event.Snapshot.Pending.Tool == nil || !reflect.DeepEqual(*event.Snapshot.Pending.Tool, *s.Pending.Tool) {
			t.Fatal("SSE reconnect lost tool")
		}
	}
}

func TestLimitsPaginationAndMethods(t *testing.T) {
	h, _ := setup(t, "")
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/sessions?limit=1&offset=1", "", 200},
		{"GET", "/api/history?name=one&offset=1&limit=1", "", 200},
		{"GET", "/api/history?limit=201", "", 400},
		{"GET", "/api/history?offset=-1", "", 400},
		{"GET", "/api/send", "", 405},
		{"POST", "/api/send", `{"name":"one","text":"x","unexpected":1}`, 400},
		{"POST", "/api/send", `{"name":"one","text":"x"} {}`, 400},
		{"POST", "/api/send", `{"name":"one","text":"` + strings.Repeat("x", requestLimit) + `"}`, 413},
		{"POST", "/api/send", `{"name":"","text":"x"}`, 400},
		{"POST", "/api/send", `{"name":"one","text":"/new"}`, 400},
		{"POST", "/api/cancel", `{"name":"missing"}`, 404},
		{"GET", "/api/snapshot?name=missing", "", 404},
	} {
		w := request(h, tc.method, tc.path, tc.body, nil, "http://pai.test")
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	w := request(h, "GET", "/api/sessions?offset=1&limit=1", "", nil, "")
	var page struct {
		Sessions []runner.Meta
		Total    int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Sessions) != 1 || page.Sessions[0].Name != "two" {
		t.Fatal(page)
	}
	r := httptest.NewRequest("POST", "http://pai.test/api/login", strings.NewReader(`{}`))
	r.Header.Set("Origin", "http://pai.test")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatal(w.Code)
	}
}
func wait(t *testing.T, m *runner.Manager, match func(runner.Snapshot) bool) runner.Snapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s, err := m.Snapshot("one")
		if err == nil && match(s) {
			return s
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("runtime did not reach expected state")
	return runner.Snapshot{}
}
func TestCancelPendingAndSSECleanup(t *testing.T) {
	m := runner.New(context.Background(), backend{confirm: true}, 2)
	t.Cleanup(m.Close)
	h := New(m, Options{})
	w := request(h, "POST", "/api/send", `{"name":"one","text":"hello"}`, nil, "http://pai.test")
	if w.Code != 202 {
		t.Fatal(w.Body.String())
	}
	s := wait(t, m, func(s runner.Snapshot) bool { return s.Pending != nil })
	// A failed deadline/write path must relinquish its subscriber slot.
	r := httptest.NewRequest("GET", "http://pai.test/api/events?name=one", nil)
	h.ServeHTTP(&failedDeadlineWriter{httptest.NewRecorder()}, r)
	for i := 0; i < 32; i++ {
		_, unsubscribe, err := m.Subscribe("one")
		if err != nil {
			t.Fatalf("leaked SSE subscription: %v", err)
		}
		defer unsubscribe()
	}
	w = request(h, "POST", "/api/cancel", `{"name":"one"}`, nil, "http://pai.test")
	if w.Code != 202 {
		t.Fatal(w.Body.String())
	}
	body, _ := json.Marshal(map[string]any{"name": "one", "prompt_id": s.Pending.ID, "text": "late"})
	w = request(h, "POST", "/api/reply", string(body), nil, "http://pai.test")
	if w.Code != 409 && w.Code != 404 {
		t.Fatalf("cancel left replyable prompt: %d", w.Code)
	}
}

type failedDeadlineWriter struct{ *httptest.ResponseRecorder }

func (*failedDeadlineWriter) SetWriteDeadline(time.Time) error {
	return errors.New("connection no longer writable")
}

// The diagnostics stream is the browser counterpart of `pai serve --debug-log`:
// read-only, authenticated like every other API, and it ends with its request
// context rather than outliving the page.
// A streaming response must clear the request read deadline ServeHTTP arms for
// ordinary requests; otherwise the connection dies when that deadline expires
// (it used to cut every SSE stream at ten seconds).
func TestSSEClearsReadDeadline(t *testing.T) {
	w := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	r := httptest.NewRequest("GET", "http://pai.test/api/diagnostics", nil)
	values := make(chan runner.Event)
	close(values)
	streamSSE(w, r, values)
	if !w.readDeadline.IsZero() {
		t.Fatalf("read deadline = %v, want cleared", w.readDeadline)
	}
}

type deadlineWriter struct {
	*httptest.ResponseRecorder
	readDeadline time.Time
}

func (w *deadlineWriter) SetReadDeadline(t time.Time) error {
	w.readDeadline = t
	return nil
}

func (w *deadlineWriter) SetWriteDeadline(time.Time) error { return nil }

func TestDiagnosticsStream(t *testing.T) {
	m := runner.New(context.Background(), backend{}, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequest("GET", "http://pai.test/api/diagnostics", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(w, r)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("diagnostics stream did not end with its context")
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type = %q, want text/event-stream", ct)
	}
	if w := request(h, "POST", "/api/diagnostics", "", nil, "http://pai.test"); w.Code != 405 {
		t.Fatalf("POST = %d, want 405", w.Code)
	}
	if w := request(New(m, Options{Token: "secret"}), "GET", "/api/diagnostics", "", nil, ""); w.Code != 401 {
		t.Fatalf("unauthenticated = %d, want 401", w.Code)
	}
}

// The page's one SSE connection carries the open session's events and the
// global host diagnostics together, tagged by kind, and keeps working across a
// settings change that retires the worker and the next send's fresh one.
func TestStreamCarriesEventsAndDiagnostics(t *testing.T) {
	b := &modelBackend{backend: backend{confirm: true}}
	m := runner.New(context.Background(), b, 2)
	t.Cleanup(m.Close)
	h := New(m, Options{})
	post := func(path, body string, status int) {
		t.Helper()
		w := request(h, "POST", "/api/"+path, body, nil, "http://pai.test")
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	post("send", `{"name":"one","text":"hello"}`, 202)
	s := wait(t, m, func(s runner.Snapshot) bool { return s.Pending != nil })

	server := httptest.NewServer(h)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/stream?name=one", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	frames := make(chan streamFrame, 128)
	go func() {
		defer close(frames)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var f streamFrame
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &f); err != nil {
				return
			}
			select {
			case frames <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	next := func(match func(streamFrame) bool, what string) streamFrame {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case f, ok := <-frames:
				if !ok {
					t.Fatalf("stream closed while waiting for %s", what)
				}
				if match(f) {
					return f
				}
			case <-deadline:
				t.Fatalf("no %s frame on the stream", what)
			}
		}
	}

	// The session's initial snapshot arrives on the same connection.
	snap := next(func(f streamFrame) bool {
		return f.Kind == "event" && f.Event != nil && f.Event.Type == "snapshot"
	}, "session snapshot")
	if snap.Event.Snapshot.Pending == nil || snap.Event.Snapshot.Pending.ID != s.Pending.ID {
		t.Fatalf("first snapshot lost the pending approval: %+v", snap.Event.Snapshot.Pending)
	}

	// Answering it emits a tool diagnostic, tagged so the page can route it to
	// the Logs tab instead of the conversation.
	body, _ := json.Marshal(map[string]any{"name": "one", "prompt_id": s.Pending.ID, "text": "", "choice": "deny"})
	post("reply", string(body), 202)
	diag := next(func(f streamFrame) bool {
		return f.Kind == "diagnostic" && f.Diagnostic != nil && f.Diagnostic.Kind == "tool"
	}, "tool diagnostic")
	if diag.Diagnostic.Session != "one" || diag.Diagnostic.Subject != "execute" || diag.Diagnostic.Outcome != "skipped" {
		t.Fatalf("tool diagnostic = %+v", diag.Diagnostic)
	}

	// A settings change retires the worker and closes its event channel. The
	// stream stays up and subscribes to the next worker when one starts.
	wait(t, m, func(s runner.Snapshot) bool { return s.State == "awaiting" })
	post("model", `{"name":"one","model":"test:custom"}`, 200)
	post("send", `{"name":"one","text":"again"}`, 202)
	fresh := next(func(f streamFrame) bool {
		return f.Kind == "event" && f.Event != nil && f.Event.Type == "snapshot" && f.Event.Snapshot.State != "stopped"
	}, "fresh worker snapshot")
	if fresh.Event.Snapshot.Name != "one" {
		t.Fatalf("fresh worker snapshot = %+v", fresh.Event.Snapshot)
	}

	// The combined stream is authenticated and read-only like the others.
	if w := request(New(m, Options{Token: "secret"}), "GET", "/api/stream?name=one", "", nil, ""); w.Code != 401 {
		t.Fatalf("unauthenticated = %d, want 401", w.Code)
	}
	if w := request(h, "POST", "/api/stream", "", nil, "http://pai.test"); w.Code != 405 {
		t.Fatalf("POST = %d, want 405", w.Code)
	}
}

func TestActionsAndSSEReconnect(t *testing.T) {
	m := runner.New(context.Background(), backend{confirm: true}, 2)
	t.Cleanup(m.Close)
	h := New(m, Options{})
	post := func(path, body string, status int) {
		t.Helper()
		w := request(h, "POST", "/api/"+path, body, nil, "http://pai.test")
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	post("send", `{"name":"one","text":"hello"}`, 202)
	s := wait(t, m, func(s runner.Snapshot) bool { return s.Pending != nil })
	server := httptest.NewServer(h)
	defer server.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	// Disconnect/reconnect recovers the same replyable prompt and leaves it active.
	for i := 0; i < 2; i++ {
		response, err := client.Get(server.URL + "/api/events?name=one")
		if err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(response.Body).ReadString('\n')
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		var event runner.Event
		if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
			t.Fatal(err)
		}
		if event.Type != "snapshot" || event.Snapshot.Pending == nil || event.Snapshot.Pending.ID != s.Pending.ID {
			t.Fatal(event)
		}
	}
	post("reply", `{"name":"one","prompt_id":"stale","text":"yes"}`, 409)
	body, _ := json.Marshal(map[string]any{"name": "one", "prompt_id": s.Pending.ID, "text": "target"})
	post("reply", string(body), 202)
	post("reply", string(body), 409)
	wait(t, m, func(s runner.Snapshot) bool { return s.State == "awaiting" })
	post("steer", `{"name":"one","text":"next"}`, 202)
	wait(t, m, func(s runner.Snapshot) bool { return s.State == "awaiting" && s.Queued == 0 })
	post("cancel", `{"name":"one"}`, 202)
	post("steer", `{"name":"one","text":"/help"}`, 400)
}

// serviceViewBackend exposes one service; everything else falls through to the
// plain test backend.
type serviceViewBackend struct{ backend }

func (serviceViewBackend) ServiceView(name string) (runner.ServiceView, error) {
	if name != "svc" {
		return runner.ServiceView{}, fmt.Errorf("%w: %s", runner.ErrNotFound, name)
	}
	return runner.ServiceView{
		Meta:   runner.Meta{Name: "svc", ID: "sid-1", Mode: runner.ModeService, State: "parked"},
		Status: "level 3.8 m, above the warning band",
		Spec:   `{"goal":"watch the river"}`,
		Phase:  "parked",
		Watchers: []runner.WatcherState{
			{ID: "w1", Name: "river", Enabled: true, LastState: `{"value":"3.8"}`},
		},
		Queue: []runner.QueuedEvent{
			{ID: 7, Class: "peer", Priority: 60, Kind: "mail", Source: "session:alice", Payload: "check the gate", At: time.Now()},
		},
	}, nil
}

// The group view is readable while a server holds the store lock: it carries the
// roster with each member's persisted state and the board, which /api/sessions
// does not.
type groupViewBackend struct{ backend }

func (groupViewBackend) GroupByName(name string) (core.Group, bool, error) {
	if name != "hydro" {
		return core.Group{}, false, nil
	}
	return core.Group{ID: "g1", Name: "hydro", Goal: "keep the gates safe", LeadID: "c1", LeadName: "coord", MaxMembers: 8, Members: 2}, true, nil
}

func (groupViewBackend) GroupBySession(string) (core.Group, bool, error) {
	return core.Group{ID: "g1", Name: "hydro", LeadID: "c1"}, true, nil
}

func (groupViewBackend) Groups() ([]core.Group, error) {
	return []core.Group{{ID: "g1", Name: "hydro", LeadName: "coord", MaxMembers: 8, Members: 2}}, nil
}

func (groupViewBackend) GroupMembers(string) ([]core.GroupMember, error) {
	return []core.GroupMember{
		{GroupID: "g1", SessionID: "c1", Name: "coord"},
		{GroupID: "g1", SessionID: "h1", Name: "hydro"},
	}, nil
}

func (groupViewBackend) CreateTask(core.Task) (core.Task, error) { return core.Task{}, nil }
func (groupViewBackend) Task(string) (core.Task, error)          { return core.Task{}, runner.ErrNotFound }
func (groupViewBackend) Tasks(string, []core.TaskStatus, int) ([]core.Task, error) {
	return []core.Task{{ID: "t1", GroupID: "g1", Title: "check the gate", Status: core.TaskOpen, Version: 1}}, nil
}
func (groupViewBackend) ClaimTask(string, string, time.Time, time.Duration) (core.Task, error) {
	return core.Task{}, nil
}
func (groupViewBackend) UpdateTask(string, string, int, core.TaskStatus, string, bool, time.Time) (core.Task, error) {
	return core.Task{}, nil
}
func (groupViewBackend) ExpireTasks(time.Time) ([]core.Task, error) { return nil, nil }
func (groupViewBackend) OrphanTasksOwnedBy(string, time.Time) ([]core.Task, error) {
	return nil, nil
}
func (groupViewBackend) DueEscalations(string, time.Time) ([]core.Task, error) { return nil, nil }
func (groupViewBackend) MarkTaskEscalated(string, core.TaskStatus, time.Time) (bool, error) {
	return false, nil
}

func TestGroupViewAPI(t *testing.T) {
	m := runner.New(context.Background(), groupViewBackend{}, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})

	w := request(h, http.MethodGet, "/api/group?name=hydro", "", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("group view: %d %s", w.Code, w.Body.String())
	}
	var view runner.GroupView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Group.Name != "hydro" || view.Group.Goal == "" || len(view.Members) != 2 {
		t.Fatalf("view = %+v", view)
	}
	if !view.Members[0].Lead || view.Members[1].Lead {
		t.Fatalf("lead flag = %+v", view.Members)
	}
	if len(view.Tasks) != 1 || view.Tasks[0].Title != "check the gate" {
		t.Fatalf("board = %+v", view.Tasks)
	}
	// The browser reads snake_case keys. core.Group and core.Task carry JSON tags
	// for exactly this reason: without them the panel bound undefined and rendered
	// every name and goal as "undefined" while the API looked healthy.
	for _, key := range []string{`"lead_name"`, `"max_members"`, `"members"`, `"title"`, `"status"`, `"version"`} {
		if !strings.Contains(w.Body.String(), key) {
			t.Fatalf("group view is missing %s: %s", key, w.Body.String())
		}
	}

	if w := request(h, http.MethodGet, "/api/group?name=nope", "", nil, ""); w.Code != http.StatusNotFound {
		t.Fatalf("unknown group = %d, want 404", w.Code)
	}

	w = request(h, http.MethodGet, "/api/group", "", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("group list: %d %s", w.Code, w.Body.String())
	}
	var listed struct {
		Groups []core.Group `json:"groups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Groups) != 1 || listed.Groups[0].Name != "hydro" {
		t.Fatalf("groups = %+v", listed.Groups)
	}
}

// The service view is readable while a server holds the store lock: it carries
// the last report, the manifest, and the probes, which /api/sessions does not.
func TestServiceViewAPI(t *testing.T) {
	m := runner.New(context.Background(), serviceViewBackend{}, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})

	w := request(h, http.MethodGet, "/api/service?name=svc", "", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("service view: %d %s", w.Code, w.Body.String())
	}
	var view runner.ServiceView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Name != "svc" || view.Mode != runner.ModeService || view.State != "parked" {
		t.Fatalf("view = %+v", view)
	}
	if !strings.Contains(view.Status, "level 3.8") || len(view.Watchers) != 1 || view.Watchers[0].Name != "river" {
		t.Fatalf("view detail = %+v", view)
	}
	if len(view.Queue) != 1 || view.Queue[0].Class != "peer" || view.Queue[0].Priority != 60 || view.Queue[0].Source != "session:alice" {
		t.Fatalf("view queue = %+v", view.Queue)
	}

	if w := request(h, http.MethodGet, "/api/service?name=nope", "", nil, ""); w.Code != http.StatusNotFound {
		t.Fatalf("unknown service = %d, want 404", w.Code)
	}
}

// modeBackend reports one chat and one service session, so the sidebar filter can
// be checked without a store.
type modeBackend struct{ backend }

func (modeBackend) List() ([]runner.Meta, error) {
	return []runner.Meta{
		{Name: "chatty", Mode: runner.ModeChat},
		{Name: "watcher", Mode: runner.ModeService, State: "suspended"},
		{Name: "legacy"},
	}, nil
}

func TestSessionsModeFilter(t *testing.T) {
	m := runner.New(context.Background(), modeBackend{}, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})

	names := func(query string) []string {
		t.Helper()
		w := request(h, http.MethodGet, "/api/sessions?offset=0&limit=10"+query, "", nil, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
		}
		var page struct {
			Sessions []runner.Meta `json:"sessions"`
			Total    int           `json:"total"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if page.Total != len(page.Sessions) {
			t.Fatalf("%s: total = %d, sessions = %d", query, page.Total, len(page.Sessions))
		}
		out := make([]string, 0, len(page.Sessions))
		for _, meta := range page.Sessions {
			out = append(out, meta.Name)
		}
		return out
	}

	if got := names(""); len(got) != 3 {
		t.Fatalf("unfiltered = %v", got)
	}
	// A session stored before the mode column counts as chat.
	if got := names("&mode=chat"); strings.Join(got, ",") != "chatty,legacy" {
		t.Fatalf("chat = %v", got)
	}
	if got := names("&mode=service"); strings.Join(got, ",") != "watcher" {
		t.Fatalf("service = %v", got)
	}
	if w := request(h, http.MethodGet, "/api/sessions?mode=bogus", "", nil, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad mode = %d, want 400", w.Code)
	}
}

// serviceCreateBackend records the create request and returns a view, so the
// handler's validation and status code can be pinned without a store.
type serviceCreateBackend struct {
	backend
	created string
	approve bool
}

func (b *serviceCreateBackend) CreateService(name, manifest string, approve bool) (runner.ServiceView, error) {
	b.created, b.approve = manifest, approve
	return runner.ServiceView{
		Meta:   runner.Meta{Name: name, ID: "sid-new", Mode: runner.ModeService},
		Status: "",
		Spec:   `{"goal":"g"}`,
	}, nil
}

func TestServiceNormalizeAPI(t *testing.T) {
	m := runner.New(context.Background(), &serviceCreateBackend{}, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})

	body := `{"manifest":"[service]\ngoal = \"watch\"\nrole = \"devops\"\nworkspace = \"/w\"\n[[watcher]]\nname = \"tick\"\ninterval = \"5m\"\n"}`
	w := request(h, http.MethodPost, "/api/service/normalize", body, nil, "http://pai.test")
	if w.Code != http.StatusOK {
		t.Fatalf("normalize: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Spec         string `json:"spec"`
		ManifestTOML string `json:"manifest_toml"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Spec, `"interval":"5m0s"`) || !strings.Contains(got.ManifestTOML, `name = "tick"`) {
		t.Fatalf("normalized = %+v", got)
	}

	w = request(h, http.MethodPost, "/api/service/normalize", `{"manifest":"[service]\ngoal = \"g\"\nreport_interval = \"1h\"\n"}`, nil, "http://pai.test")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "report_interval was removed") {
		t.Fatalf("removed key = %d %s", w.Code, w.Body.String())
	}

	// A draft with no goal yet is still normalizable: the editor round-trips the
	// TOML into form state, and saving is what validates.
	w = request(h, http.MethodPost, "/api/service/normalize", `{"manifest":"[service]\nrole = \"devops\"\nworkspace = \"/w\"\n"}`, nil, "http://pai.test")
	if w.Code != http.StatusOK {
		t.Fatalf("goal-less draft = %d %s", w.Code, w.Body.String())
	}
}

func TestServiceCreateAPI(t *testing.T) {
	b := &serviceCreateBackend{}
	m := runner.New(context.Background(), b, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})

	body := `{"name":"river","manifest":"[service]\ngoal = \"watch\"\n","approve_commands":true}`
	w := request(h, http.MethodPost, "/api/service", body, nil, "http://pai.test")
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if b.created == "" || !b.approve {
		t.Fatalf("backend saw manifest=%q approve=%v", b.created, b.approve)
	}
	var view runner.ServiceView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || view.Name != "river" || view.Mode != runner.ModeService {
		t.Fatalf("view = %+v, %v", view, err)
	}

	if w := request(h, http.MethodPost, "/api/service", `{"manifest":"x"}`, nil, "http://pai.test"); w.Code != http.StatusBadRequest {
		t.Fatalf("missing name = %d, want 400", w.Code)
	}
	if w := request(h, http.MethodPost, "/api/service", `{"name":"river"}`, nil, "http://pai.test"); w.Code != http.StatusBadRequest {
		t.Fatalf("missing manifest = %d, want 400", w.Code)
	}
}

// groupAdminAPI is a writable directory double: it keeps rows in memory, so the
// POST path (write, then read the view back) is exercised the way the panel uses
// it.
type groupAdminAPI struct {
	backend
	groups  map[string]core.Group
	members map[string][]core.GroupMember
	// calls records one line per accepted write, so a test can tell which port
	// method the endpoint used rather than just that something changed.
	calls []string
	// activityLimit records the window the last timeline read asked for.
	activityLimit int
}

func (b *groupAdminAPI) GroupByName(name string) (core.Group, bool, error) {
	g, ok := b.groups[name]
	return g, ok, nil
}

func (b *groupAdminAPI) GroupBySession(id string) (core.Group, bool, error) {
	for name, list := range b.members {
		for _, m := range list {
			if m.SessionID == id {
				return b.groups[name], true, nil
			}
		}
	}
	return core.Group{}, false, nil
}

func (b *groupAdminAPI) Groups() ([]core.Group, error) {
	out := make([]core.Group, 0, len(b.groups))
	for _, g := range b.groups {
		out = append(out, g)
	}
	return out, nil
}

func (b *groupAdminAPI) GroupMembers(groupID string) ([]core.GroupMember, error) {
	for name, list := range b.members {
		if b.groups[name].ID == groupID {
			return list, nil
		}
	}
	return nil, nil
}

func (b *groupAdminAPI) CreateGroup(name, goal, lead string, members []string, maxMembers int) error {
	g := core.Group{ID: "g-" + name, Name: name, Goal: goal, LeadID: "id-" + lead, MaxMembers: maxMembers, Members: len(members)}
	list := make([]core.GroupMember, 0, len(members))
	for _, m := range members {
		list = append(list, core.GroupMember{GroupID: g.ID, SessionID: "id-" + m, Name: m})
	}
	b.groups[name] = g
	b.members[name] = list
	b.calls = append(b.calls, "create "+name)
	return nil
}

func (b *groupAdminAPI) AddGroupMember(group, session string) error {
	g := b.groups[group]
	b.members[group] = append(b.members[group], core.GroupMember{GroupID: g.ID, SessionID: "id-" + session, Name: session})
	g.Members = len(b.members[group])
	b.groups[group] = g
	b.calls = append(b.calls, "add "+group+" "+session)
	return nil
}

func (b *groupAdminAPI) RemoveGroupMember(group, session string) error {
	kept := b.members[group][:0]
	for _, m := range b.members[group] {
		if m.Name != session {
			kept = append(kept, m)
		}
	}
	b.members[group] = kept
	g := b.groups[group]
	g.Members = len(kept)
	b.groups[group] = g
	b.calls = append(b.calls, "remove "+group+" "+session)
	return nil
}

func (b *groupAdminAPI) DeleteGroup(name string) error {
	delete(b.groups, name)
	delete(b.members, name)
	b.calls = append(b.calls, "delete "+name)
	return nil
}

// SetGroupLead hands the escalation address to a member, like the store.
func (b *groupAdminAPI) SetGroupLead(group, session string) error {
	g := b.groups[group]
	found := false
	for _, m := range b.members[group] {
		if m.Name == session {
			found = true
			break
		}
	}
	if !found {
		return runner.ErrNotFound
	}
	g.LeadID = "id-" + session
	b.groups[group] = g
	b.calls = append(b.calls, "lead "+group+" "+session)
	return nil
}

// SetGroupMemberIntro records the description on the roster row, like the store.
func (b *groupAdminAPI) SetGroupMemberIntro(group, session, intro string) error {
	for i, m := range b.members[group] {
		if m.Name == session {
			b.members[group][i].Intro = intro
			b.calls = append(b.calls, "intro "+group+" "+session)
			return nil
		}
	}
	return runner.ErrNotFound
}

// List names one resident service, so a start/stop action takes the real path
// (a member that is not a service is reported as a failure).
func (b *groupAdminAPI) List() ([]runner.Meta, error) {
	return []runner.Meta{{Name: "hydro", ID: "id-hydro", Mode: runner.ModeService}}, nil
}

func (b *groupAdminAPI) GroupActivity(members []core.GroupMember, limit int) ([]runner.GroupActivity, error) {
	b.activityLimit = limit
	return []runner.GroupActivity{{Kind: "mail", From: "coord", To: "hydro", Detail: "gate schedule final?"}}, nil
}

// Creating a group from the browser is one POST with an action; the response is
// the same view GET returns, so the panel does not need a second round trip.
func TestGroupCreateAPI(t *testing.T) {
	b := &groupAdminAPI{groups: map[string]core.Group{}, members: map[string][]core.GroupMember{}}
	m := runner.New(context.Background(), b, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})

	body := `{"action":"create","name":"hydro","goal":"keep the gates safe","lead":"coord","members":["coord","hydro"],"max_members":4}`
	w := request(h, http.MethodPost, "/api/group", body, nil, "http://pai.test")
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var view runner.GroupView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Group.Name != "hydro" || view.Group.Goal != "keep the gates safe" || len(view.Members) != 2 {
		t.Fatalf("view = %+v", view)
	}
	if len(b.calls) != 1 || b.calls[0] != "create hydro" {
		t.Fatalf("calls = %v", b.calls)
	}

	// Membership is edited by the same endpoint, one action at a time.
	if w := request(h, http.MethodPost, "/api/group", `{"action":"add","name":"hydro","session":"met"}`, nil, "http://pai.test"); w.Code != http.StatusOK {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	if w := request(h, http.MethodPost, "/api/group", `{"action":"remove","name":"hydro","session":"met"}`, nil, "http://pai.test"); w.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", w.Code, w.Body.String())
	}
	if w := request(h, http.MethodPost, "/api/group", `{"action":"delete","name":"hydro"}`, nil, "http://pai.test"); w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if _, found := b.groups["hydro"]; found {
		t.Fatal("the group survived the delete")
	}

	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"action":"create"}`, http.StatusBadRequest},
		{`{"action":"add","name":"hydro"}`, http.StatusBadRequest},
		{`{"action":"rename","name":"hydro"}`, http.StatusBadRequest},
	} {
		if w := request(h, http.MethodPost, "/api/group", tc.body, nil, "http://pai.test"); w.Code != tc.want {
			t.Fatalf("%s = %d, want %d", tc.body, w.Code, tc.want)
		}
	}
	if w := request(h, http.MethodPut, "/api/group", "", nil, "http://pai.test"); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT = %d, want 405", w.Code)
	}
}

// The timeline window is a separate read: the group view carries the newest few
// rows, and a reader who wants more asks for a wider window without re-reading
// the roster or the board.
func TestGroupActivityAPI(t *testing.T) {
	b := &groupAdminAPI{
		groups:  map[string]core.Group{"hydro": {ID: "g1", Name: "hydro", MaxMembers: 8}},
		members: map[string][]core.GroupMember{"hydro": {{GroupID: "g1", SessionID: "id-coord", Name: "coord"}}},
	}
	m := runner.New(context.Background(), b, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})

	w := request(h, http.MethodGet, "/api/group/activity?name=hydro", "", nil, "http://pai.test")
	if w.Code != http.StatusOK {
		t.Fatalf("activity: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Activity []runner.GroupActivity `json:"activity"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Activity) != 1 || body.Activity[0].Kind != "mail" {
		t.Fatalf("activity = %+v", body.Activity)
	}
	if b.activityLimit != 10 {
		t.Fatalf("default limit = %d, want 10", b.activityLimit)
	}

	if w := request(h, http.MethodGet, "/api/group/activity?name=hydro&limit=25", "", nil, "http://pai.test"); w.Code != http.StatusOK {
		t.Fatalf("limit: %d %s", w.Code, w.Body.String())
	}
	if b.activityLimit != 25 {
		t.Fatalf("requested limit = %d, want 25", b.activityLimit)
	}
	if w := request(h, http.MethodGet, "/api/group/activity?name=missing", "", nil, "http://pai.test"); w.Code != http.StatusNotFound {
		t.Fatalf("missing group = %d, want 404", w.Code)
	}
	if w := request(h, http.MethodGet, "/api/group/activity", "", nil, "http://pai.test"); w.Code != http.StatusBadRequest {
		t.Fatalf("missing name = %d, want 400", w.Code)
	}
}

// A member description and a group-wide start/stop go through the same endpoint:
// one action, one response. The description is flattened and bounded before it
// reaches the store, and a start names the members that refused.
func TestGroupIntroAndStateAPI(t *testing.T) {
	b := &groupAdminAPI{
		groups:  map[string]core.Group{},
		members: map[string][]core.GroupMember{},
	}
	m := runner.New(context.Background(), b, 1)
	t.Cleanup(m.Close)
	h := New(m, Options{})
	if err := m.StartServices(); err != nil {
		t.Fatal(err)
	}
	post := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		return request(h, http.MethodPost, "/api/group", body, nil, "http://pai.test")
	}
	post(`{"action":"create","name":"hydro","goal":"g","members":["hydro","coord"]}`)

	w := post(`{"action":"intro","name":"hydro","session":"hydro","intro":"  watches\n the   river level "}`)
	if w.Code != http.StatusOK {
		t.Fatalf("intro: %d %s", w.Code, w.Body.String())
	}
	var view runner.GroupView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, mem := range view.Members {
		if mem.Name == "hydro" && mem.Intro == "watches the river level" {
			found = true
		}
	}
	if !found {
		t.Fatalf("roster = %+v, want the flattened description", view.Members)
	}
	if w := post(`{"action":"intro","name":"hydro","session":"hydro","intro":"` + strings.Repeat("x", 201) + `"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("over-long intro = %d, want 400", w.Code)
	}

	// The escalation address moves by the same one-action endpoint: a member
	// takes over, an unknown session is refused.
	w = post(`{"action":"lead","name":"hydro","session":"coord"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("lead: %d %s", w.Code, w.Body.String())
	}
	var handover runner.GroupView
	if err := json.Unmarshal(w.Body.Bytes(), &handover); err != nil {
		t.Fatal(err)
	}
	if handover.Group.LeadID != "id-coord" {
		t.Fatalf("lead after handover = %q, want id-coord", handover.Group.LeadID)
	}
	if w := post(`{"action":"lead","name":"hydro","session":"missing"}`); w.Code == http.StatusOK {
		t.Fatalf("an unknown session became lead: %d %s", w.Code, w.Body.String())
	}

	// hydro is a resident service (started at startup) and coord is not: stopping
	// changes one member and names the other instead of failing the whole action.
	counts := func(body string) (int, map[string]string) {
		t.Helper()
		w := post(body)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
		var out struct {
			Changed int               `json:"changed"`
			Failed  map[string]string `json:"failed"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Changed, out.Failed
	}
	if changed, failed := counts(`{"action":"stop","name":"hydro"}`); changed != 1 || failed["coord"] == "" {
		t.Fatalf("stop = %d %v, want one change and coord refused", changed, failed)
	}
	// Now it is stopped, so starting it is a real transition too.
	if changed, failed := counts(`{"action":"start","name":"hydro"}`); changed != 1 || failed["coord"] == "" {
		t.Fatalf("start = %d %v, want one change and coord refused", changed, failed)
	}
}
