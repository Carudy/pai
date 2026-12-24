# Configuration

PAI reads user configuration from `~/.config/pai/config.toml` (or
`$XDG_CONFIG_HOME/pai/config.toml`). Values equal to the built-in default are
omitted; `pai config list` prints every effective value, and that is the truth
for your machine.

Use `pai config get <key>`, `pai config set <key> <value>`, `pai config unset
<key>`, and `pai config list`. Edits keep your comments in the file. `pai
config init` creates or merges a starter file; `pai config reset -y` replaces
`config.toml` with the starter template, keeping your API keys and trusted
lists.

## Sections

- `[app]` — model presets, `default_role`, `streaming`, `reasoning`,
  `interactive`, `json_schema`.
- `[providers.<name>]` — a provider's `base_url`, `api_key`, `protocol`.
- `[net]` — an outbound `proxy` (for example `socks5h://127.0.0.1:7890`).
  Loopback addresses bypass it.
- `[tool]` — `cmd_timeout_seconds`, `max_tool_calls`, search provider keys and
  order, `trusted_paths` / `trusted_projects` / `trusted_cmds`, paper-search keys.
- `[context]` — the context budget and elision knobs (see `pai docs context`).
- `[serve]` — `max_active_sessions`, `max_resident`, `accept_mail`, and the
  `mailbox_token` for remote mail.

## Secrets

Provider and search keys can be set in `config.toml` or supplied by environment
variables (`pai config list` shows which is in effect). `pai config get` hides
secrets; add `--reveal` to print one.

## Other files

- `prompts/role-extra.toml` — append to a role's intro or add tools, per role
  or for every role under `[all-roles]`. See `pai docs roles-tools`. (The old
  root `role-extra.toml` still works as a fallback.)
- `peers.toml` — this host's name and the remote hosts PAI may send remote
  mail to. See `pai docs group-mail`.
- `roles/<name>.toml` and `tools/<name>.toml` — your own roles and custom
  tools.
- `prompts/sessions/<session>.toml` — a prompt addition for one session:
  `head` is folded into the session's system prompt (cached, holds for the
  whole session) and an optional `tail` is repeated each turn (keep it short).
  Changing the file takes effect the next time the session's worker is built
  (e.g. after a settings change or restart); it follows a rename and is
  removed with the session. (The old `prompts/<session>.toml` still works as a
  fallback.)

## Trust

Some actions normally ask for confirmation (running an unlisted command,
editing a file outside trusted paths). The trust lists live under `[tool]`:
`trusted_cmds` (by command name), `trusted_paths` (file tool paths),
`trusted_projects` (workspaces whose project tools may load). For debugging,
`pai --trust-all` skips every confirmation for that run; the web UI and a
session have a Trust all switch of their own. `pai config list` shows the
current trusted sets.
