# How PAI works

PAI is an agent harness around a large language model. It is one loop: the
model decides, PAI acts, and the observation goes back to the model.

## The loop

Each turn the model gets the conversation and replies with exactly one JSON
object: an `action` (`tool`, `ask`, `done`, `terminate`), a `payload`, and a
short `reason`. A `tool` action names a tool and its payload, or carries a
`calls` array to run several independent calls in one turn. PAI runs the tool,
records the output, and the next turn sees it. The format itself is PAI's, not
part of the role: it is re-stated at the end of every request so it cannot be
forgotten.

## Roles and tools are data

A role is an intro (its system prompt) plus a list of tool names. A built-in
role is a file; a user role is another file. Tools come in two kinds: built-in
(implemented in Go, described by a TOML file) and custom (a TOML file plus a
command or HTTP endpoint). Adding a role is a file, not a rebuild. A role's tool
list is its capability boundary: a role can only call what it lists.

## Every request: head, history, tail

- **head** — the role intro, the tool reference, project instructions, and the
  session's standing goal/group/remote context. It is built once per runtime and
  kept stable so the provider can cache it.
- **history** — the conversation so far, bounded (see `pai docs context`).
- **tail** — the output contract and each tool's one-line shape, re-rendered
  every turn.

## Chat sessions and persistent sessions

A **chat** session waits for you: it runs when you send an instruction and goes
idle afterwards.

A **persistent** (service) session sleeps between wakes. It is woken by durable
events: a schedule, a file or command watcher, mail from a group colleague, or a
remote message from another host. It uses the same loop; what differs is that
events drive it, and it has a standing goal from its manifest.

A chat session can be promoted to a persistent one (a schedule, a group
membership) and a persistent one stopped; the transcript is kept.

## Where PAI lives

- `~/.config/pai/` — your configuration: `config.toml`, `peers.toml`, the
  serve `token`, custom `roles/` and `tools/`, and `prompts/` (role-extra and
  per-session prompt additions).
- `~/.local/share/pai/` — PAI's data: the session store (`sessions.db`), the
  materialized docs in `docs/`, and archived compacted histories.

The data directory is owned exclusively by one process at a time (`flock` on
`sessions.lock`, released on exit). While `pai serve` is running, another PAI
process cannot open the same store; the lock file is not stale state and must
not be deleted while a store is open.

`pai config path` prints the config directory; `pai docs path` prints the docs
folder; `pai session list` shows saved sessions.
