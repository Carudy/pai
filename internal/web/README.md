# Web adapter integration contract

## Module overview

`web` adapts `runner.Manager` to HTTP/SSE and serves the embedded browser UI.
`New` and `Options` are the handler entry points; the composition root owns the
listener, backend, and shutdown. Authentication and origin checks stay in this
adapter, not the agent loop. See the [module map](../organization.md).
Validation commands and the detailed security/API contract remain below.

## Integration contract

```go
handler := web.New(manager, web.Options{Token: token, PublicOrigin: publicOrigin})
server := &http.Server{
    Handler: handler,
    ReadHeaderTimeout: 5 * time.Second,
    IdleTimeout: 60 * time.Second,
    MaxHeaderBytes: 16 << 10,
}
```

Exact exported API:

```go
type Options struct {
    Token string
    PublicOrigin string
    AllowOrigins []string
    ServerCwd string
    Identity string
}
func New(m *runner.Manager, options Options) http.Handler
```

`m` must be non-nil. New does not start a listener, change cwd, access config,
create a manager, or close it. The composition root owns server shutdown and
manager shutdown. Only standard library dependencies are added by this adapter.
`ServerCwd` is the default working directory new sessions offer (the user's home
directory from `pai serve`); `Identity` is
the `user@host` the sidebar displays (`GET /api/info`), supplied by the
composition root because only `hostinfo` probes the host. Both are display
metadata: a client must not treat them as authorization.

**CLI requirements:** reject an empty token for any non-loopback bind (including
wildcard binds). An empty token intentionally disables authentication and is
only suitable for a listener explicitly bound to loopback. Never pass a token
in a URL, log it, or embed it in the page. Remote use requires TLS or a trusted
TLS terminator. `PublicOrigin` optionally specifies the explicit canonical
browser origin, e.g. `https://pai.example` or `https://pai.example:8443`. The CLI
must validate it as an HTTP(S) origin with a host and optional port, no userinfo,
path (including trailing slash), query, or fragment. Empty means derive the
expected origin from `r.Host` and `r.TLS`. Nonempty means compare against that
configured origin exclusively, even if a proxy rewrites the host or terminates
TLS; malformed explicit values fail closed for mutations rather than falling
back to request metadata. `AllowOrigins` optionally lists further already-canonical
origins accepted for mutations, so one server can answer on a second address (a
LAN IP, say) while `PublicOrigin` stays canonical; each is matched on scheme and
host exactly, they widen only the origin gate (another origin still has to
authenticate there, since cookies are per host), and they are not a Host
allowlist. `New` retains its handler-only return type, with no
validation error return or panic. Cookie Secure follows the scheme the browser
actually used — `r.TLS` nonnil, else the accepted request Origin's scheme — so a
plain-HTTP allow-origin is given a non-Secure cookie. A Secure cookie sent over
plain HTTP is dropped by the browser, which would make such a login succeed and
then 401 on the next request. Neither Origin checks nor cookie security trust
`Forwarded` or any `X-Forwarded-*` headers. Host must be validated against the configured public
host/listener by the composition root if DNS rebinding is a concern, especially
in unauthenticated loopback mode. Origin validation is not a Host allowlist.
Each session uses its saved workspace; `/api/working-dir` changes it only while
idle, without changing process cwd. Workspaces are not sandboxes. Run only for
trusted users: authenticated clients can invoke agent tools with the process's rights.

Set header/idle timeouts and a header size limit on the server. The handler sets
10-second body read and 15-second response write deadlines, caps JSON requests
at 64 KiB, session names at 256 bytes, and page sizes at 200. Backend methods
must return promptly (runner's backend API has no request context). SSE uses
5-second per-write deadlines, 10-second heartbeats and a 30-minute connection
lifetime. Do not use a short global server WriteTimeout that breaks SSE. If
middleware wraps ResponseWriter, implement Unwrap so ResponseController can
reach deadline and flush support. Disconnect always unsubscribes, never cancels.
Slow consumers are also bounded/disconnected by runner. No event replay is
promised; reconnect yields a snapshot and the UI reloads durable history. Because
heartbeats are comments (invisible to `EventSource`), the browser cannot tell a
stalled subscription from a quiet run, so the UI re-fetches the snapshot when a
running session has seen no event for ~20s — a slow-consumer eviction or a
buffering proxy then self-heals instead of freezing on the last phase. Reconnects
back off from 2.5 s to 30 s while the server stays unreachable, and a successful
open resets the delay. Mutations (`send`, `reply`, `steer`, …) are never retried
automatically: the request may have been applied before the connection failed,
and a retry would duplicate it. Each fetch has a 20-second abort deadline; on
failure the client re-reads the snapshot and history so the UI shows whether the
instruction landed, rather than leaving a control waiting forever.
Snapshots include `usage` (latest reported request), `total_usage` (sum of
reported request usage), and `usage_calls`. Token fields use core's `Prompt`,
`Completion`, and `Total` names, plus `Cached` — the prompt tokens the provider
served from its prefix cache, 0 when it reports no cache accounting at all, so the
UI omits the figure rather than claiming a miss. `context_tokens`, when present, is the
configured compaction threshold, letting the UI show the latest prompt size
against the budget. The UI hides usage until a report arrives and
renders snapshots rather than adding SSE events, so reconnects cannot double
count. “This run” means the worker runtime, including subsequent instructions;
resuming a retired worker starts fresh, not session-lifetime totals.

Model suggestions come from the configured default, `preset_models`, and saved
sessions, not a provider/model catalog. They render in a dropdown (not a
`<datalist>`, which hides non-matching entries once the field has a value):
focusing the field shows every suggestion, typing filters it, and choosing one
fills the field. The field still accepts any configured `provider:model`, with
spaces around the colon normalized; suggestions are not an allowlist.

The header is **two rows and never grows**, because the conversation below is what
the page is for. Row one is the session line: the drawer button, `Session: <name>`,
a 🔩 **settings** button, the context/logs drawer, and the theme switch.
Row two is the state line, with the cumulative tool time beside it. Nothing
that shapes a send takes a standing row: Role, Model, Reasoning effort, Working
dir, and the session's own Name live in a `<dialog id="config-panel">` card that
opens from the 🔩 button. The
platform supplies focus trapping, Escape, and the backdrop; the controller
(`applyConfigOpen`/`configOpen` in `js/50-theme.js`) owns the open state and the
button's `aria-expanded`, and the dialog's own `onclose` keeps them honest however
it was dismissed. The card is never remembered as open — a settings panel that
reappears on every reload would be in the way.

The theme switch is remembered in `localStorage`; light is the default, seeded
from the system preference on a first visit. The state line leads with one glyph:
a rotating ⏳ whenever the machine is the busy one (starting, waiting on the model,
reasoning, a tool running, compacting), 🙋/❓ while a confirmation or question waits
on the reader, and the state's own still glyph when nothing is running (💤 idle,
⛔ stopped). The phase wording lives in the text beside it, so repeating it as an
icon said the same thing twice. A prompt stops the spinner and the tick.

