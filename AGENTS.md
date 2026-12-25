# AGENTS.md — notes for coding agents

Working notes for **PAI**. Read [`internal/organization.md`](internal/organization.md) for the module map.

## Mental model

- **One loop, data-defined roles.** `internal/role` is the only agent loop; a
  role is an intro + a tool list in `internal/prompts/roles/<name>.toml`, so
  adding one is a file, not Go code. Users append to a role's intro (never
  replace) via `~/.config/pai/role-extra.toml`; there is no separate "skills"
  feature — an on-demand guide is just a role-intro pointer to a file the model
  `read`s.
- **`cli` is the composition root.** Only `cli` imports `tui` and `session`; the
  loop talks to `core` ports and adapters implement them.
- **The model speaks JSON.** Every response is one object with `action`
  (`tool` | `ask` | `done` | `terminate`), `payload`, and `reason`; a `tool`
  action names `toolname` at the top level, or carries a `calls` array for a
  batch of independent calls (cap: `tool.max_tool_calls`, default 4). A batch is
  still one object and one decision to act — the calls run in order, each as its
  own observation, and the first hard error ends the batch. `ask` is non-blocking
  — the question is recorded like a reply and the answer arrives as the next
  instruction, so only tool confirmations create a replyable prompt.
  `chat.OutputGuide()` is re-rendered after the history each turn so the format
  can't be forgotten.

## Commands & environment

```bash
make verify       # every check a commit must pass; prints only the failing step
make verify-js    # the same plus the real-DOM pass (needs PAI_WEB_JSDOM)
make build        # build the stripped binary
make test         # run the test suite
make vet          # run go vet
make fmt          # gofmt
make deps         # pre-fill the module cache
make install      # go install ./cmd/pai
```

Machine-specific gotchas that waste time if ignored:

- **The module proxy is blackholed**, so `go build`/`vet`/`test` can appear to
  hang ~30s. Pre-fill the cache once with `make deps`, or:

  ```bash
  HTTPS_PROXY=http://127.0.0.1:7890 HTTP_PROXY=http://127.0.0.1:7890 go mod download
  ```

  Use plain `go mod download` (no `all`) — `all` widens `go.sum` beyond what
  `go mod tidy` keeps, producing a spurious diff.
- **Browser JavaScript:** run the harness with `node internal/web/app_test.js` (Node
  is on PATH). `go test ./internal/web` also runs it via `TestPendingPromptUI`, so
  a JS regression fails the Go suite. The real-DOM sanitizer cases still need
  `PAI_WEB_JSDOM=/path/to/jsdom`. The UI is split into `internal/web/js/*.js` and
  `internal/web/css/*.css`, sharing one global scope and loading in the order
  `index.html` names them (the numeric prefix). A new module must be added to both
  the directory and `index.html`; the harness asserts they agree, in prefix order.
- **`timeout` is not on PATH on macOS** (use `gtimeout`, or a bounded tool
  timeout); its absence once silently made a command look like it succeeded.
- **A quarantined binary is SIGKILLed, not refused with a message.** `pai -v`
  printing `Killed: 9` (exit 137) means the installed file carries
  `com.apple.quarantine`; its ad-hoc signature still verifies, so `codesign` says
  nothing is wrong. The attribute lives on the path's inode, not in the binary:
  `xattr -d com.apple.quarantine <path>` on a *copy* works while deleting it from
  the original can appear to do nothing. `make local` now replaces the inode and
  strips it; if it recurs, inspect the directory entry, not the code.

## Validation — fast feedback first

`make verify` is the default finishing move: build, vet, gofmt check, the Go
suite and the browser harness, printing one line when green and only the failing
step when not. Reach for the individual commands below when you need to iterate on
one package; do not hand-assemble the whole set, which costs several round trips
and buries the failure in passing output.

Pick checks by what changed; don't run the full matrix after every edit. When
delegating, subagents run scoped checks and the parent runs integration checks
once after merging, rather than repeating suites.

| Change | Check |
|---|---|
| Docs/comments only | Inspect links/content and `git diff --check`; no build/test |
| CSS/layout/copy | `go test ./internal/web -run 'TestPage\|TestHTML'` plus a browser check if available |
| Browser JavaScript | `node internal/web/app_test.js`, plus `internal/web` tests (which run the same harness); report any real-DOM/jsdom cases left unverified |
| Isolated Go implementation | `gofmt` the changed files, then targeted package tests (`-run` first, broaden as needed) |
| Shared interfaces, runtime lifecycle, cross-package wiring | Tests for affected packages and direct consumers; build once at the integration checkpoint |
| Storage/platform code | Test affected packages; cross-compile affected targets if platform behavior changed |
| Concurrency/cancellation/events | Targeted `go test -race` for affected packages, not the whole repo |

Run the full matrix **once before finalizing a substantial feature, release, or
broad refactor** (or when asked):

```bash
go build ./...
make vet
make test
```

Don't repeat an unchanged check after a later small edit — Go tests compile
their packages, so a separate build adds little for isolated tests. Always state
what was checked and what remains unverified.

### Live smoke test

