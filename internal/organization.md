# internal/ — module map

PAI is a ports-and-adapters app. The agent loop depends on **interfaces**
(`core`), and the presentation/storage sides implement them. `cli` is the only
package that knows about all of them.

The shape to keep in mind: there is **one loop** (`role`) and two direct
frontends (`tui` for the terminal, `web` + `runner` for the browser), plus
`conn`, which attaches a terminal to an already-served session through the same
API instead of a third loop; and what a role *is* lives in data (`prompts`), not
in Go.

## How a turn flows

1. `cli` parses the command line, opens the `session` store, loads `config`, and
   resolves the role through `prompts`.
2. `chat.LoadRolePrompt` composes the prompt **head** (shared preamble + `hostinfo`
   facts + role intro + tool specs + any project context files) and the **tail**
   (the output contract). `RolePrompt.Head()` is built once per run; `Tail()` is
   re-rendered for every request.
3. `role.Run` drives the loop: `chat` builds the request, `provider` streams the
   completion, `chat.ParseResponse` validates the JSON response, and `role`
   dispatches the named tool to `tool` — asking the user first, through a
   `core.Prompter`, when trust does not already cover it.
4. Every turn is recorded through `core.Recorder`, which `session` implements.
5. What is *replayed* is not the whole transcript. Per request the loop selects a
   window (`chat.ReplayTurns`: the last summary checkpoint, the `keep_turns` user
   turns it deliberately left verbatim, and `max_turns` of tail after it),
   applies the user's surgery (`chat.ApplyOverrides`), cuts each assistant turn
   back to the action it was accepted from (`chat.TrimHistory`), and elides old
   tool output (`chat.CompactHistory`) — composed as `chat.ServedHistory`. Past a
   token budget, `chat.ShouldSummarize` asks the model to summarize the oldest
   turns instead.
6. In server mode `runner` hosts one bounded, concurrent runtime per session and
   `web` streams its events to the browser over SSE; in terminal mode `tui`
   renders the same `core.Observer` events inline. `cli` wires both.

## Layout

```mermaid
flowchart TB
  entry["cmd/pai — flags and signals"]
  comp["cli — composition root: parses, wires, runs"]
  term["tui — terminal frontend"]
  conn["conn — attach to a running serve"]
  serve["web — HTTP/SSE and browser UI"]
  runtimes["runner — per-session runtimes"]
  loop["role — the single agent loop"]
  helpers["chat · tool · prompts · config · session"]
  base["core · paths · provider · hostinfo"]

  entry --> comp
  comp --> term
  comp --> conn
  comp --> serve
  comp --> helpers
  term --> loop
  conn --> runtimes
  conn --> helpers
  conn --> base
  serve --> runtimes
  runtimes --> loop
  loop --> helpers
  helpers --> base
```