Tool time is the host's cumulative wall clock for tools in this worker runtime
(`⏱ 2m 14s · 12`: time, then calls), reported in the snapshot as `tool_ms` / `tool_calls` and interpolated
by the browser between snapshots while a tool runs. It survives phases — the time
spent waiting on the model does not reset it — and a confirmation waiting on the
reader is not billed to it: only the host knows how long the machine worked. The
old per-phase browser clock (`12s (this browser)`) is gone: it reset on every
step and measured the browser's waiting as much as the run.

The name takes the row's slack and ellipsizes, so the controls stay together at
the right edge however long the name is. Token spend (this round and the run's
total) lives in the context panel, above the compaction controls, in tabular
figures so the numbers do not jitter; it is a fact about the context window, not
about the header. The context figure lives with the context it
describes (see the panel below), because it is a projection rather than a
measurement, and it belongs where compaction is configured. The conversation
loads only the most recent turns and appends older ones as
the reader scrolls to the top (there is no "More history" button); two floating
buttons ride over the timeline — ↑ jumps to the previous user instruction and ↓
to the newest message, each shown only when it would do something. Following the
tail means entering each new card at its heading rather than its end, so a long
answer or tool log is read from where it starts (a short card still lands at the
bottom, because the browser clamps the scroll), and the move is animated — the
follow's own scroll events are skipped so the animation cannot cancel itself, while
an upward move hands control back to the reader. Both panels are bounded: the
activity log keeps the last 60 cards and the in-memory conversation window is
capped (older turns reload from the store) so a long session does not grow
without limit. A delivered message is stored as a header line, an arrival time,
then the words; the card lifts the first two out of the prose, so the heading
reads `✉️ Mail from "hydrology" in group "river"` and the timestamp sits under
it in italics instead of a second corner clock. Confirmation choices render as
one aligned row of equal-width
buttons. The new-session form picks the role from a two-column radio grid, so
every role is visible at once instead of hidden behind a dropdown.

Snapshots also recover the current reasoning tail (at most 64 KiB); ordinary
reasoning events carry deltas, not repeated full text. Reasoning is transient
and cleared when the model moves to another action. In the browser it streams
only in the dedicated "Thinking…" preview; when the step ends the finished
block is appended once to the activity log, so the two never show it at once.
The preview follows the tail only while the reader is at the bottom: scrolling
up to read earlier thinking is not yanked back by the next delta, and scrolling
back down re-arms the follow.

CLI and web both respect `[app] streaming` (default `true`). Explicit `false`
uses blocking provider completion, so reasoning appears only after completion.
Enable it with `pai config set streaming true` for incremental reasoning from
providers that send reasoning deltas. SSE flushes each event and sets
`X-Accel-Buffering: no`; proxies must also permit long-lived streaming responses.

## HTTP contract

All responses have CSP, nosniff, no-store and no-referrer headers. Static assets
(page, JS, CSS) are gzip-encoded when the client advertises gzip, with
`Vary: Accept-Encoding`; the sources stay readable in the repository rather than
being committed minified. API failures are JSON `{ "error": "..." }`. Cross-site Sec-Fetch-Site is rejected for all
API requests. Every POST, **including login**, requires an Origin whose scheme
and host match PublicOrigin when set, otherwise the request (no forwarded-header
trust, no CORS). Cookie-authenticated
GETs do not require Origin. `token` and `access_token` query parameters are
rejected; there is no URL authentication.

- `POST /api/login`: `{ "token": "..." }`; constant-time SHA-256 digest
  comparison; issues a fresh random 256-bit, HttpOnly, SameSite=Strict, Path=/
  cookie, Secure when the connection is TLS or the accepted Origin's scheme is
  HTTPS (see the cookie rule above). Credentials expire after 12 hours, are stored only as
  hashes in memory, and are lost on restart. At most 128 unexpired credentials
  per handler. All API routes except login require this cookie if Token is set.
  The static assets (`/`, `/app.js`, `/style.css`) are served unauthenticated; the
  shell ships `hidden` and is revealed only after the first authenticated request
  succeeds, so a signed-out load cannot flash the workspace before the login form
  appears. A 401 shows the login form; any other first-request failure reveals the
  shell so the user still has the UI and an error toast.
- `GET /session/<name>`: the same single-page shell as `/`, so a session URL can
  be bookmarked, shared and reloaded. The app reads the name from the path; a
  bare `/` always shows the session picker and never reopens whatever another
  tab selected last. A stale name is cleared to `/` with a notice. The URL is
  the only authority for the open session — selection is not stored in a cookie
  or localStorage.
  Anything else under the prefix, or more than one segment deep, is 404; nothing
  is read from disk by that name, and only `GET` is allowed.
- `GET /api/info`: `{ "identity": "user@host" }`, the server's identity for the
  sidebar. It is display metadata, never authorization, and empty hides the line.
- `GET /api/models`: `{ "models": ["provider:model"], "default_model": "provider:model" }`.
  Discovery uses the configured default and saved session models, not a config
  model list or remote discovery. Only model names are returned, never credentials.
- `POST /api/model`: `{ "name": "...", "model": "provider:model" }`; 200
  `{ "ok": true }`. Requires an idle session; busy/starting, queued work or
  pending prompts return 409. Custom models for configured providers are accepted.
  Saves the model without changing history or the global default; future sends
  use it. Retiring the old runtime closes SSE, so snapshot/events 404 is normal
  until the next send. The browser reloads saved metadata and preserves unsaved
  model, role, and working-directory drafts across history refreshes, but resets
  the corresponding draft on Apply and all drafts on session selection.
- `GET /api/roles`: `{ "roles": ["name"], "default_role": "name" }`; the role
  names the header control offers (built-in plus user roles).
- `POST /api/role`: `{ "name": "...", "role": "..." }`; 202 `{ "ok": true }`.
  Requires an idle session (else 409) and a known role (else 400). Saves the role
  without changing history; the next send rebuilds the prompt and tool set.
- `POST /api/working-dir`: `{ "name": "...", "working_dir": "/path/to/project" }`;
  200 `{ "ok": true }`. Requires an idle session (busy/starting, queued work, or
  pending approvals return 409). The directory must be nonblank, exist on the
  server, and be a directory; relative paths resolve against the server's launch
  directory and are stored as absolute paths. Invalid paths return 400, a missing
  session 404. Saves only the workspace, preserving role, model, and history;
  files are not moved. Retires the runtime and clears retained failure diagnostics,
  so the next send reloads project instructions and scopes tools to the new path.
  No request calls `os.Chdir`; directories are checked again when starting work.