`make smoke` is the automated form: it builds the binary, runs one instruction in
an isolated `HOME`, and checks the text a reader sees - no leftover tool name, no Go
struct in a status line, no bare "no output" error. Several bugs in the 0.9.8 round
passed every unit test, because the suite asserts behaviour and those were literals.
It needs a configured provider and spends one model call, so it is not part of
`make verify`.

To drive a prompt or protocol change by hand instead, follow the same shape:

```bash
mkdir -p /tmp/paihome/.config/pai
printf 'interactive = false\n' > /tmp/paihome/.config/pai/config.toml
go build -o /tmp/pai ./cmd/pai
HOME=/tmp/paihome /tmp/pai "list the current dir"
```

- **Set `interactive = false`** in the temp config; otherwise every run *blocks
  at an input prompt* — correct behaviour that looks like a hang in automation.
- **Don't run `go` with a temp `HOME`** in the same command: Go will re-download
  the world. Build first, then run the binary with the temp `HOME` (or pin
  `GOMODCACHE`/`GOPATH`/`GOCACHE`).
- Clean up `/tmp/paihome` and stray `pai` processes afterwards.

## Where to change what

| Task | Touch |
|---|---|
| New **role** | add `internal/prompts/roles/<name>.toml` (no Go); `context_files` folds repo instruction files (e.g. `AGENTS.md`) into the system prompt |
| New **tool** | implementation in `internal/role/tools.go` **and** `internal/prompts/tools/<name>.toml`; `checkToolCoverage` enforces both exist. `internal/tool` only *executes* — the handler confirms with the user via `rt.Prompter` |
| New **config key** | `internal/config/types.go` (struct + default), the `configKeys` table in `internal/cli/config.go`, and `internal/config/template.go`. An optional key belongs in the template commented out; merge adds it as a comment, never an active value |
| New **subcommand** | add to the table in `internal/cli/command.go`; put handlers in a sibling file (`config.go`, `role.go`, …) |
| New **in-session `/command`** | add to `commandSpecs` in `internal/role/command.go` — arity and an optional `check` hook are declared there, and `/help` is generated from it. Storage-touching commands use the `core.Sessions` port |
| New **session backend** | implement `session.Store` and select it in `session.Open` |

## Working method

Work habits that hold in every repository belong in a role's intro, not here; this
section carries only what is specific to PAI's own tests and commands.

- **Finish with `make verify`.** One command, and it is this repo's: do not
  hand-assemble build/vet/fmt/test/harness. The per-change table above shows when a
  narrower check is the better call.
- **The Markdown harness has no engine.** `node internal/web/app_test.js` runs
  without a DOM. A test that needs rendered HTML sets `PAI_WEB_JSDOM`; one that only
  needs the contract asserts which node holds the body.

## Knowing what actually costs time

`scripts/batch-stats.py` reads an exported transcript (`pai session export <name>
--format jsonl`) and reports how many tool calls batching could have merged. Run
it before widening the batch cap or building parallelism: across five real
sessions it found 2.3–2.8% of calls, because most runs are read-then-mutate chains
where each call depends on the last result. The measured lever was the
locate-then-read pattern (72 `rg` → `sed` pairs in one session), not batching.

`pai serve --debug-log` publishes one `tool <name>: <duration> (<outcome>)` line
per finished call, so a slow session can be told apart from a slow model.

## Style to preserve