A reading aid, not the whole graph: `cli` may import any of these (that is what
makes it the composition root), `session` is reached only through it, and
[How a turn flows](#how-a-turn-flows) below traces the runtime path. The exact
edges are listed under [Dependency rules](#dependency-rules).

## Packages

| Package | Responsibility | Key types |
|---|---|---|
| `core` | The ports the loop needs from its host, plus shared value types. No internal deps. | `Observer`, `Prompter`, `CommandConfirmer`, `PathConfirmer`, `ToolConfirmer`, `Recorder`, `Sessions`, `Steerer`, `Event`, `EventClass`, `Wake`, `WakeResult`, `Inbox`, `ModeChat`, `ModeService`, `Turn`, `ToolCall`, `ToolResult`, `Usage`, `TrustChoice`, `ErrAborted` |
| `paths` | XDG-aware directories. Leaf. | `ConfigDir`, `DataDir`, `Home` |
| `docs` | The **user-facing guides** shipped in the binary (`index.toml`, `*.md`), embedded, materialized to `<data dir>/docs` so `read` can open them, and refreshed from the release tag by `pai docs sync`. Keeps a user-edited page unless forced. | `Entries`, `Read`, `Dir`, `Ensure`, `Sync`, `RawBase` |
| `provider` | LLM transport: OpenAI-compatible chat-completions and Responses protocols, streaming, provider registry. Leaf, stdlib only. | `Provider`, `CreateClient`, `ProviderConfig`, `Message`, `CompletionParams`, `ChatCompletion`, `ReasoningEffort` |
| `hostinfo` | The host facts embedded in the system prompt (OS, platform, shell, user, date, workspace). Leaf, so composition never shells out. | `Describe` |
| `prompts` | Role/tool **definitions as data** (`roles/*.toml`, `tools/*.toml`), embedded, plus user roles and custom tools from the config directory and from a trusted workspace's `.pai/tools/`. Resolves the effective capability set with layer/source/hash and validates custom payloads. The only package that knows the definition file format. | `RoleNames`, `ToolNames`, `ReadRole`, `ReadTool`, `LoadRole`, `LoadTool`, `ResolveTools`, `ResolveToolIn`, `ProjectToolNames`, `ResolvedTool`, `EffectiveSet`, `UserToolsDir`, `Role`, `Tool` |
| `config` | Configuration only: `config.toml` loading, the `provider:model` split, role extras, trust lists, service manifest parsing (including the stored watcher JSON), and the comment-preserving editor. | `UserConfig`, `ContextConfig`, `LoadUserConfig`, `LoadRoleExtraEntry`, `ServiceManifest`, `WatcherSpec`, `ParseServiceManifest`, `ParseStoredServiceSpec`, `ParseWatcherSpec`, `SetScalar`/`UnsetScalar`, `AddTrustedCmds`, `AddTrustedTools`, `AddTrustedPath` |
| `chat` | The LLM conversation protocol: composes the prompt head and tail, builds the message list, parses/validates the JSON response, retries, streams, truncates tool output, and projects what a request would send. Parses no definition files and probes no host. | `RolePrompt`, `ActionSet`, `ChatActions`, `ServiceActions`, `ParseResponse`, `Ports`, `OutputGuide`, `MessagesWithSituation`, `ReplayTurns`, `ApplyOverrides`, `TrimToAction`, `CompactHistory`, `ServedHistory`, `ContextCards`, `Truncate` |
| `tool` | Tool **execution** and trust checks: local shell, exact argv, bounded HTTP, SSH, web and academic search, plus command/path allowlists. Never prompts the user. | `ExecuteCommand`, `ExecuteCommandAt`, `ExecuteArgv`, `ArgvSpec`, `ExecuteHTTP`, `HTTPRequest`, `RemoteManager`, `Search`, `PaperSearch`, `IsTrusted`, `IsTrustedPath`, `SplitSegments` |
| `watcher` | Evaluates one service probe: runs the bounded command and reads its 1/0 decision, applies `repeat_after`, and reports whether this observation is worth waking the model plus whether a previous fire is still outstanding. Knows no sessions, scheduling, or model. | `Probe`, `MarkHandled`, `Open`, `Result` |
| `role` | The **single agent loop** shared by both drivers (`loop.go`) over one conversation value (`conversation.go`), one tool registry (`tools.go`), custom CLI/HTTP execution and trust (`customtools.go`, `customhttp.go`), the file-edit planner (`filetools.md`), and the two waiting policies on top: interactive chat (`run_chat.go`) and a resident session (`run_service.go`). Runs a role to completion or drives a resident session. | `Runtime`, `Run`, `RunService` |
| `session` | Session persistence behind one `Store` interface; SQLite only. Keeps the per-turn **override layer** that shapes what a run sends, plus durable service state: immutable ids, an event queue, watchers, status, and next wake. The cross-process lock uses `golang.org/x/sys`, so that dependency is not SQLite-specific. | `Store`, `ServiceStore`, `Meta`, `ServiceInfo`, `Watcher`, `Session`, `Override`, `Recorder` |
| `tui` | Terminal adapters implementing `core` ports. Knows about styling; `core` does not. Imports `tool` only for the shared command splitter. | `LineObserver`, `Prompter`, `Logger` |
| `runner` | Transport-independent, bounded concurrent runtime hosting: input routing, prompts, event subscriptions, per-session settings that outlive a runtime. For resident sessions it owns the scheduler, the head-of-activation probe pass, the wake decision, the durable status/parking state, and the resident bound (`SetMaxResident`, LRU over idle workers). It also publishes a separate **diagnostics** stream (probe verdicts, activation decisions, model spend) for `pai serve --debug-log`, kept apart from the browser's activity events. Storage arrives through backend ports. | `Manager`, `Backend`, `Snapshot`, `ContextView`, `ContextBackend`, `ContextSetter`, `Scheduler`, `ServiceHost`, `ServiceInbox`, `ServiceWatcherBackend`, `ServiceStateBackend`, `ServiceBackend`, `ServiceView`, `WatcherState`, `Diagnostic` |
| `web` | HTTP/SSE adapter and the embedded, dependency-free browser UI, with cookie authentication and origin validation. The UI is split into `js/*.js` and `css/*.css` modules that share one global scope and load in the order `index.html` names them (numeric prefix); `web.go` serves whatever is embedded and refuses to start on a missing module. Also serves the read-only service view (`/api/service`) that the CLI cannot read while the server holds the store lock. | `New`, `Options` |
| `conn` | The terminal's client for a running `pai serve`: HTTP/SSE transport, local commands, and event-to-`Observer` mapping. Never opens the store, so it coexists with the server's lock. | `Client`, `Options`, `Run`, `Event` |
| `cli` | Composition root: subcommand dispatch, flag parsing, wiring, signal handling; `tool.go` inspects/dry-runs custom tools; serves per-session persisted workspaces without changing process cwd. Only package that imports `tui`/`session`. | `Run`, `CliFlags` |

## Dependency rules

- Nothing except `cli` may import `tui` or `session`.
- `core` must stay dependency-light — it is the shared vocabulary.
- No cycles. The graph below (`X -> Y` means X imports Y) is checked against the
  code, not aspirational:

  ```
  cmd/pai -> cli
  cli     -> chat config conn core docs hostinfo paths prompts provider role runner session tui web
  conn    -> chat core runner
  web     -> config core provider runner
  runner  -> config core provider role watcher
  role    -> chat config core prompts provider tool
  watcher -> config tool
  chat    -> config core hostinfo prompts provider
  session -> core paths
  tui     -> core tool
  tool    -> paths
  config  -> paths provider
  docs    -> core paths
  prompts -> paths
  core, paths, provider, hostinfo -> (nothing internal)
  ```

- External dependencies are deliberately few, and each earns its place:

  | Package | Dependency | Why |
  |---|---|---|
  | `prompts`, `config`, `cli` | `github.com/BurntSushi/toml` | The definition and config file format |
  | `session` | `modernc.org/sqlite` | Pure-Go SQLite, so releases stay cgo-free |
  | `session` | `golang.org/x/sys/{unix,windows}` | The cross-process data-directory lock |
  | `tool` | `mvdan.cc/sh/v3/syntax` | The real shell parser behind `SplitSegments` |
  | `tui` | `charm.land/lipgloss/v2`, `charmbracelet/bubbletea`, `bubbles/textinput`, `x/ansi` | Terminal styling and interaction |

## Design decisions worth preserving

- **One loop, data-defined roles.** There is exactly one agent loop (`role`).
  Roles differ only by their TOML intro + tool list, so adding one is a file, not
  Go code. Never hardcode a role or tool list: generate them from
  `prompts.RoleNames()` / `prompts.ToolNames()`.
- **The response contract is system-owned.** `chat.OutputGuide()` is rendered
  *after* the chat history on every request, so the model is reminded of the exact
  JSON shape right before it generates. A user prompt can never break parsing.
- **The prompt head is byte-stable.** Shared preamble + terminal info + role intro
  + tool specs are composed once per run to keep provider prefix caching
  effective; only the tail is re-rendered.
- **Storage is append-only; the projection is computed.** The stored transcript is
  never rewritten. Elision is recalculated per request, and a user's edit or drop
  is a separate layer (`session.Override`) applied while building the request. That
  is why the inspector can show original *and* sent text side by side.
- **Ports stay semantic.** Styling never crosses `core.Observer` — events carry
  meaning, and an adapter decides how they look.
- **A transport is not a host.** `conn` is a third presentation path beside
  `tui` and `web`: it renders the same `core.Observer` events, and it
deliberately never opens the
  session store, which is what lets it run while `pai serve` holds the store's
  exclusive lock. Any new frontend should follow that split — speak the API or
  implement the ports, but do not reach around them into storage.
- **Capability boundaries are enforced.** A role's `tools` list is checked against
  the handler registry at startup (`checkToolCoverage`), so a role can never
  declare a tool that cannot run.
- **One parser for command chaining.** `tool.SplitSegments` is the single source of
  truth for "how many commands is this": the trust check and the confirmation
  display both use it, so the count shown cannot disagree with what trust saw. The
  browser's own splitter is presentation only and never feeds execution.
- **One owner per concern at the bottom.** `prompts` is the only package that
  parses a role/tool definition; `hostinfo` is the only place that probes the host,
  so `chat` composes prompts from resolved values and never shells out. Keep those
  seams: they are what let `chat` stay a protocol package.
- **Validate at the boundary; feed failures back as data.** A tool handler does not
  error on bad model output — it returns a `[tool error]` observation so the model
  can self-correct.