- `POST /api/rename`: `{ "name": "...", "new_name": "..." }`; 200
  `{ "name": "<new>" }`. Requires an idle session; a taken name is 400 and a
  missing session 404. The old runtime is retired and its entry dropped, so the
  browser re-selects the new name.
- `POST /api/star`: `{ "name": "...", "starred": bool }`; 200 `{ "ok": true }`.
  Pins or unpins a session: favorites sort first, most recently starred first, and
  the rest sort by recent activity. Starring touches only the star column, so it
  does not reorder the unpinned list and never retires the runtime. A missing
  session is 404.
- `GET /api/compact-after?name=...`: `{ "compact_after": N, "overridden": bool }` —
  the session's own compaction threshold when overridden, else the configured
  default. `POST /api/compact-after`: `{ "name": "...", "compact_after": N }`; 200
  `{ "ok": true }`. `0` means never compact automatically, a negative value
  clears the override back to the configured default. Requires an idle session;
  changing it retires the runtime. The override is persisted per session, so a
  serve restart keeps it.
- `POST /api/retry`: `{ "name": "...", "seq": N, "backup": true|false }`; 202
  `{ "ok": true }`. Drops the stored turn at `seq` and every later turn, then
  asks the model to answer again from what remains (a resumed run, not a new
  instruction). A running activation is interrupted first; `backup` behaves like
  `/api/rewind`'s, except that the browser's card retry sends `backup: false`.
  `seq < 0` is 400, an unknown session 404.
- `POST /api/delete`: `{ "name": "..." }`; 200 `{ "ok": true }`. Requires an idle
  session (else 409); a missing session is 404. The idle runtime is retired and
  its entry dropped, and the stored history is removed. The browser confirms
  before deleting and, when the open session is deleted, clears the workspace.
- `POST /api/service/demote`: `{ "name": "..." }`; 200 `{ "ok": true }`. Removes a
  session's schedule, watchers and queued events, keeping the transcript; refused
  while the session is running or leads a group.
- The recent-activities index (`#reply-nav`) lists the newest 15 replies by reason, newest first,
  starts expanded, is draggable by its heading and resizable by a corner grip
  (bounded to 160×80 .. 480 wide/80% tall; position and size kept locally).
  Its head's **–** button hides it; `#toggle-reply-nav` (left of the settings
  gear) restores it, and the hidden choice is stored locally.
- The composer/card Retry pill calls `POST /api/retry`; it is also the quick
  way out of a stalled model wait (the server interrupts the run before
  truncating). A `done` answer and an `inform` report also carry a quiet **⧉**
  glyph in the card's lower-left corner that copies the reply's Markdown source
  (the Clipboard API, with a hidden-textarea fallback), not the rendered DOM.
- `POST /api/rewind`: `{ "name": "...", "keep": N, "backup": true|false }`;
  202 `{ "ok": true }`. Requires an idle session (else 409); `keep < 0` is 400.
  Keeps the first `keep` turns and drops the rest, retiring the runtime. `backup`
  (omitted = `[session] rewind_backup`) copies the pre-rewind turns into a rolling
  `<name>.rewind-backup` session before truncating; `false` truncates directly.
- `GET /api/sessions?offset=0&limit=100&mode=chat|service`: `{ "sessions": [runner.Meta], "total": N,
  "default_cwd": "/path" }`. Pagination slices the backend list in its original
  order; List still fetches the full backend list because runner does not expose
  storage pagination. `mode` filters before pagination (omitted = both modes;
  a session stored before the mode column counts as chat); `total` is the
  filtered total, so the sidebar's one-mode list can say whether more exist.
  `default_cwd` is the server's default workspace for new sessions (the user's
  home directory), which the UI prefills into its working-directory field.
