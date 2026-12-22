# Services, groups, mail and the task board

## Persistent sessions

A persistent session is a named session with a goal and a schedule, created
with `pai service create <name> --file <manifest.toml>` or the web UI. It
sleeps between wakes and is woken by durable events:

- a **schedule** (a cron-like timer),
- a **watcher** — a file or command probe; a change becomes a wake; (a probe
  defaults to low priority so it does not outrank a person),
- **mail** from a group colleague,
- a **remote mail** from another host.

The manifest's `goal` is the session's standing instruction and is present on
every wake.

## Groups

A group is a team of persistent sessions with a shared goal and an optional
lead. Members of one group can mail each other and use a shared task board.
A lead is the escalation point when work is blocked or orphaned. Manage groups
with `pai group`.

## Mail

`mail` sends a short message to another session in your group. A message is a
durable event queued on the receiver; the receiver is woken and sees it as
untrusted data, not a user instruction. A chain is bounded (a hop limit), and
sending is rate-limited per pair, so acknowledgements cannot loop forever.

## The task board

A group (or a solo persistent session) has a board of tasks. `task_add`,
`task_claim`, `task_update`, `task_list` create and track work. A task shows
who owns it and who added it, and a blocked or orphaned task is escalated.

## Remote mail between hosts

A session can reach a session on another host by its address
`<session>@<host>`. Two pieces must be set up:

1. On each host, `peers.toml` in `~/.config/pai/` names this host and the
   remote hosts (their base URL and a token). `pai serve` reads it at startup,
   so restart it after editing. Its `[host]` block also says whether this host
   accepts remote mail and the token a peer must present:

   ```toml
   [host]
   name = "mac"
   accept_mail = true
   mailbox_token = "<this host's token>"

   [peers.h100]
   url = "http://h100:42350"
   token = "<h100's mailbox_token>"
   ```

   `mailbox_token` can also come from `PAI_MAILBOX_TOKEN`. The older `[serve]
   accept_mail` / `mailbox_token` keys in `config.toml` still work as a
   fallback, and `pai serve --accept-mail` overrides for one run.
2. The receiving session must be a persistent session with its inbox switched
   on.

A session chooses which peers it may send to; an empty choice turns remote mail
off for that session. The sender's address is filled in by the host — a model
cannot claim to be someone else. Inbound mail is recorded as a message from
that address and is untrusted data, exactly like local mail. The hop limit and
rate limits apply across hosts.
