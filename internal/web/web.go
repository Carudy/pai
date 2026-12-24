// Package web exposes a runner manager through a same-origin browser UI.
package web

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/runner"
)

// Options configures browser authentication. An empty Token disables authentication;
// the composition root must permit this only on an explicitly loopback listener.
type Options struct {
	Token string
	// PublicOrigin is the canonical browser origin (scheme://host[:port]) when
	// a proxy changes the request's host or terminates TLS. The CLI validates it.
	PublicOrigin string
	// AllowOrigins lists further browser origins accepted for mutations, for
	// reaching the same server by another address (a LAN IP, say) while
	// PublicOrigin names the canonical one. Each must be an already-canonical
	// origin; the CLI validates and canonicalizes them. They widen the origin
	// check only: cookies are per host, so a request from another origin still
	// has to log in there, and the Host/DNS-rebinding posture is unchanged.
	AllowOrigins []string
	// ServerCwd is the default working directory new sessions offer — the user's
	// home directory from `pai serve` — and the UI prefills its working-directory
	// field with it. It is a convenience hint, not a sandbox.
	ServerCwd string
	// AcceptMail opens POST /api/mailbox. When false the endpoint does not exist,
	// so an installation without peers exposes no inbound surface.
	AcceptMail bool
	// MailboxToken is the bearer token the mailbox endpoint requires. Empty means
	// the endpoint is closed even if AcceptMail is set.
	MailboxToken string
	// Identity is the server's "user@host", shown in the sidebar so a browser tab
	// says which machine it is driving. The composition root supplies it (hostinfo
	// owns host probing); empty hides the line.
	Identity string
}

//go:embed index.html js/*.js css/*.css vendor/*.js
var assets embed.FS

// assetNames is the closed set of static files served, and doubles as the gzip
// precompute list. The browser UI is split by concern instead of shipped as one
// app.js and one style.css: a reader (human or agent) editing one card or one
// panel reads a few hundred lines, not the whole workspace. The files share one
// global scope and load in the order index.html names them, so there is no build
// step and no module loader; the numeric prefix is that order.
var assetNames = staticAssets("index.html", "js", "css", "vendor/marked.min.js", "vendor/purify.min.js")

// staticAssets lists the files to serve: each literal name, or every file in a
// named directory. A read error panics at startup rather than serving a page with
// a missing module, because a 404 on one script leaves the UI half-wired and
// silent.
func staticAssets(names ...string) []string {
	var out []string
	for _, name := range names {
		// A literal file: the page itself, or a pinned vendor bundle. Everything
		// else is a directory of modules to expand.
		if name == "index.html" || strings.HasPrefix(name, "vendor/") {
			out = append(out, name)
			continue
		}
		entries, err := fs.ReadDir(assets, name)
		if err != nil {
			panic("web: embedded assets: " + err.Error())
		}
		first := len(out)
		for _, entry := range entries {
			if !entry.IsDir() {
				out = append(out, name+"/"+entry.Name())
			}
		}
		// Sorted so gzip precompute and the listing are deterministic; the browser
		// order comes from index.html, which is written from the same numeric prefix.
		sort.Strings(out[first:])
	}
	return out
}

var assetSet = func() map[string]bool {
	set := make(map[string]bool, len(assetNames))
	for _, name := range assetNames {
		set[name] = true
	}
	return set
}()

// gzipOnce compresses every asset exactly once. They are embedded and never
// change, so per-request compression only burns CPU.
var (
	gzipOnce sync.Once
	gzipData map[string][]byte
)

func gzippedAssets() map[string][]byte {
	gzipOnce.Do(func() {
		gzipData = make(map[string][]byte, len(assetNames))
		for _, name := range assetNames {
			data, err := assets.ReadFile(name)
			if err != nil {
				continue
			}
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			_, _ = gz.Write(data)
			_ = gz.Close()
			gzipData[name] = buf.Bytes()
		}
	})
	return gzipData
}

const cookieName = "pai_session"
const sessionLifetime = 12 * time.Hour
const requestLimit = 64 << 10

// maxCardBytes bounds one replacement so a single surgical edit cannot approach
// the whole request budget; a card's original tool output can be far larger than
// anything worth pasting back in.
const maxCardBytes = 32 << 10

type handler struct {
	manager      *runner.Manager
	token        string
	acceptMail   bool
	mailboxToken string
	publicOrigin string
	allowed      []string
	serverCwd    string
	identity     string
	mu           sync.Mutex
	sessions     map[[32]byte]time.Time
}

// New returns a self-contained handler. It neither owns nor closes m. Configure
// listener security and server header/idle timeouts at the composition root.
func New(m *runner.Manager, options Options) http.Handler {
	return &handler{manager: m, token: options.Token, acceptMail: options.AcceptMail, mailboxToken: options.MailboxToken, publicOrigin: options.PublicOrigin, allowed: append([]string(nil), options.AllowOrigins...), serverCwd: options.ServerCwd, identity: options.Identity, sessions: make(map[[32]byte]time.Time)}
}