- `GET /api/group?name=...`: `runner.GroupView` — the roster with each member's
  role, persisted state, next wake, and `lead` flag, plus the group's `tasks` and
  its `activity` (the newest 10 rows: mail, broadcasts, instructions, escalations,
  and the members' `inform`/`done` reports). Without `name` it returns
  `{"groups": [...]}`. The source `pai group show` uses while the server holds the
  store lock.
- `GET /api/group/activity?name=...&limit=...`: `{"activity": [...]}` — the same
  rows over a wider window, for the panel's **Show more**. The limit defaults to
  10 and is clamped to 100; the roster and board are not re-read.
- `POST /api/group`: `{ "action": "create" | "add" | "remove" | "intro" | "lead" | "start" | "stop"
  | "delete", "name": "<group>", "goal": "...", "lead": "<session>", "members": [...] ,
  "max_members": 8, "session": "<session>", "intro": "..." }`. `create` returns 201
  with the new view, `add`, `remove`, and `intro` return 200 with the updated one,
  `start`/`stop` return `{ "changed": n, "failed": {"<member>": "why"} }`, and
  `delete` returns `{ "ok": true }`. This is the only write path that works while
  the server owns the store: every affected member's worker is marked, and its
  next wake rebuilds the prompt head (roster, shared goal, descriptions, group
  tools) from the directory, so no restart is needed. Names are resolved by
  `session.GroupFromNames`, the same rule the CLI manifest uses. An `intro` is
  flattened to one line and bounded to 200 bytes, and an empty one clears it.
- `GET /api/service?name=...`: `runner.ServiceView` — the durable view of a
  resident session: metadata (mode, state, next wake), `status` (the last
  report), `spec` (the stored manifest as canonical JSON), `manifest_toml` (the
  same manifest rendered for an editor), `phase` and `error`
  when a runtime is live, one `watchers` entry per probe with its spec,
  `approved_at` (set = pre-approved when the manifest was saved), last/next run,
  last state, and last error, and `queue` — up to 20 pending/leased/dead events
  (class, priority, kind, source, payload, arrival, deadline, attempts, state),
  including mail, events waiting for a retry, and dead-lettered work. Pending
  entries sort before dead ones. Read-only, and available while the
  server holds the store lock that `pai service show` needs.
- `POST /api/service`: `{ "name": "...", "manifest": "<TOML>",
  "approve_commands": bool, "model": "provider:model", "reasoning": "low" }`
  → 201 with the same view. Runs the same validation as `pai service create`.
  `model` and `reasoning` are optional session settings, not manifest fields;
  a rejected setting rolls the fresh service back. `approve_commands` pre-approves
  the manifest's command watchers; without it the first probe asks through the
  ordinary confirmation card. The new service is registered with the scheduler
  immediately, so it starts without a restart.
- `POST /api/service/normalize`: `{ "manifest": "<TOML>" }` → 200 with
  `spec` (canonical JSON) and `manifest_toml` (canonical TOML). Read-only; the
  Form/TOML editor uses it to turn raw TOML back into form state. Validation
  errors are 400 with the parser's message.
- `POST /api/service/edit`: the same body → 200 with the updated view. Only a
  service whose state is `stopped` can be edited. It replaces the role,
  workspace, spec, and watcher set, keeps the session identity/history/events and
  the model, preserves the latched state and pre-approval of unchanged probes,
  and leaves the service stopped. A changed command loses its pre-approval.
- `POST /api/service/stop` and `/api/service/start`: `{ "name": "..." }` → the
  updated view. Stop cancels a live activation, unregisters the service from the
  scheduler, persists `state = stopped`, and clears its next wake; the state
  survives a restart. Start registers it due now, so the first probe runs
  immediately. An explicit instruction to a stopped service resumes it and is
  queued normally; mail and probes never resume it.
- `GET /api/history?name=...&offset=0&limit=100`: `runner.History` (native core
  turn keys `Role`, `Kind`, `Content`, `At`, `Seq`, plus `essential` when set;
  metadata uses runner's JSON tags). An accepted assistant reply also carries the
  loop's parsed envelope — `action`, `toolname`, `reason`, and `payload` (the
  string itself for the common case, JSON for a structured argument) — computed by
  `chat.ParseResponse` where the backend runs. The browser therefore never parses
  protocol JSON: two parsers drifted once and a few stored replies rendered as raw
  JSON. A turn the parser rejects has no `action`, and `Content` is then the only
  text to show.
- `GET /api/context?name=...&offset=0&limit=100`: `runner.ContextView` — the
  message list the session would send: the role's system `head`, one `cards`
  entry per stored turn (`original`, `sent`, a `state` of `sent` | `elided` |
  `trimmed` | `edited` | `dropped` | `summarized_away` | `capped`, and
  `essential` when the turn is marked), the system `tail`, the
  `model`, and the compaction `config` in effect (`keep_turns`, `max_turns`,
  `elide_after_tokens` — the effective size trigger, already resolved from
  `summarize_after_tokens` when the key is unset — `elide_min_bytes`,
  `elide_head_lines`, `elide_tail_lines`). `estimated_tokens` is the size
  this projection would send — after the same replay-time edits the loop applies
  (over-run cut, elision) — from the same token estimate that seeds the loop's
  summarization budget on resume, so a client can show a context
  size for a session no run has reported usage for yet; it is computed over
  every turn in the replay regardless of the paged window. The estimate counts
  ASCII at four bytes per token and everything else at two, because the old flat
  four-byte rule undercounted CJK and dense code — the text these sessions are made
  of — by roughly a third. Once the session has reported usage it is also
  **calibrated**: `estimate_scale` is `reported / estimated` from the last request
  (clamped to `[0.5, 2]`, absent when uncalibrated), and `estimated_tokens` already
  includes that correction — so the trigger sizes in `config` stay in the provider's
  tokens and remain comparable with the figure. `user_turns` is how many user turns the
  replay holds and `compact_turns` how many a compaction would fold into a
  summary; the latter is 0 when every turn still fits inside `keep_turns`, which
  is what lets the UI explain a manual compact that has nothing to do instead of
  offering a control that silently no-ops. `cards` is a window, not the
  whole transcript: `offset` is the index of its first card and `total` the
  number of stored turns, both normalized, so a client can walk back a page at a
  time (the projection is still computed over every turn, since the replay window
  and elision depend on the full history). It reads persisted state only, so it
  works with or without a live runtime; 404 for an unknown session, 400 for
  invalid pagination. The projection applies the user's overrides, so an edited or
  dropped turn reports what would actually be sent.
- `POST /api/context`: `{ "name": "...", "seq": N, "action":
  "replace"|"drop"|"essential"|"unessential"|"reset", "content": "..." }`;
  200 `{ "ok": true }`. Records the user's surgery on one turn — `replace`
  swaps its text (capped at 32 KiB, else 413), `drop` omits it, `essential` and
  `unessential` set (or revoke) the turn's opt-out from elision and summary
  loss, and `reset` clears the override and restores the stored text. It changes
  only what the next send uses, never the stored turn, and requires an idle
  session (else 409). An unknown action or a non-positive `seq` is 400; a
  missing session or turn is 404.
- `GET /api/snapshot?name=...`: `runner.Snapshot`; live state, or a retained
  stopped/error snapshot after a failure (including initialization failures that
  happened before SSE subscribed). The manager retains at most 32 failed-session
  snapshots in memory; an accepted send or successful session mutation clears
  that session's failure. Returns 404 when neither live nor retained state exists.
- `GET /api/stream?name=...`: the browser's one SSE connection. Each frame is
  `{"kind":"event","event":<runner.Event>}` or
  `{"kind":"diagnostic","diagnostic":<runner.Diagnostic>}`: the open session's
  events (subscribing while a worker for `name` exists and again after a
  settings change retires one) plus the global host diagnostics below. One
  connection per page keeps several open tabs inside the browser's six-
  connections-per-origin HTTP/1.1 limit instead of saturating it with two SSE
  streams each. No Last-Event-ID replay. Read-only; the usual auth and method
  rules apply.
- `GET /api/events?name=...`: SSE `data: <runner.Event>` frames, default message
  event; heartbeat comments. No Last-Event-ID replay. 404 for no live worker.
  Kept for non-browser clients (`pai conn`); the page uses `/api/stream`.
- `GET /api/diagnostics`: SSE `data: <runner.Diagnostic>` frames (lowercase
  fields), heartbeat comments. Kept for non-browser clients; the page reads the
  same diagnostics from `/api/stream`. The browser counterpart of
  `pai serve --debug-log`: probe verdicts, scheduler decisions, model usage, and
  one line per finished tool (`tool execute: 1.234s (ok)`), which is what tells a
  slow command from a slow model. Global rather than per-session, no replay (the pane
  accumulates while the page is open, like the CLI does from launch), and it
  ends with the request context or after the same 30-minute credential lifetime
  as `/api/events`. Read-only; the usual auth and method rules apply.
- `POST /api/create`: `{ "name": "...", "working_dir": "/path", "role": "...",
  "model": "provider:model", "reasoning": "none|low|medium|high" }`; 201 with
  direct metadata fields `name`, `role`, `model`, `cwd`, `updated_at`. Saves an
  empty session before any message; it starts no runtime and constructs no
  provider. `role`, `model`, and `reasoning` are optional. A rejected model or
  effort rolls the fresh session back (it has no history yet), so 201 always
  means the requested settings were accepted.
- `POST /api/send`: `{ "name": "...", "text": "...", "working_dir": "..." }`.
  Omit `working_dir` to use the saved directory; a first send can also create the
  session. A supplied directory must exist, is normalized to an absolute path,
  must match an existing session's saved workspace, and is re-checked when a
  runtime starts. No request changes the process cwd; workspaces are not
  security sandboxes. Sending to a stopped resident service resumes it before
  queuing the instruction; mail and probes do not.
- `POST /api/steer`: `{ "name": "...", "text": "..." }`.
- `POST /api/queue/update`: `{ "name": "...", "id": 3, "text": "..." }`; edits one waiting instruction or steering message, addressed by the `queued_items[].id` the snapshot carries. A queued instruction must stay a valid instruction and a steering message cannot become a slash command, matching `Send` and `Steer`; an unknown id is 404.
- `POST /api/queue/delete`: `{ "name": "...", "id": 3 }`; drops one waiting message before the worker receives it. The worker keeps running; an unknown id is 404.
- `POST /api/cancel`: `{ "name": "..." }`.
- `POST /api/reply`: `{ "name": "...", "prompt_id": "...", "choice":
  "once"|"deny"|"session"|"always" }`; answers the pending confirmation (an
  omitted choice defaults to deny; a leftover `text` field is accepted but
  unused, since the `ask` action no longer creates a prompt). A confirmation
  whose `pending.untrusted` is non-empty additionally offers trusting those
  command names — or the containing directory when `pending.trust_target` is
  `path` — for the run (`session`) or for good (`always`). A `session` or
  `always` answer also grants the names in the manager, so the grant outlives the
  runtime that asked (see below).
- `GET /api/trust-all?name=...`: `{ "trust_all": bool }`. `POST /api/trust-all`:
  `{ "name": "...", "trust_all": bool }`; 200 `{ "ok": true }`. Trust-all is a
  per-session auto-approval toggle that skips every command and file-change
  confirmation until turned off. It is held in the manager (surviving the worker
  recreated for each instruction), persisted on the session row so a restart keeps
  it (a rename carries it over), and reported as `trust_all` in the snapshot. A
  blank/over-length name is 400 and a missing session 404. Enabling it also
  resolves a confirmation already pending.
- `GET /api/accepts-mail?name=...`: `{ "accepts_mail": bool }`. `POST /api/accepts-mail`: `{ "name": "...", "accepts_mail": bool }`; 200 `{ "ok": true }`. Per-session inbox switch for remote mail; only a persistent (resident) session can open it (a chat session is 400, unknown 404), persisted on the row and carried across rename.
- `GET /api/remote-peers?name=...`: `{ "available": [...], "selected": [...] }`; `POST /api/remote-peers`: `{ "name": "...", "peers": ["host", ...] }`; 200 `{ "ok": true, "selected": [...] }`. Per-session choice of which peers.toml hosts the session may `remote_mail`: an empty selection turns remote mail off for the session (no tool, no `## Remote mail` block in the prompt head). Each host must exist in peers.toml; the choice is persisted and carried across rename, and changing it retires an idle runtime so the next activation rebuilds the head. `POST /api/create` and `POST /api/service` accept `remote_peers` at creation (a rejected host rolls the new session back). `/api/info` reports `remote_peers` (available host names only, never URLs or tokens).
- `POST /api/mailbox`: `{ "from": "<session>@<host>", "to": "<session>", "text": "...", "trace": "...", "hops": N }`; 200 `{ "ok": true, "delivered": 1 }`. Cross-host inbox, a server-to-server surface: it exists only when the host enables remote mail (`peers.toml` `[host] accept_mail = true`, or the legacy `[serve] accept_mail`, or `--accept-mail`), else 404, and authenticates with the dedicated `mailbox_token` bearer — the serve token is not accepted, so a peer never holds the full credential. Same limits as local mail (8 KiB, 6 hops, mailbox room, per-pair rate); unknown target 404, closed inbox 403, busy 429. The event is `EventPeer`·`remote_mail`, `Source: remote:<from>`.
- `POST /api/trust-cmd`: `{ "name": "...", "cmd": "sudo", "on": bool }`; 200
  `{ "ok": true, "trusted_cmds": [...] }`. The same session grant as a
  confirmation's `session` answer, one command name at a time, for the composer's
  sudo switch: name-based, so `cmd` must be a bare name (a path or a whole command
  line is 400). Held in the manager for the same reason as `trust_all` — the
  runtime is retired by any settings change, while the grant is about the
  conversation — and reported as `trusted_cmds` in the snapshot, which is what the
  switch renders from.

- `GET /api/reasoning?name=...`: `{ "reasoning": "none"|"low"|"medium"|"high",
  "options": [...] }` — the session's in-memory override, else the configured
  `[app] reasoning` default. `POST /api/reasoning`: `{ "name": "...",
  "reasoning": "..." }`; 200 `{ "ok": true }`. Changing it retires the idle
  worker (like the model) and applies to the next run; the override is
  per-session and in memory, never written to config. An unknown effort is 400.

Send/steer/cancel/reply success is 202 (login/model/working-dir/rename/delete 200, create 201), not a promise that the task completed. Stale
prompt IDs are 409, missing live workers 404, full capacity/queues 429, closed
manager 503, malformed/invalid actions 400. JSON must be a single object with
known fields and application/json content type. Pagination defaults to offset
0/limit 100, accepts offsets up to 1,000,000 and limits 1–200.

## Browser UI behavior

Completed assistant replies — the `done` payload and every action's `reason` —
use locally bundled Marked and DOMPurify (see
`vendor/README.md` for pinned versions, provenance, and licenses). Raw HTML is
escaped and Markdown images become alt text before DOM parsing. DOMPurify returns
a DOM fragment with a strict Markdown tag/attribute allowlist; the UI appends it
without assigning unsanitized `innerHTML`. Scripts, images, SVG, MathML, styles,
iframes, and forms are disallowed. Links allow only absolute HTTP(S) URLs and get
`target="_blank"` and `rel="noopener noreferrer"`. Missing/unsupported libraries,
parser errors, and replies over 400,000 characters fall back to literal text —
and the fallback names its cause once in the browser console, because a silent
degrade once made every reply look unrendered with nothing to diagnose.

A compaction **summary** checkpoint is its own card: the stored internal label
`[conversation summary so far]` becomes the heading and the body renders as
Markdown like any other model prose. Every other reply renders from the envelope
`/api/history` already parsed (`action`/`payload`/`reason`), so the UI holds no
protocol-JSON parser of its own.

### Screen sizes

The page is one grid: sessions, conversation, context/logs. Below 1150px the two
side columns become **drawers** over the conversation, opened by the header's
`Sessions` and `Context` buttons; below 800px the conversation is the only column.
A drawer never covers the header that opened it — the panels start at
`--drawer-top`, a variable the phone breakpoint raises for its taller header — so
the same button always closes it, and `#scrim` (a dimmed, tap-to-dismiss layer) and
Escape are two more ways out. `Escape` and the scrim both call `closeDrawers`; the
header button's `aria-expanded` is the single source of truth for whether one is
open.

A phone has too little height to spend on chrome, so it starts **compact** and
remembers the choice per browser:

- the header controls are already icons at every width, so a phone only tightens
  their padding;
- the settings card starts closed (it is not a standing row at any width);
- the composer keeps its textarea and Send/Cancel, and folds the trust switches
  and the two occasional replies (`Apply plan`, `Steer`) behind an
  `Options & trust` button (`pai.composer-collapsed`). Send and Cancel are never
  folded — they are the only way to act;
- the timeline takes the full width instead of the wide layout's fixed reading
  column.

### File layout

The frontend is split by concern rather than shipped as one `app.js` and one
`style.css`: editing one card or one panel should mean reading a few hundred
lines, not the whole workspace. `index.html` names every module, and the numeric
prefix is the load order — a browser loads `defer` scripts in document order, so
the order is the contract.

| File | Contents |
|---|---|
| `js/10-state.js` | the shared mutable state every module reads |
| `js/20-model.js` | model and reasoning-effort controls |
| `js/30-live.js` | run status, the streamed step list, response parsing |
| `js/40-api.js` | the fetch wrapper, the idle timer, DOM helpers |
| `js/50-theme.js` | theme, layout collapse, panel toggles |
| `js/60-service.js` | the resident-service view |
| `js/65-queue.js` | the queued-messages panel (list, edit, delete waiting input) |
| `js/70-manifest.js` | the manifest editor (form ↔ TOML) |
| `js/80-controls.js` | create panel, trust switches, composer |
| `js/90-render.js` | turn cards: headings, prose, action badge |
| `js/100-tools.js` | tool cards: payload renderers, observation chips |
| `js/110-history.js` | history pagination and session metadata |
| `js/120-snapshot.js` | the snapshot, prompts, and the page's one SSE stream |
| `js/130-context.js` | the context inspector |
| `js/140-session.js` | session select/restore/rewind and sidebar actions |
| `js/150-streams.js` | the activity feed and the host diagnostics log |
| `js/160-groups.js` | the group inspector |
| `js/170-groupwrites.js` | group and board writes |
| `js/180-wiring.js` | the one place DOM events are bound (loads last) |

CSS follows the same scheme: `10-base` (tokens, forms), `20-sidebar`,
`30-header`, `40-conversation` (timeline, pending prompt, Markdown),
`50-composer` (composer, reasoning, activity, context inspector), `60-panels`
(overlays, animation, the container query, the phone layout), `70-responsive`,
`80-service`, `90-group`.

There is no bundler and no module loader: the files share one global scope, which
is why the order matters and why a new module is added to both the directory and
`index.html`. `web.go` serves whatever is embedded (`//go:embed index.html
js/*.js css/*.css vendor/*.js`) and refuses to start if a module is missing. The
JavaScript harness asserts that `index.html` names exactly the files on disk, in
prefix order, so a forgotten script fails the suite instead of a browser.

The breakpoint is read in JS through `matchMedia('(max-width: 800px)')`, the same
value the CSS uses, so the two cannot disagree. A resize or rotation re-runs
`applyLayoutDefaults`; a stored choice always wins over the derived default, and
the default itself is never written to storage (otherwise a desktop visit would
lock a phone open).
Other model/history/event content uses DOM textContent. It keeps a
bounded live event pane, renders assistant JSON readably, displays tool-call
Diff previews and reply cards, and replaces history on state refresh rather
than treating transient SSE output as durable turns.

A **tool card** is one step, so it stays short: a badge line naming the tool, the
call itself (the numbered command, the path, or the labelled payload fields), and
at most one disclosure. `js/100-tools.js` parses the stored observation header
(`[exec result]: exit code 0`, `[read result]` …) into a **status chip** on the
badge line — `exit 1` (tinted red), `12–40 of 213`, `2 occurrences · line 7`,
`new file · 3 lines`, `skipped`, `running…` — and the body becomes a single
`Output` disclosure. The old card printed the result under `Result` *and* the same
bytes under `Execution log`, and a `Raw details` JSON block showed nothing but the
working directory; those are gone. `dir` is now a muted `in /path` caption above
the command, an edit's `old_string`/`new_string` render as one patch (removed lines
then added), and a `write` folds its content into one `Content` disclosure.

