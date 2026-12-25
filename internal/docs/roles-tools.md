# Roles, tools and custom additions

## Built-in roles

`pai role list` names the built-in roles (for example `coder`, `devops`,
`doc`, `latex`, `diagram`, `proposal`) and their tools. `pai role show <name>`
prints a role's intro. A role is data: its intro and tool list live in a TOML
file.

## Choosing a role

`default_role` in `config.toml` is the role a new session uses unless you pick
another (in the CLI or the web new-session form).

## Adding your own role

Drop `~/.config/pai/roles/<name>.toml` with `name`, `description`, `tools`, and
`intro`. It wins over a built-in of the same name. A role can only use tools
that exist; `pai tool list` shows what is available. A role's `context_files`
naming e.g. `AGENTS.md` folds a repo instruction file into the prompt head.

## Adding your own tool

Drop `~/.config/pai/tools/<name>.toml`. A custom tool has a `kind` (`cli` runs a
command per call, `http` makes a request), a `description`, typed parameters,
and the command/endpoint. `pai tool list`, `pai tool show <name>`, and
`pai tool check <name>` inspect and validate one. A custom tool with a built-in's name is ignored —
the built-in wins — so a stale copy left behind after a tool was promoted to
built-in cannot break tool loading.

A project can carry its own tools in `.pai/tools/` inside the workspace; they
load only when that workspace is listed in `trusted_projects`, and their names
are scoped to it.

## role-extra.toml

`~/.config/pai/prompts/role-extra.toml` appends to a role without copying it: a
`[<role>]` section's `text` is appended to that role's intro, and its `tools`
adds tools; `[all-roles]` applies to every role. Example:

```toml
[all-roles]
tools = ["some-tool"]

[coder]
text = "When running tests, use the project's own command."
```
