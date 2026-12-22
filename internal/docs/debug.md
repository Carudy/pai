# Debugging and logs

When something goes wrong, start with the observable surfaces rather than
guessing at the code.

## Where to look

- `pai -v` — the version you are running (behaviour differs by version).
- `pai config list` — the effective configuration; `pai config get <key> --reveal`
  prints one secret.
- `pai serve --debug-log` — the host-side diagnostics stream on stdout: watcher
  probe verdicts, scheduler and activation decisions, model spend, mail
  outcomes. `--activity-log` logs tool calls and lifecycle separately.
- In the browser, the context/logs panel shows the same diagnostics stream
  (live) and the context that a request would send. Connection loss is shown as
  "retrying" and reconnects on its own.
- A session's snapshot (`GET /api/snapshot?name=...`, or the web status line)
  shows `state`, `phase`, a pending prompt, and the queued count — check it
  before assuming a session is stuck.
- `pai session show|tail|grep <name>` reads the saved transcript; `pai session
  list` shows what exists.

## Common causes

- **A command or edit is waiting**: PAI asks for confirmation (a prompt in the
  terminal, an approval card in the browser). Answer it, or pre-approve with
  `trusted_cmds` / `trusted_paths` (see `pai docs config`).
- **A persistent session is idle**: it sleeps until a schedule, a watcher, mail
  or a remote message wakes it. `pai service show <name>` / the service panel
  shows the next wake and the pending event queue.
- **The model reply was unusable**: a soft model failure is retried on the
  service's own backoff and the state shows `retrying`; after the budget it
  stops with the error in the state line.
- **Ports or hosts**: `pai serve --ip/--port` is the listener; remote mail needs
  `[serve] accept_mail` and a reachable URL in `peers.toml` (see `pai docs
  group-mail`).
- **Data directory lock**: one process owns the store at a time; a running
  `pai serve` blocks another PAI from opening it. Do not delete `sessions.lock`.

## Diagnosing a provider

A wrong or missing API key, a rate limit (HTTP 429) or a network failure shows
up as a provider error in the conversation or in the diagnostics stream; the
`[providers.<name>]` block has the base URL and key. `[net] proxy` is used for
outbound calls (loopback bypasses it).