A **batch** reply (`calls`) is still one card: the badge says `🧰 N calls` and each
call gets its own block — its own name, its own status chip, its own `Output` — so
a run of results reads against the calls that produced them. `attachToolOutput`
takes the block a result belongs to, and a single call is simply a one-block
queue, which keeps both shapes on one code path. A live step matches a block by
tool name and argument, the same way it matched a single card. A live
step writes into the same `Output`, and once the stored result arrives the live
copy is not drawn beside it. Turn cards show their
`turn.At` timestamp, and token counts are compacted to `k`/`M`. The card's
corner actions (rewind, ★ Essential, ↻ Retry) live in a `.turn-actions` group
on the heading row rather than absolutely positioned over the card, so a long
inline reason wraps inside the heading instead of running beneath a pill. The right-hand
panel has two tabs. **Context** holds the context figure, **Compress now**, a
**Notes** widget (compactions and other context lifecycle output), and the
**Reasoning** widget — finished blocks as one-row summaries showing the opening
words, the clock and a disclosure caret — so the context's evolution stays
legible. Neither shows tools or run progress. **Logs** is the
host-side audit stream, rendered as one timestamped line per fact in the same
shape as `pai serve --debug-log` (`watcher <name>: result "…", triggered, next
…`, activation decisions, model usage); it is global with the session named on
each line, keeps the newest 500 lines in the page, and follows the tail unless
the reader has scrolled back. Switching to Logs scrolls to the latest line, and
the tab is remembered per browser (`pai.activity-pane`). Switching sessions shows
a loading placeholder
in the conversation until the transcript arrives, rather than an empty pane.
A chained command in a card is numbered at its operators (as the CLI prints it),
so the piece that failed is identifiable at a glance. A `read` card carries its
line range on the path (`main.go 84:97`) instead of a separate labelled row. The
context figure is the projection's estimated prompt size measured against the
`summarize_after_tokens` budget and marked `estimated`, never the provider's own
count: the projection is recomputed from the stored turns, so it moves the moment
a compaction or a card edit lands, whereas a reported prompt size only changes on
the next request — and right after a manual compress it still counts the span that
was just summarized. The provider's own numbers (rounded, with the last request's
prompt size in the tooltip) are shown as spend in the context panel instead.