- **Comments explain *why*, not *what*.** Document intent, invariants, and
  tradeoffs (e.g. "rendered after the history so it's the last thing the model
  reads"); don't narrate obvious code.
- **Small, single-purpose packages.** Keep the layering in
  `internal/organization.md` intact: never import `tui` or `session` from
  `chat`/`role`/`tool`, and keep the bottom seams one-per-concern — only
  `prompts` parses role/tool definitions and only `hostinfo` probes the host, so
  `chat` imports no TOML decoder and shells out to nothing.
- **Ports carry meaning, not presentation.** Don't put ANSI/lipgloss concerns in
  `core`; the adapter decides rendering.
- **Validate at the boundary; feed failures back as data.** A tool handler does
  not error on bad model output — it returns a `[tool error]` observation so the
  model can self-correct.
- **Never hardcode role or tool lists.** Generate them from `prompts.RoleNames()`
  / `prompts.ToolNames()` (help, validation, errors); a stale hardcoded list was
  a real past bug.
- **Wrap errors with context** (`fmt.Errorf("...: %w", err)`), keep messages
  lowercase and specific.

## Pitfalls

- **Tool payloads are restated every turn.** Each tool TOML carries a one-line
  `shape`, rendered in the per-turn tail beside the tool list and echoed on a
  rejected call (`EXPECTED payload: …`). The full schema stays in the frozen head
  and is paid once; the tail is what the model actually re-reads in a long
  session. Add a `shape` when you add a tool — `generatedShape` covers a
  params-only user tool, but a built-in should say its shape in the form the model
  will type, including the bare-string forms (`execute`, `websearch`) and
  `read`'s optional bare path.
- **Tool payload shapes must match the handlers.** `websearch` takes a
  **string** payload; `execute` takes a **string** (the command) or an **object**;
  the rest take an **object**:

  ```
  execute      "df -h"
               or {"cmd": "df -h", "dir": "/var/log"}
  websearch    "nginx 429 config"  or {"query": ..., "max_results": ..., "depth": ...}
  fetch        "https://example.com"  or {"url": ..., "max_chars": ...}
  papersearch  {"source":..., "query":..., "limit":..., "year_from":..., "year_to":..., "sort":..., "match":..., "offset":...}
  mail         {"to":..., "text":...}
  task_add     {"title":..., "detail":..., "priority":...}
  task_claim   {"id":...}
  task_update  {"id":..., "expect_version":..., "status":..., "note":...}
  task_list    {"status":..., "limit":...}
  remote       {"host":..., "cmd":...}
  read         {"path":..., "offset":..., "limit":...}
               or {"path": ["a", "b"], "offset":..., "limit":...}  (one file or a list)
  edit         {"path":..., "old_string":..., "new_string":..., "replace_all":...}
               or {"path":..., "edits":[{"old_string":..., "new_string":...}]}
  write        {"path":..., "content":...}
  ```

  Getting one wrong yields `json: cannot unmarshal object into Go value of type
  string` (or a missing-field error) at runtime.
- **File edits are planned before approval.** Batch entries match the original
  snapshot, not sequential output; reject overlaps and stale approvals. Keep
  complete-line read budgets and atomic no-clobber creation. See
  [`internal/role/filetools.md`](internal/role/filetools.md) for limits and the
  best-effort external-writer protection.
- **`role.Runtime` is per-run state**, not configuration (that's
  `config.UserConfig`) — don't mix them. `Session` is reserved for persistence
  (`session`); the loop's state is `Runtime`.
- **Command chaining has one parser.** `tool.SplitSegments` uses the real shell
  parser (`mvdan.cc/sh/v3/syntax`) and is the single source of truth for "how
  many commands is this": `IsTrusted` and the confirmation display both use it,
  so the count shown can't disagree with what trust saw. A quoted operator is
  data (`grep 'a|b' f` is one command), a bare `&` separates (backgrounding runs
  what follows), a heredoc body belongs to its command rather than becoming
  segments named `line`/`EOF`, and a compound construct (loop, conditional,
  group) is one unit with no command name.
- **Trust is name-based, and only a plain invocation has a name.** A segment's
  `Name` is its `argv[0]`, empty when the named command isn't the whole story — a
  construct, a bare redirection, a file write (`>`, `>>`, `&>`), a heredoc or
  here-string, or an embedded `$(...)`/`<(...)`. A nameless segment is never
  covered by `trusted_cmds`, so it always prompts (with no trust option, since
  there's nothing to scope a grant to). Add `ls` to the trusted list and `ls -la`
  runs unprompted; `ls > f`, `ls $(x)`, and `for …; do ls; done` do not.
- **A plain read needs no grant.** `tool.IsReadOnly` covers a small closed set
  (`ls`, `cat`, `head`, `tail`, `wc`, `stat`, `file`, `grep`, `rg`, `diff`, `du`,
  `df`, `whoami`, `uname`, `pwd`) on the same split, so `cat main.go` and
  `head -50 x | tail -10` run unprompted without `trusted_cmds`. It excludes
  everything with an execution surface: `find` (`-exec`), `sed`/`git` (write
  and run flags), and `rg --pre`, which is checked by name. A write redirect, a
  substitution, or a construct makes the segment nameless and still prompts.
  Navigation builtins (`cd`, `pushd`, `popd`) are exempt — they run no external
  code, so they need no grant and are never offered for trust — which is why
  `cd /tmp && ls` asks only about `ls` while `cd /x && echo y > f` still asks.

## Dependency & binary policy

- **Pure Go, cgo-free.** Every release target cross-compiles with
  `CGO_ENABLED=0`, so no C toolchain or per-target runner is needed. SQLite uses
  `modernc.org/sqlite`, the session lock uses `golang.org/x/sys`, and command
  parsing uses `mvdan.cc/sh/v3/syntax` — all three are pure Go. A stripped binary
  stays ~13 MB.
- **Prefer existing dependencies.** Before adding one, prefer what's already used
  (`BurntSushi/toml`, the Charm stack) or the standard library. New dependencies
  need a clear justification against the size/complexity budget; the shell parser
  earns its ~330 KB by replacing a hand-rolled splitter that mis-read heredocs
  and compound commands.
- **Subcommands over flag sprawl**, with short aliases and generated help.

## Releasing

Pushing a `v*` tag is the whole release: `.github/workflows/release.yml` runs the
tests, cross-compiles the static binaries (linux/darwin/windows), and publishes a
GitHub Release with `--generate-notes` and `checksums.txt`.
`.github/workflows/ci.yml` runs gofmt/vet/test on `main` and PRs.

`core.Version` is a `var` so the release workflow can inject the tag with
`-ldflags "-X github.com/Carudy/pai/internal/core.Version=<tag>"`. The value in
source is only the fallback for local builds, so a release need not bump it — but
keep it near the latest tag so those builds report something sensible.
