# Configuration

PAI reads user configuration from `~/.config/pai/config.toml` (or
`$XDG_CONFIG_HOME/pai/config.toml`). Values equal to the built-in default are
omitted; `pai config list` prints every effective value, and that is the truth
for your machine.

Use `pai config get <key>`, `pai config set <key> <value>`, `pai config unset
<key>`, and `pai config list`. Edits keep your comments in the file.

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

- `role-extra.toml` — append to a role's intro or add tools, per role or for
  every role under `[all-roles]`. See `pai docs roles-tools`.
- `peers.toml` — this host's name and the remote hosts PAI may send remote
  mail to. See `pai docs group-mail`.
- `roles/<name>.toml` and `tools/<name>.toml` — your own roles and custom
  tools.

## Trust

Some actions normally ask for confirmation (running an unlisted command,
editing a file outside trusted paths). You can pre-approve a command, a path, or
turn on trust-all for a run. `pai config list` shows the current trusted sets.