A finished `done` or `inform` card is the durable outcome of a turn: a quiet
rail and heading, not an attention card. In the light theme it uses a faint green
surface; in the dark theme a green-tinted surface read as a sickly glow against
the neutral panel, so the dark theme uses a lifted neutral surface with a muted
teal rail and ink (`--inform-bg` / `--inform-rail` / `--inform-ink`), which still
reads as finished without a green cast over the card.

The sidebar names the machine being driven and the build serving it
(`user@host · vX.Y.Z`, from `GET /api/info`) under the title, so two open tabs
against different servers are distinguishable. The sidebar has **Sessions** and
**Groups** tabs; the tab choice is remembered per browser tab in `sessionStorage`
(`pai.sidebarTab`), so a reload keeps the list you were on while a newly opened
page starts on Sessions. The side panels' folded state is a per-browser
preference (`pai.sidebarHidden`, `pai.activityHidden`). The
side panels fold at every width and their width can be dragged and is remembered
(`pai.sidebarWidth`, `pai.activityWidth`).

The session list holds both kinds at once. A resident session is named in a
warmer colour than a chat session. Each row with a live worker carries a small
state dot at the right of its name line — filled accent while working
(busy/starting), red when parked, faint while idle — and the same state (plus
the next wake, for a service) in the row's tooltip. `/api/sessions` reports a
prepared worker's state instead of the state the last activation ended in, and
a host-log line that can change it (an activation starting or ending, a service
starting or stopping, or a chat session changing state) refreshes just those
attributes — no polling, and no rebuilding the list under a reader who has
scrolled. A stored row with no live worker has no dot. A star on the left of
the row pins the session to the top of the list (most recently starred first).