// acceptsGzip reports whether the client advertised gzip. Only static assets are
// compressed: API JSON is small, and SSE must stream unbuffered.
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		if strings.EqualFold(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]), "gzip") {
			return true
		}
	}
	return false
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(10 * time.Second))
	_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
	if r.URL.RawQuery != "" && (r.URL.Query().Has("token") || r.URL.Query().Has("access_token")) {
		fail(w, http.StatusBadRequest, "URL credentials are not accepted")
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		if r.Method != http.MethodGet {
			fail(w, 405, "method not allowed")
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" || isSessionPath(r.URL.Path) || isDashboardPath(r.URL.Path) {
			// A session or dashboard URL serves the same single-page shell as "/":
			// the app reads the route from the path and falls back cleanly when it
			// is unknown.
			name = "index.html"
		}
		if !assetSet[name] {
			fail(w, 404, "not found")
			return
		}
		data, err := assets.ReadFile(name)
		if err != nil {
			fail(w, 500, "asset unavailable")
			return
		}
		switch {
		case name == "index.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		case strings.HasSuffix(name, ".js"):
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		default:
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
		}
		w.Header().Add("Vary", "Accept-Encoding")
		if acceptsGzip(r) {
			// Assets are embedded in readable source form (hand-editable) and
			// compressed once; gzip gives the small transfer a minified asset
			// would, with no build step.
			if gz, ok := gzippedAssets()[name]; ok {
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write(gz)
				return
			}
		}
		_, _ = w.Write(data)
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		fail(w, 403, "cross-site request rejected")
		return
	}
	// The mailbox endpoint is a server-to-server surface, not a browser one; when
	// accept_mail is off it does not exist at all.
	if r.URL.Path == "/api/mailbox" && !h.acceptMail {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	// A non-browser client (pai conn) authenticates with a bearer token. It has no
	// browser Origin, and the same-origin gate exists for the cookie's CSRF surface,
	// which a bearer credential does not share.
	bearerAuthorized := h.validBearer(r)
	// A peer authenticates to the mailbox with its own dedicated token, so it
	// never holds the full serve credential. The serve bearer is not accepted
	// there: a dedicated mailbox token must be used (the CLI passes the serve
	// token only when the operator left mailbox_token unset).
	mailboxPath := r.URL.Path == "/api/mailbox"
	mailboxAuthorized := h.acceptMail && mailboxPath && h.validMailboxBearer(r)
	// The mailbox is a server-to-server surface only: a browser cookie (even a
	// same-origin one) must not reach it, so the dedicated peer token is the
	// sole credential here, checked before the same-origin gate.
	if mailboxPath && !mailboxAuthorized {
		fail(w, 403, "mailbox requires the peer mailbox token")
		return
	}
	credential := mailboxAuthorized || (bearerAuthorized && !mailboxPath)
	if r.Method != http.MethodGet && !credential && !h.sameOrigin(r) {
		fail(w, 403, "same-origin request required")
		return
	}
	if r.URL.Path == "/api/login" {
		if r.Method != http.MethodPost {
			fail(w, 405, "method not allowed")
			return
		}
		var body struct {
			Token string `json:"token"`
		}
		if !decode(w, r, &body) {
			return
		}
		got, want := sha256.Sum256([]byte(body.Token)), sha256.Sum256([]byte(h.token))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			fail(w, 401, "invalid token")
			return
		}
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			fail(w, 500, "credential generation failed")
			return
		}
		credential := hex.EncodeToString(b)
		key := sha256.Sum256([]byte(credential))
		now := time.Now()
		h.mu.Lock()
		for k, expires := range h.sessions {
			if !expires.After(now) {
				delete(h.sessions, k)
			}
		}
		if len(h.sessions) >= 128 {
			h.mu.Unlock()
			fail(w, 429, "too many browser sessions")
			return
		}
		h.sessions[key] = now.Add(sessionLifetime)
		h.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: credential, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: h.cookieSecure(r), MaxAge: int(sessionLifetime.Seconds())})
		respond(w, 200, map[string]bool{"ok": true})
		return
	}
	if !credential && !h.authenticated(r) {
		fail(w, 401, "login required")
		return
	}
	switch r.URL.Path {
	case "/api/mailbox":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			From  string `json:"from"`
			To    string `json:"to"`
			Text  string `json:"text"`
			Trace string `json:"trace"`
			Hops  int    `json:"hops"`
		}
		if !decode(w, r, &body) {
			return
		}
		sent, err := h.manager.InboundRemoteMail(body.From, body.To, body.Text, core.MailMeta{Trace: body.Trace, Hops: body.Hops})
		if err != nil {
			switch {
			case errors.Is(err, runner.ErrRemoteNoTarget):
				fail(w, 404, err.Error())
			case errors.Is(err, runner.ErrRemoteClosed):
				fail(w, 403, err.Error())
			case errors.Is(err, runner.ErrRemoteTooBusy):
				fail(w, 429, err.Error())
			default:
				fail(w, 400, err.Error())
			}
			return
		}
		respond(w, 200, map[string]any{"ok": true, "delivered": sent})
	case "/api/remote-peers":
		switch r.Method {
		case http.MethodGet:
			respond(w, 200, map[string]any{"available": h.manager.RemotePeers(), "selected": h.manager.RemotePeerSelection(r.URL.Query().Get("name"))})
		case http.MethodPost:
			var body struct {
				Name  string   `json:"name"`
				Peers []string `json:"peers"`
			}
			if !decode(w, r, &body) {
				return
			}
			if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
				fail(w, 400, "session name must contain 1–256 bytes")
				return
			}
			if err := h.manager.SetRemotePeers(body.Name, body.Peers); err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, map[string]any{"ok": true, "selected": h.manager.RemotePeerSelection(body.Name)})
		default:
			w.Header().Set("Allow", "GET, POST")
			fail(w, 405, "method not allowed")
		}
	case "/api/accepts-mail":
		switch r.Method {
		case http.MethodGet:
			respond(w, 200, map[string]bool{"accepts_mail": h.manager.AcceptsMail(r.URL.Query().Get("name"))})
		case http.MethodPost:
			var body struct {
				Name        string `json:"name"`
				AcceptsMail bool   `json:"accepts_mail"`
			}
			if !decode(w, r, &body) {
				return
			}
			if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
				fail(w, 400, "session name must contain 1–256 bytes")
				return
			}
			if err := h.manager.SetAcceptsMail(body.Name, body.AcceptsMail); err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, map[string]bool{"ok": true})
		default:
			w.Header().Set("Allow", "GET, POST")
			fail(w, 405, "method not allowed")
		}
	case "/api/info":
		if !method(w, r, http.MethodGet) {
			return
		}
		// Bootstrap metadata for the page: where the UI connects, and which build
		// is answering. The version comes from the binary, so a page served by an
		// upgraded process shows the new one on the next load.
		respond(w, 200, map[string]any{"identity": h.identity, "version": core.Version, "remote_host": h.manager.RemoteHost(), "remote_peers": h.manager.RemotePeers()})
	case "/api/models":
		if !method(w, r, http.MethodGet) {
			return
		}
		models, defaultModel, err := h.manager.Models()
		if err != nil {
			managerError(w, err)
			return
		}
		if models == nil {
			models = []string{}
		}
		respond(w, 200, map[string]any{"models": models, "default_model": defaultModel})
	case "/api/model":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		if err := h.manager.SetModel(body.Name, body.Model); err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case "/api/working-dir":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name       string `json:"name"`
			WorkingDir string `json:"working_dir"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		if err := h.manager.SetWorkingDir(body.Name, body.WorkingDir); err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case "/api/role":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name string `json:"name"`
			Role string `json:"role"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		if strings.TrimSpace(body.Role) == "" {
			fail(w, 400, "role is required")
			return
		}
		if err := h.manager.SetRole(body.Name, body.Role); err != nil {
			managerError(w, err)
			return
		}
		respond(w, http.StatusAccepted, map[string]bool{"ok": true})
	case "/api/rename":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name    string `json:"name"`
			NewName string `json:"new_name"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || strings.TrimSpace(body.NewName) == "" || len(body.NewName) > 256 {
			fail(w, 400, "session names must contain 1–256 bytes")
			return
		}
		if err := h.manager.Rename(body.Name, body.NewName); err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, map[string]string{"name": body.NewName})
	case "/api/star":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name    string `json:"name"`
			Starred bool   `json:"starred"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		if err := h.manager.SetStarred(body.Name, body.Starred); err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case "/api/reasoning":
		switch r.Method {
		case http.MethodGet:
			effort, err := h.manager.Reasoning(r.URL.Query().Get("name"))
			if err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, map[string]any{"reasoning": effort, "options": []string{"none", "low", "medium", "high"}})
		case http.MethodPost:
			var body struct {
				Name      string `json:"name"`
				Reasoning string `json:"reasoning"`
			}
			if !decode(w, r, &body) {
				return
			}
			if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
				fail(w, 400, "session name must contain 1–256 bytes")
				return
			}
			if err := h.manager.SetReasoning(body.Name, body.Reasoning); err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, map[string]bool{"ok": true})
		default:
			w.Header().Set("Allow", "GET, POST")
			fail(w, 405, "method not allowed")
		}
	case "/api/compact-after":
		// The compaction threshold is a property of the session, because the model
		// is: one session on a 200k model and another on a 32k model share a host,
		// not a window. GET reports the effective value and whether it is the
		// session's own; POST sets it (0 disables automatic compaction).
		switch r.Method {
		case http.MethodGet:
			name := r.URL.Query().Get("name")
			tokens, err := h.manager.CompactAfter(name)
			if err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, map[string]any{"compact_after": tokens, "overridden": h.manager.HasCompactAfter(name)})
		case http.MethodPost:
			var body struct {
				Name         string `json:"name"`
				CompactAfter int    `json:"compact_after"`
			}
			if !decode(w, r, &body) {
				return
			}
			if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
				fail(w, 400, "session name must contain 1–256 bytes")
				return
			}
			if err := h.manager.SetCompactAfter(body.Name, body.CompactAfter); err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, map[string]bool{"ok": true})
		default:
			w.Header().Set("Allow", "GET, POST")
			fail(w, 405, "method not allowed")
		}
	case "/api/roles":
		if !method(w, r, http.MethodGet) {
			return
		}
		roles, defaultRole, err := h.manager.Roles()
		if err != nil {
			managerError(w, err)
			return
		}
		if roles == nil {
			roles = []string{}
		}
		respond(w, 200, map[string]any{"roles": roles, "default_role": defaultRole})
	case "/api/sessions":
		if !method(w, r, http.MethodGet) {
			return
		}
		offset, limit, ok := pagination(w, r)
		if !ok {
			return
		}
		mode := r.URL.Query().Get("mode")
		if mode != "" && mode != runner.ModeChat && mode != runner.ModeService {
			fail(w, 400, "mode must be chat or service")
			return
		}
		list, err := h.manager.List()
		if err != nil {
			managerError(w, err)
			return
		}
		// Filter before paginating: the sidebar shows one mode at a time, and a
		// client-side filter over a page cannot count the other mode correctly.
		if mode != "" {
			filtered := make([]runner.Meta, 0, len(list))
			for _, meta := range list {
				m := meta.Mode
				if m == "" {
					m = runner.ModeChat
				}
				if m == mode {
					filtered = append(filtered, meta)
				}
			}
			list = filtered
		}
		total := len(list)
		if offset > total {
			offset = total
		}
		end := offset + limit
		if end > total {
			end = total
		}
		respond(w, 200, map[string]any{"sessions": list[offset:end], "total": total, "default_cwd": h.serverCwd})
	case "/api/history":
		if !method(w, r, http.MethodGet) {
			return
		}
		offset, limit, ok := pagination(w, r)
		if !ok {
			return
		}
		history, err := h.manager.History(r.URL.Query().Get("name"), offset, limit)
		if err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, history)
	case "/api/context":
		switch r.Method {
		case http.MethodGet:
			offset, limit, ok := pagination(w, r)
			if !ok {
				return
			}
			view, err := h.manager.Context(r.URL.Query().Get("name"), offset, limit)
			if err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, view)
		case http.MethodPost:
			var body struct {
				Name    string `json:"name"`
				Seq     int    `json:"seq"`
				Action  string `json:"action"`
				Content string `json:"content"`
			}
			if !decode(w, r, &body) {
				return
			}
			if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
				fail(w, 400, "session name must contain 1–256 bytes")
				return
			}
			if body.Seq < 1 {
				fail(w, 400, "turn sequence must be positive")
				return
			}
			// reset is a request verb, not a stored action: it clears the surgery
			// and lets the stored text through again.
			var err error
			switch body.Action {
			case core.OverrideReplace:
				if len(body.Content) > maxCardBytes {
					fail(w, 413, "replacement text is too large")
					return
				}
				err = h.manager.SetOverride(body.Name, body.Seq, core.OverrideReplace, body.Content)
			case core.OverrideDrop:
				err = h.manager.SetOverride(body.Name, body.Seq, core.OverrideDrop, "")
			case "essential":
				err = h.manager.SetEssential(body.Name, body.Seq, true)
			case "unessential":
				err = h.manager.SetEssential(body.Name, body.Seq, false)
			case "reset":
				err = h.manager.DeleteOverride(body.Name, body.Seq)
			default:
				fail(w, 400, "action must be replace, drop, essential, unessential, or reset")
				return
			}
			if err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, map[string]bool{"ok": true})
		default:
			w.Header().Set("Allow", "GET, POST")
			fail(w, 405, "method not allowed")
		}
	case "/api/snapshot":
		if !method(w, r, http.MethodGet) {
			return
		}
		snapshot, err := h.manager.Snapshot(r.URL.Query().Get("name"))
		if err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, snapshot)
	case "/api/group":
		switch r.Method {
		case http.MethodGet:
			name := r.URL.Query().Get("name")
			if name == "" {
				groups, err := h.manager.Groups()
				if err != nil {
					managerError(w, err)
					return
				}
				respond(w, 200, map[string]any{"groups": groups})
				return
			}
			view, err := h.manager.GroupView(name)
			if err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, view)
		case http.MethodPost:
			var body struct {
				Action     string   `json:"action"`
				Name       string   `json:"name"`
				Goal       string   `json:"goal"`
				Lead       string   `json:"lead"`
				Members    []string `json:"members"`
				MaxMembers int      `json:"max_members"`
				Session    string   `json:"session"`
				Intro      string   `json:"intro"`
			}
			if !decode(w, r, &body) {
				return
			}
			if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
				fail(w, 400, "group name must contain 1–256 bytes")
				return
			}
			switch body.Action {
			case "create":
				view, err := h.manager.CreateGroup(body.Name, body.Goal, body.Lead, body.Members, body.MaxMembers)
				if err != nil {
					managerError(w, err)
					return
				}
				respond(w, 201, view)
			case "add", "remove", "intro", "lead":
				if strings.TrimSpace(body.Session) == "" {
					fail(w, 400, "session is required")
					return
				}
				var view runner.GroupView
				var err error
				switch body.Action {
				case "add":
					view, err = h.manager.AddGroupMember(body.Name, body.Session)
				case "remove":
					view, err = h.manager.RemoveGroupMember(body.Name, body.Session)
				case "lead":
					view, err = h.manager.SetGroupLead(body.Name, body.Session)
				default:
					// Bound before the manager so a 400 names the limit, not the store.
					intro, invalid := config.NormalizeMemberIntro(body.Intro)
					if invalid != nil {
						fail(w, 400, invalid.Error())
						return
					}
					view, err = h.manager.SetGroupMemberIntro(body.Name, body.Session, intro)
				}
				if err != nil {
					managerError(w, err)
					return
				}
				respond(w, 200, view)
			case "start", "stop":
				changed, failed := 0, map[string]string(nil)
				var err error
				if body.Action == "start" {
					changed, failed, err = h.manager.StartGroup(body.Name)
				} else {
					changed, failed, err = h.manager.StopGroup(body.Name)
				}
				if err != nil {
					managerError(w, err)
					return
				}
				respond(w, 200, map[string]any{"changed": changed, "failed": failed})
			case "delete":
				if err := h.manager.DeleteGroup(body.Name); err != nil {
					managerError(w, err)
					return
				}
				respond(w, 200, map[string]bool{"ok": true})
			default:
				fail(w, 400, "action must be create, add, remove, intro, lead, start, stop, or delete")
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			fail(w, 405, "method not allowed")
		}
	case "/api/group/activity":
		if !method(w, r, http.MethodGet) {
			return
		}
		// A wider window than the group view carries. The panel asks for it only
		// when the reader clicks "more", so a refresh stays one small read.
		name := r.URL.Query().Get("name")
		if strings.TrimSpace(name) == "" {
			fail(w, 400, "name is required")
			return
		}
		limit := 0
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil {
				limit = n
			}
		}
		activity, err := h.manager.GroupActivity(name, limit)
		if err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, map[string]any{"activity": activity})
	case "/api/service":
		switch r.Method {
		case http.MethodGet:
			// The read side of `pai service show`: the CLI needs the store lock, so a
			// running server is the only way to inspect a resident session.
			view, err := h.manager.ServiceView(r.URL.Query().Get("name"))
			if err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, view)
		case http.MethodPost:
			var body struct {
				Name            string   `json:"name"`
				Manifest        string   `json:"manifest"`
				ApproveCommands bool     `json:"approve_commands"`
				Model           string   `json:"model"`
				Reasoning       string   `json:"reasoning"`
				RemotePeers     []string `json:"remote_peers"`
			}
			if !decode(w, r, &body) {
				return
			}
			if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
				fail(w, 400, "service name must contain 1–256 bytes")
				return
			}
			if strings.TrimSpace(body.Manifest) == "" {
				fail(w, 400, "manifest is required")
				return
			}
			view, err := h.manager.CreateService(body.Name, body.Manifest, body.ApproveCommands)
			if err != nil {
				managerError(w, err)
				return
			}
			// Service settings are session metadata, not manifest fields. Apply them
			// after creation and roll back the new service if either is rejected, so
			// 201 always means the requested settings were accepted.
			if err := applyCreateSettings(h.manager, view.Name, body.Model, body.Reasoning); err != nil {
				_ = h.manager.Delete(view.Name)
				fail(w, 400, err.Error())
				return
			}
			if len(body.RemotePeers) > 0 {
				if err := h.manager.SetRemotePeers(view.Name, body.RemotePeers); err != nil {
					_ = h.manager.Delete(view.Name)
					fail(w, 400, err.Error())
					return
				}
			}
			respond(w, 201, view)
		default:
			w.Header().Set("Allow", "GET, POST")
			fail(w, 405, "method not allowed")
		}
	case "/api/service/normalize":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Manifest string `json:"manifest"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Manifest) == "" {
			fail(w, 400, "manifest is required")
			return
		}
		// The editor normalizes raw TOML into form state, so a draft that is not
		// saveable yet (no goal, say) still round-trips; the write paths validate.
		manifest, err := config.ParseServiceDraft([]byte(body.Manifest))
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		tomlText, err := config.RenderServiceManifestTOML(manifest)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		// Read-only: the form uses this to round-trip raw TOML without writing
		// to a service. The write paths still parse the same manifest again.
		respond(w, 200, map[string]string{"spec": manifest.JSON, "manifest_toml": tomlText})
	case "/api/service/edit":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name            string `json:"name"`
			Manifest        string `json:"manifest"`
			ApproveCommands bool   `json:"approve_commands"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "service name must contain 1–256 bytes")
			return
		}
		if strings.TrimSpace(body.Manifest) == "" {
			fail(w, 400, "manifest is required")
			return
		}
		view, err := h.manager.EditService(body.Name, body.Manifest, body.ApproveCommands)
		if err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, view)
	case "/api/service/demote":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "service name must contain 1–256 bytes")
			return
		}
		if err := h.manager.DemoteService(body.Name); err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case "/api/service/stop", "/api/service/start":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "service name must contain 1–256 bytes")
			return
		}
		var err error
		if strings.HasSuffix(r.URL.Path, "/stop") {
			err = h.manager.StopService(body.Name)
		} else {
			err = h.manager.StartService(body.Name)
		}
		if err != nil {
			managerError(w, err)
			return
		}
		view, err := h.manager.ServiceView(body.Name)
		if err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, view)
	case "/api/events":
		if !method(w, r, http.MethodGet) {
			return
		}
		h.events(w, r)
	case "/api/diagnostics":
		if !method(w, r, http.MethodGet) {
			return
		}
		h.diagnostics(w, r)
	case "/api/stream":
		if !method(w, r, http.MethodGet) {
			return
		}
		h.stream(w, r)
	case "/api/create":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name        string   `json:"name"`
			WorkingDir  string   `json:"working_dir"`
			Role        string   `json:"role"`
			Model       string   `json:"model"`
			Reasoning   string   `json:"reasoning"`
			RemotePeers []string `json:"remote_peers"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		meta, err := h.manager.CreateWithRole(body.Name, body.WorkingDir, body.Role)
		if err != nil {
			managerError(w, err)
			return
		}
		// Settings are applied to the saved session after creation. A rejected
		// model or effort rolls the fresh session back, so 201 always means the
		// requested settings were accepted; nothing has been written to it yet,
		// so there is no history to lose.
		if err := applyCreateSettings(h.manager, meta.Name, body.Model, body.Reasoning); err != nil {
			_ = h.manager.Delete(meta.Name)
			fail(w, 400, err.Error())
			return
		}
		if len(body.RemotePeers) > 0 {
			if err := h.manager.SetRemotePeers(meta.Name, body.RemotePeers); err != nil {
				_ = h.manager.Delete(meta.Name)
				fail(w, 400, err.Error())
				return
			}
		}
		respond(w, http.StatusCreated, meta)
	case "/api/delete":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		if err := h.manager.Delete(body.Name); err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case "/api/rewind":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name   string `json:"name"`
			Keep   int    `json:"keep"`
			Backup *bool  `json:"backup"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		if body.Keep < 0 {
			fail(w, 400, "keep must be non-negative")
			return
		}
		if err := h.manager.Rewind(body.Name, body.Keep, body.Backup); err != nil {
			managerError(w, err)
			return
		}
		respond(w, http.StatusAccepted, map[string]bool{"ok": true})
	case "/api/retry":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name   string `json:"name"`
			Seq    int    `json:"seq"`
			Backup *bool  `json:"backup"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		if body.Seq < 0 {
			fail(w, 400, "seq must be non-negative")
			return
		}
		if err := h.manager.Retry(body.Name, body.Seq, body.Backup); err != nil {
			managerError(w, err)
			return
		}
		respond(w, http.StatusAccepted, map[string]bool{"ok": true})
	case "/api/trust-cmd":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name string `json:"name"`
			Cmd  string `json:"cmd"`
			On   bool   `json:"on"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		if err := h.manager.SetCommandTrust(body.Name, body.Cmd, body.On); err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, map[string]any{"ok": true, "trusted_cmds": h.manager.CommandTrust(body.Name)})
	case "/api/trust-all":
		switch r.Method {
		case http.MethodGet:
			respond(w, 200, map[string]bool{"trust_all": h.manager.TrustAll(r.URL.Query().Get("name"))})
		case http.MethodPost:
			var body struct {
				Name     string `json:"name"`
				TrustAll bool   `json:"trust_all"`
			}
			if !decode(w, r, &body) {
				return
			}
			if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
				fail(w, 400, "session name must contain 1–256 bytes")
				return
			}
			if err := h.manager.SetTrustAll(body.Name, body.TrustAll); err != nil {
				managerError(w, err)
				return
			}
			respond(w, 200, map[string]bool{"ok": true})
		default:
			w.Header().Set("Allow", "GET, POST")
			fail(w, 405, "method not allowed")
		}
	case "/api/queue/update", "/api/queue/delete":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name string `json:"name"`
			ID   int64  `json:"id"`
			Text string `json:"text"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		var err error
		if r.URL.Path == "/api/queue/update" {
			err = h.manager.UpdateQueued(body.Name, body.ID, body.Text)
		} else {
			err = h.manager.DeleteQueued(body.Name, body.ID)
		}
		if err != nil {
			managerError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case "/api/send", "/api/steer", "/api/cancel", "/api/reply":
		if !method(w, r, http.MethodPost) {
			return
		}
		var body struct {
			Name       string `json:"name"`
			WorkingDir string `json:"working_dir"`
			Text       string `json:"text"`
			PromptID   string `json:"prompt_id"`
			Choice     string `json:"choice"`
		}
		if !decode(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Name) == "" || len(body.Name) > 256 {
			fail(w, 400, "session name must contain 1–256 bytes")
			return
		}
		var err error
		switch r.URL.Path {
		case "/api/send":
			err = h.manager.SendWithWorkspace(body.Name, body.Text, body.WorkingDir)
		case "/api/steer":
			err = h.manager.Steer(body.Name, body.Text)
		case "/api/cancel":
			err = h.manager.Cancel(body.Name)
		case "/api/reply":
			choice, ok := trustChoice(body.Choice)
			if !ok {
				fail(w, 400, "invalid trust choice")
				return
			}
			err = h.manager.Reply(body.Name, body.PromptID, body.Text, choice)
		}
		if err != nil {
			managerError(w, err)
			return
		}
		respond(w, 202, map[string]bool{"ok": true})
	default:
		fail(w, 404, "not found")
	}
}

func parseOrigin(value string) (*url.URL, bool) {
	origin, err := url.Parse(value)
	return origin, err == nil && (origin.Scheme == "http" || origin.Scheme == "https") && origin.Host != "" && origin.User == nil && origin.Path == "" && origin.Opaque == "" && !origin.ForceQuery && origin.RawQuery == "" && !strings.Contains(value, "#")
}

// isSessionPath reports whether path is a session URL (/session/<name>). The
// segment is never used to read a file — it only has to stay one segment deep —
// so the name itself is left to the app, which knows when a session is unknown.
func isSessionPath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/session/")
	return ok && rest != "" && !strings.Contains(rest, "/")
}

// isDashboardPath matches the empty workspace: "/dashboard" shows chat sessions,
// "/dashboard/service" the resident ones. Both serve the same shell.
func isDashboardPath(path string) bool {
	path = strings.TrimSuffix(path, "/")
	return path == "/dashboard" || path == "/dashboard/service"
}

// sameOrigin reports whether a mutating request came from an origin this handler
// accepts: PublicOrigin when configured (never derived from request headers, so
// a rewritten Host or an invalid value cannot widen it), otherwise the host the
// request actually used, plus any explicitly allowed extra origins.
func (h *handler) sameOrigin(r *http.Request) bool {
	origin, valid := parseOrigin(r.Header.Get("Origin"))
	if !valid {
		return false
	}
	for _, allowed := range h.allowed {
		if accepted, valid := parseOrigin(allowed); valid && origin.Scheme == accepted.Scheme && strings.EqualFold(origin.Host, accepted.Host) {
			return true
		}
	}
	scheme, host := "http", r.Host
	if r.TLS != nil {
		scheme = "https"
	}
	if h.publicOrigin != "" {
		public, valid := parseOrigin(h.publicOrigin)
		// Invalid explicit configuration must never fall back to request headers.
		if !valid {
			return false
		}
		scheme, host = public.Scheme, public.Host
	}
	return origin.Scheme == scheme && strings.EqualFold(origin.Host, host)
}

// cookieSecure reports whether the browser may be given the login cookie as
// Secure. It must match the scheme the browser is actually using: a browser
// refuses a Secure cookie delivered over plain HTTP, so a session opened through a
// plain-HTTP allow-origin would log in successfully and then bounce straight back
// to the login form on the next request.
//
// The request's Origin is what names that scheme. By the time a mutation reaches
// here it has already been checked against the configured origins, so it is the
// browser's own scheme — including when a proxy terminated TLS and r.TLS is nil —
// and a forged Origin cannot relax it, because an origin only passes the gate if
// it was configured with that scheme.
func (h *handler) cookieSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if origin, valid := parseOrigin(r.Header.Get("Origin")); valid {
		return origin.Scheme == "https"
	}
	// No usable Origin: unreachable for a mutation, which always carries one, so
	// this only guards a direct call. Fall back to the canonical origin's scheme.
	return strings.HasPrefix(h.publicOrigin, "https://")
}

// validBearer reports whether the request carries the server's token as a bearer
// credential. A non-browser client (pai conn) uses it instead of the login cookie,
// so it never has to hold or forge an Origin header.
func (h *handler) validBearer(r *http.Request) bool {
	return h.validBearerToken(r, h.token)
}

// validMailboxBearer checks the dedicated mailbox token. A mailbox with no
// token of its own accepts nothing over the network rather than falling back to
// the serve token here (the CLI passes the serve token in only when the
// operator left mailbox_token unset).
func (h *handler) validMailboxBearer(r *http.Request) bool {
	return h.validBearerToken(r, h.mailboxToken)
}

func (h *handler) validBearerToken(r *http.Request, want string) bool {
	if want == "" {
		return false
	}
	const prefix = "Bearer "
	value := r.Header.Get("Authorization")
	if len(value) <= len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
		return false
	}
	got := strings.TrimSpace(value[len(prefix):])
	if got == "" {
		return false
	}
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func (h *handler) authenticated(r *http.Request) bool {
	if h.token == "" {
		return true
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	key := sha256.Sum256([]byte(cookie.Value))
	h.mu.Lock()
	defer h.mu.Unlock()
	expires, ok := h.sessions[key]
	if ok && !expires.After(time.Now()) {
		delete(h.sessions, key)
		return false
	}
	return ok
}
func method(w http.ResponseWriter, r *http.Request, want string) bool {
	if r.Method != want {
		w.Header().Set("Allow", want)
		fail(w, 405, "method not allowed")
		return false
	}
	return true
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/json" {
		fail(w, 415, "application/json required")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, requestLimit)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		var extra any
		if dec.Decode(&extra) != io.EOF {
			err = errors.New("multiple JSON values")
		}
	}
	if err != nil {
		var limit *http.MaxBytesError
		status := 400
		if errors.As(err, &limit) {
			status = 413
		}
		fail(w, status, "invalid or oversized JSON body")
		return false
	}
	return true
}
func pagination(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	offset, limit := 0, 100
	for key, dest := range map[string]*int{"offset": &offset, "limit": &limit} {
		if text := r.URL.Query().Get(key); text != "" {
			n, err := strconv.Atoi(text)
			if err != nil || n < 0 || n > 1000000 {
				fail(w, 400, "invalid pagination")
				return 0, 0, false
			}
			*dest = n
		}
	}
	if limit < 1 || limit > 200 {
		fail(w, 400, "limit must be 1–200")
		return 0, 0, false
	}
	return offset, limit, true
}

// trustChoice maps the reply's choice field onto a core.TrustChoice. An empty
// value is the safe default (deny), so a client that omits it never approves a
// command by accident.
func trustChoice(s string) (core.TrustChoice, bool) {
	switch s {
	case "", "deny":
		return core.TrustDeny, true
	case "once":
		return core.TrustOnce, true
	case "session":
		return core.TrustSession, true
	case "always":
		return core.TrustPersist, true
	}
	return core.TrustDeny, false
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, message string) {
	respond(w, status, map[string]string{"error": message})
}

// applyCreateSettings gives a newly saved session the model and reasoning the
// reader chose at creation. Both are optional: an empty value keeps the
// provider/model and `[app] reasoning` defaults.
func applyCreateSettings(m *runner.Manager, name, model, reasoning string) error {
	if model = strings.TrimSpace(model); model != "" {
		if err := m.SetModel(name, model); err != nil {
			return fmt.Errorf("model: %w", err)
		}
	}
	if reasoning = strings.TrimSpace(reasoning); reasoning != "" {
		if err := m.SetReasoning(name, reasoning); err != nil {
			return fmt.Errorf("reasoning: %w", err)
		}
	}
	return nil
}
func managerError(w http.ResponseWriter, err error) {
	status := 400
	switch {
	case errors.Is(err, runner.ErrNotFound):
		status = 404
	case errors.Is(err, runner.ErrPrompt), errors.Is(err, runner.ErrBusy):
		status = 409
	case errors.Is(err, runner.ErrStopped):
		status = 409
	case errors.Is(err, runner.ErrCapacity), errors.Is(err, runner.ErrQueueFull):
		status = 429
	case errors.Is(err, runner.ErrClosed):
		status = 503
	}
	fail(w, status, err.Error())
}
func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	events, unsubscribe, err := h.manager.Subscribe(r.URL.Query().Get("name"))
	if err != nil {
		managerError(w, err)
		return
	}
	defer unsubscribe()
	streamSSE(w, r, events)
}

// diagnostics streams host-side facts (probe verdicts, scheduler decisions,
// model usage) to the Logs tab. It is the browser counterpart of
// `pai serve --debug-log`; unlike events there is no replay, because the pane
// accumulates while the page is open and the CLI also starts at its own launch.
func (h *handler) diagnostics(w http.ResponseWriter, r *http.Request) {
	diagnostics, unsubscribe, err := h.manager.SubscribeDiagnostics()
	if err != nil {
		managerError(w, err)
		return
	}
	defer unsubscribe()
	streamSSE(w, r, diagnostics)
}

// streamFrame is one frame on the browser's combined stream: a session event or
// a host diagnostic, tagged so one connection can carry both without the client
// guessing from the payload's fields.
type streamFrame struct {
	Kind       string             `json:"kind"`
	Event      *runner.Event      `json:"event,omitempty"`
	Diagnostic *runner.Diagnostic `json:"diagnostic,omitempty"`
}

// stream is the page's one long-lived connection: the open session's events
// (when a worker for name exists) and the host diagnostics together. It used to
// be two EventSource streams per page, and browsers cap an origin at six
// HTTP/1.1 connections, so a few tabs saturated the pool and every other request
// queued until the client timed out. A settings change retires a worker and the
// next send starts another, so the connection stays open and subscribes to the
// named worker again instead of dropping the diagnostics with it.
func (h *handler) stream(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	diagnostics, unsubscribeDiagnostics, err := h.manager.SubscribeDiagnostics()
	if err != nil {
		managerError(w, err)
		return
	}
	defer unsubscribeDiagnostics()

	var (
		events        <-chan runner.Event
		unsubscribe   func()
		resubscribeAt <-chan time.Time
	)
	stopEvents := func() {
		if unsubscribe != nil {
			unsubscribe()
			unsubscribe = nil
		}
		events = nil
	}
	defer stopEvents()
	trySubscribe := func() {
		if name == "" || events != nil {
			return
		}
		ch, unsub, err := h.manager.Subscribe(name)
		if err != nil {
			// No live worker yet, or the last one retired: keep the
			// diagnostics flowing and look for a worker shortly.
			resubscribeAt = time.After(500 * time.Millisecond)
			return
		}
		events, unsubscribe, resubscribeAt = ch, unsub, nil
	}
	trySubscribe()

	sink := openSSE(w, r)
	ticker := time.NewTicker(sseHeartbeat)
	defer ticker.Stop()
	// Expiring connections bound credential lifetime; reconnect gets a fresh snapshot.
	lifetime := time.NewTimer(sseLifetime)
	defer lifetime.Stop()
	for {
		var frame string
		select {
		case <-r.Context().Done():
			return
		case <-lifetime.C:
			return
		case <-ticker.C:
			frame = ": heartbeat\n\n"
		case <-resubscribeAt:
			resubscribeAt = nil
			trySubscribe()
			continue
		case event, ok := <-events:
			if !ok {
				// The worker retired: stay connected for diagnostics and pick up
				// the next worker after the reconnect.
				stopEvents()
				trySubscribe()
				continue
			}
			data, err := json.Marshal(streamFrame{Kind: "event", Event: &event})
			if err != nil {
				return
			}
			frame = "data: " + string(data) + "\n\n"
		case diagnostic, ok := <-diagnostics:
			if !ok {
				return
			}
			data, err := json.Marshal(streamFrame{Kind: "diagnostic", Diagnostic: &diagnostic})
			if err != nil {
				return
			}
			frame = "data: " + string(data) + "\n\n"
		}
		if !sink.write(frame) {
			return
		}
	}
}

// Event streams share one transport: the heartbeat, credential lifetime, and
// per-frame write deadline must not drift between /api/events, /api/diagnostics
// and the combined /api/stream.
const (
	sseHeartbeat = 10 * time.Second
	// Expiring connections bound credential lifetime; reconnect gets a fresh snapshot.
	sseLifetime = 30 * time.Minute
)

// sseSink owns the event-stream response envelope: headers, the read deadline
// clearing, and the per-frame write deadline and flush.
type sseSink struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func openSSE(w http.ResponseWriter, r *http.Request) *sseSink {
	rc := http.NewResponseController(w)
	// ServeHTTP arms a request read deadline. A streaming response never reads
	// again, and the expired deadline tears the connection down — which is why an
	// event stream used to end every ten seconds. The write path re-arms its own
	// deadline per frame, so clearing the read side is safe here.
	_ = rc.SetReadDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	// Send the headers now so an idle stream (no session events yet, no
	// diagnostic yet) still opens on the client instead of waiting for its
	// first frame or heartbeat.
	_ = rc.Flush()
	return &sseSink{w: w, rc: rc}
}

// write sends one frame under its own deadline; false means the client is gone.
func (s *sseSink) write(frame string) bool {
	if s.rc.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil {
		return false
	}
	if _, err := io.WriteString(s.w, frame); err != nil {
		return false
	}
	return s.rc.Flush() == nil
}

// streamSSE copies a typed channel to an event-stream response until the client
// leaves, the credential's lifetime ends, or the channel closes. Session events
// and host diagnostics share these transport rules, so the heartbeat, deadline,
// and flush behaviour cannot drift between them.
func streamSSE[T any](w http.ResponseWriter, r *http.Request, values <-chan T) {
	sink := openSSE(w, r)
	ticker := time.NewTicker(sseHeartbeat)
	defer ticker.Stop()
	lifetime := time.NewTimer(sseLifetime)
	defer lifetime.Stop()
	for {
		var frame string
		select {
		case <-r.Context().Done():
			return
		case <-lifetime.C:
			return
		case <-ticker.C:
			frame = ": heartbeat\n\n"
		case value, ok := <-values:
			if !ok {
				return
			}
			data, err := json.Marshal(value)
			if err != nil {
				return
			}
			frame = "data: " + string(data) + "\n\n"
		}
		if !sink.write(frame) {
			return
		}
	}
}