The **Groups** tab lists names only: a group's name opens its panel, and the
caret beside it unfolds the roster on demand, each member a shortcut to that
session.

The session's kind, not a sidebar filter, decides what belongs to it: the service
panel (state, watchers, queue, manifest) appears for a service however the page was
reached. `/dashboard` and the older `/dashboard/service` both render this one list,
so a bookmark from the tabbed sidebar still works. A session URL
(`/session/<name>`) opens that session; the kind is read from the session itself.

Creating is one form with an optional schedule. It asks for a name, workspace,
model, reasoning, and role; a collapsed **Run on its own schedule (watchers)**
section adds a goal and watcher cards. Submitting makes a service exactly when that
section is open and a goal is written — a service with no goal has nothing to wake
for — and the button says **Create** or **Create service** before the click. A
manifest's role is pushed into the shared role grid and an empty service workspace
falls back to the shared working directory, so the same fact is never asked twice.
The service
manifest has two synchronized views: a structured **Form** (goal, role,
workspace, and watcher cards with add/remove) and raw **TOML**. The Form is the
default; switching Form → TOML renders the draft, and TOML → Form calls
`/api/service/normalize` so raw edits become form state instead of being
discarded. The server remains the validator. Ticking
the command-watcher box is the form's `--yes`: it pre-approves the probes. Without
it the manifest is still saved, and the first probe asks through the ordinary
confirmation card.

Opening a service shows a **stable bar above the transcript**, collapsed to one
line by default: **Details** expands the state, a table of watchers
(name, schedule, last/next run, humanized latch state), the stored manifest, and
the pending queue (class, priority, sender/source, trace, arrival, attempts, payload
preview, with dead entries marked), so an unhandled mail or probe event is visible
rather than a bare count. The trace cell is a filter: a click narrows the queue to
one chain of cross-session work, and a bar above the table clears it, which makes
the same instruction traceable in each recipient's session. Delivered events are
kept for 30 days for that audit; pending, leased, and dead-lettered ones are never
pruned, and board rows live as long as their group.
The last report is not repeated there — it is already a transcript card — but
remains available in the state badge tooltip and in `pai service show`. While
the service is stopped the expanded body also carries **✎ Edit**, which opens the
shared Form/TOML editor; saving keeps the service stopped and the session
history. The expanded state is remembered per browser. The bar shows the shared
state word (`Idle`, `Parked`, `Working`, `Stopped`), the next wake to the second,
and the collapse chevron; **Stop** / **Start** and **↻** live in the expanded body.
Its **–** button hides the bar entirely (remembered locally) and the header's 🔍
button restores it; it never disappears on a failed refresh. The sidebar's
service rows use the same vocabulary in two lines: name, then a state dot with the
next wake.

Below the session list, a **Groups** section lists the group directory (name and
roster size, collapsed state remembered per browser). Both sections live in one
scroll region and size to their content, so a short session list no longer
stretches to fill the column and push Groups to the floor; when the combined
list is longer than the sidebar, that region scrolls. **＋** beside the Groups
heading opens a form over the resident services (name, shared goal, optional lead,
member checkboxes, member cap). Opening a group covers the conversation with an
inspector: its shared goal, the roster with each member's role, state, next wake
and lead marker, and the board (`title`, status, owner, version). **▶ Start all**
and **■ Stop all** loop over the roster through the same service start/stop the
service panel uses; the toast counts the transitions and names any member that
refused (a group itself has no lifecycle state). A roster row's **✎** edits the
member's in-group description — one line, up to 200 characters, operator text that
every member reads as a `Roles:` block — and its description renders as a note
under the row. The row's **✕** removes that member (inert for the lead, which the
store refuses), a select adds one, and **Delete** removes the directory after a
confirmation. Every write goes
through `POST /api/group`; a change takes effect at each member's next wake, so
none of it needs a restart. It calls `GET /api/group?name=…` to read, changes no
URL state, and a close button returns to the selected session, so a reload never
lands on it. The composer is hidden while it is open — a group has no
conversation of its own. Below the roster, a **Board** section lists the tasks
and an **Activity** section merges deliveries to members (mail, broadcasts, user
instructions, escalations) with their `inform`/`done` reports, newest first; it is
part of `GET /api/group?name=…`, so one refresh rebuilds everything. The timeline
is bounded: the view carries the newest 10 rows and scrolls inside its own box,
and **Show more** asks `GET /api/group/activity` for a wider window (10 → 40 →
100) instead of reading everything on every refresh. Adding or removing a member
asks for confirmation first; neither touches the session or its history. A group
covers the service bar, which describes a service's own watchers and manifest and
is therefore not shown here.

Model, role, and reasoning are editable in the shared header while the service is
idle — suspended, parked, or stopped — because the resident runtime is retired
and the next wake re-prepares with the new setting. A role change also updates the
stored manifest. **Working dir** is disabled for a service: the manifest owns the
workspace, and probes run there too.

**Compress now** forces the compaction that `summarize_after_tokens` would
trigger later: it sends the CLI's `/compact` as an instruction (a command is
dispatched wherever an instruction is read), behind a confirmation, because it
costs one model call. It is offered only for an idle session that has something
to compress, and the outcome — `compacted N messages into a summary (M kept
verbatim)`, or `nothing to compact yet` — lands in this same panel, since command
output is a context event. The `M kept verbatim` turns are the last `keep_turns`
user turns, which the summary deliberately does not cover: they stay in the
replay, so they keep showing as `sent` while everything before the checkpoint
shows as `summarized away`. Compaction counts **whole user turns**, so a session
can be long in messages and still have nothing older than the `keep_turns` window;
the projection reports that up front (`compact_turns`), the button's tooltip says
it, and a press that would find nothing explains why rather than looking dead.
While the summarizer runs the snapshot's phase is `compacting`, which the header
shows as `Compressing history…` — the call does not stream, so without it the UI
would sit on its previous phase for the whole call. The projection is probed when a session is opened, so
the figure is there before any run has reported usage. An **Inspect** switch in that panel's header
opens an overlay of the messages a send would use — the system head, one card per
message showing the original and what is actually sent (with a state badge for
elided, over-run, edited, dropped, summarized-away and capped messages), and the tail, with
the compaction settings that produced them. It is the **same projection** a new or
resumed run uses: the replay window (summary checkpoint, `keep_turns`, `max_turns`),
the override layer, the over-run cut and elision, with the session's calibrated
token scale. `sent` plus the head and tail is therefore the logical message list,
not an approximation. What it cannot show is state the store does not have: an
instruction still queued, or a turn a live runtime has not recorded. Two live-only
divergences are deliberate and small — steering text carries a `[user steering]`
prefix on the wire that the stored card shows without it, and a format-retry
correction is part of the live conversation but is not persisted. Token figures are
estimates (calibrated from reported usage), never the provider's own count. The overlay is windowed: it opens
anchored on the newest page, names the slice it holds, offers the page above, and
loads it when the reader clicks or scrolls to the top, so a long transcript is
never fetched whole and the reader's place is held across a prepend. Cards are
raw text — never Markdown — because the point is to see exactly the bytes a send
would use. Messages are grouped by user turn — the unit compaction and
`max_turns` count — and the floating jump
arrows are hidden while the overlay is open. Cards that are in the replay window
offer per-message **Edit…** (an inline textarea seeded from the sent text),
**Drop**, a revocable **Essential** toggle, and — when overridden — **Reset**; an
edited card hides its stored original behind a detail, and a card outside the
window (summarized-away or capped) shows why it cannot be edited rather than a
no-op control. An essential card is drawn with an accent bar, and **★↑** / **★↓**
jump between essential cards (the ordinary arrows step card by card). The same
marker appears on a chat card as a `☆/★ Essential` pill once the turn has a
stored `seq`; marking is idle-only, like the rest of the surgery. The controls
are disabled while the session runs. It is reconstructed from the store rather
than captured live, so it shows what compaction and the overrides actually did
rather than a guess; applying surgery retires the idle runtime, so the next send
uses it. A Reasoning dropdown sets the session's
effort (in memory; applies to the next run). Snapshots recover pending
prompt titles/IDs and retained `pending.tool` approval context (native core
keys `Name`, `Target`, `Dir`, `Detail`, `Reason`, `Diff`) on reconnect, page reload, and
session switch, together with `pending.untrusted` (what a confirmation can
trust) and `pending.trust_target` (`command` or `path`, so the card words it
correctly). Approval cards render only this retained tool, not a transient
last tool event. The floating prompt card can be dragged aside by its title
(clamped to the conversation panel; its position resets when the prompt changes), and
Repeated snapshots for the same session/pending ID preserve
the existing question form, focus, and draft; a new ID or cleared prompt resets
the card. Drafts are not persisted across page reloads or session switches. Selecting
another session closes its subscription but never calls Cancel. New named
sessions start on their first Send, not on selection. The open session is named
in the URL (`/session/<name>`), and that URL is the only authority: a bare `/`
shows the picker rather than reopening another tab's session, back and forward
move between sessions, and a link to a session that has gone is reported and
dropped. Selection is never stored in a cookie or `localStorage`. Transient
`notice` events (a trust
downgrade, a newly trusted directory) surface as short-lived toasts above the
composer in addition to the activity log.

The composer is three columns: the per-session trust switches on the left —
**Trust all** (while on, no confirmation card appears at all) and **Allow sudo**
(the same session grant for the `sudo` name alone, so a whole task does not stop
at every sudo; it grants the name, so sudo still has to run, and PAI still asks
about every other command). Both carry their warning in the tooltip rather than a
visible hint, which is what makes room for two of them; both render their state
from the snapshot (`trust_all`, `trusted_cmds`), never from what this browser
asked for). Then the instruction box in the middle, and a 2×2 action pad on the
right — Send and **Apply plan** (which sends the canned instruction `Apply your
plan.` without touching the draft), then Steer and Cancel. Both switches are
disabled until a session is selected, and the server is the authority for their
state. Narrow screens stack the columns and keep the button grid.

## Scripts and validation

Load `/vendor/marked.min.js`, then `/vendor/purify.min.js`, then `/app.js` using
local script tags (ordered scripts, not async). No Node or CDN is needed at
runtime or during Go builds. The existing `markdown` CSS class is preserved.

Optional actual sanitizer tests: install a current compatible jsdom in a temporary
directory outside the repository, then run
`PAI_WEB_JSDOM=/absolute/path/to/node_modules/jsdom node internal/web/app_test.js`.
Without that variable the dependency-free harness tests URL policy, renderer
wiring, literal fallbacks, and the async flows (context paging, model/role/workspace
apply, rewind, session list), and explicitly skips actual DOM sanitization tests.
It does not claim its minimal fake DOM validates DOMPurify. The harness's async
suites hang forever — silently swallowing their own assertion failures — if a
stubbed `api` resolver is stored on a shared global while another call is in
flight, so stub it per path.

Validation: `go test ./internal/web`.
Security/action tests use httptest and a local fake provider, never real API
keys, config, storage, or external network. `TestPendingPromptUI` runs the
no-dependency DOM regression harness when Node is available; otherwise it
explicitly skips. Run it independently with `node internal/web/app_test.js`.
