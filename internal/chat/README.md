# chat

Conversation protocol between the agent loop and an LLM provider.
See the [module map](../organization.md) for the surrounding layers.

## Entry points

- `LoadRolePrompt` / `LoadRolePromptAt` compose role and tool definitions
  (resolved and parsed by `prompts`), project instructions, and the host block
  (from `hostinfo`); the latter scopes them to a workspace.
- `LoadRolePromptAt` takes the user's extra intro text as a plain string, so the
  override does not widen this package's dependencies. (The settings aggregate
  `config.UserConfig` is still taken directly for streaming, reasoning, and the
  context budget — see the note below.)
- `RolePrompt` keeps a stable prompt head; `OutputGuide` supplies the JSON
  response contract after history on each request. `ActionSet` is the
  capability-gated vocabulary: `ChatActions` is the interactive set and
  `ServiceActions` adds `inform` and `yield`. Parsing recognizes every known
  action; `Response.ValidateFor` rejects one the current mode does not allow.
  `SetStanding` adds a per-session instruction (a service's goal) to the head,
  after the role and project context and before the tool reference.
- `RolePrompt.MessagesWithSituation` (or `WithSituation`) inserts a bounded,
  per-activation situation block after history and before the tail. It is a
  projection, never a recorded turn, and the head stays byte-identical so the
  prefix cache still matches.
- `Chat` / `ChatStr` use `Ports` for provider calls, observation, and logging,
  respecting configured streaming and reporting token usage. The request asks for
  `json_object` by default; `[app] json_schema = true` upgrades it to a JSON
  Schema that constrains the action enum and the required envelope fields,
  leaving `payload` free for tool arguments and prose. That mode is opt-in because
  provider support is uneven (and often skipped while streaming). The generated
  schema offers `payload` or `calls` via `anyOf` rather than requiring `payload`,
  because a batch reply has no payload of its own. `Chat` also
  returns the provider's `finish_reason`, or a sentinel when a stream ended
  without its terminal event; the parser uses it to distinguish a token limit
  from a dropped stream or malformed output. A stream that fails
  is retried once **only** when nothing had been rendered yet (a stall that
  already showed reasoning or content is reported instead, so partial output is
  never duplicated); the transport's own bounded waits and retries are described
  in [`internal/provider`](../provider/README.md).
- `ParseResponse` / `ParseResponseWithRetry` / `ParseResponseWithRetryMeta`
  validate model actions. A `tool` reply is either one call (`toolname` +
  `payload`) or a batch (`calls`: a list of independent calls); both are one JSON
  object, and mixing the two forms is refused because it has no unambiguous
  meaning. `Response.ToolCalls()` is the accessor that hides the difference, and
  `ValidateLimitFor` applies the operator's `tool.max_tool_calls` ceiling (default
  4) separately from the mode's action set, so a client can validate a response
  without configuration. The Meta variant is what turns an incomplete JSON
  object into an accurate notice (finish reason, bytes, output/reasoning tokens,
  and a bounded tail); served workers forward those format diagnostics to the
  operator log without writing the whole model answer there. Three narrow
  repairs run before a response is rejected, and each is accepted only when the
  result decodes: escaping raw newlines/tabs inside string literals, replacing
  full-width punctuation (，： and curly quotes) outside strings, and cutting
  prose the model wrote *inside* the object after a complete member, then
  closing the delimiters. A cut inside a string is truncation, not prose, and is
  still retried. `parseResponse` reports which repair was used so the retry loop
  can log `[Format Repair]` instead of silently masking a recurring mistake.
- `Truncate`, `CompactHistory`, `TrimHistory`, and `summarize.go` bound model context;
  shortening replay does not replace durable session history. Both compaction
  layers window by **user turn** (a user instruction plus every tool call it
  takes to answer it), never mid-turn by message count, so the model always keeps
  the whole of the task it is in the middle of.

## Boundaries

This package handles messages and protocol, not tool execution or user approval.
It depends on semantic `core` ports, never terminal or storage adapters. It also
parses no definition files and probes no host: `prompts` owns the TOML format and
`hostinfo` owns environment probing, so nothing here shells out.

Known coupling: the protocol functions take `config.UserConfig` (and
`ContextConfig`) wholesale, when they use only streaming, reasoning, and the
context budget. Narrowing that to a small options struct would drop the `config`
edge, but it touches every caller, so it is a deliberate open item rather than an
oversight.

Suggested validation from the repository root (not a live provider call):

```sh
go test ./internal/chat
```

## Keeping the context bounded

Command output is shortened before it goes back to the model: the `[context]`
section's `exec_limit` / `search_limit` cap the bytes, while `head_lines` /
`tail_lines` decide how much of the head and tail survives. The tail is kept on
purpose — errors, exit codes and summaries land at the end of command output.

Every replay first runs one edit that is not about size at all: an assistant turn is
cut back to the action it was accepted from. A model that runs on past its action
writes further actions and, worse, the `[cmd result]` blocks for them — tool output
nobody ran, which would otherwise be replayed as if it were real and would teach the
model to do it again. Anything before the action is kept (a model that says "let me
check X first" has said something useful) and only a first object that decodes as a
known action is trimmed, so a response with the action further in passes through
untouched. The store keeps exactly what the model wrote; only the replay is cut.

Long conversations are then compacted in two layers. The first is deterministic:
the last `keep_turns` **turns** are replayed verbatim — a turn is one user
instruction plus everything the model does to answer it (each assistant reply and
tool observation), so a long turn is never cut mid-task. Once the history reaches
`elide_after_tokens` estimated tokens (unset: half of `summarize_after_tokens`, or
100000 when that is unset too), older command output larger than `elide_min_bytes`
is reduced to its first `elide_head_lines` and last `elide_tail_lines` lines with a
visible marker, so the model knows it was omitted and can re-run the command if it
needs the result.

The estimate is a byte heuristic, not a tokenizer, so it is calibrated from what the
provider reports: the session stores the last request's prompt size next to the
estimate made for that same prompt, and their ratio corrects every later estimate —
the budgets stay stated in provider tokens, and the elision trigger is converted back
into estimate units internally. That way a CJK-heavy or code-heavy session trims and
summarizes at the size its config actually names instead of wherever the heuristic
drifted to.

The trigger is size rather than age. A prompt cache is an exact prefix, so eliding
one old observation — which sits near the front of the history — invalidates every
token after it, the whole recent tail. Gating on the context size keeps a small
session from being rewritten at all, which is where the edit would land closest to
the front and buy the least. Above the budget the front moves in whole batches (an
eighth of the trigger, so 32k tokens by default), so one turn leaving the window
does not rewrite the prompt by itself; the price is that up to a batch of old
output is still replayed verbatim, which with a warm cache costs a tenth of its
size per request.

The second layer is optional and costs one extra model call: with
`summarize_after_tokens` set, once the prompt exceeds that token budget the
oldest turns become one **handoff note** and only the last `keep_turns` turns are
kept verbatim. Summarization uses a plain call — no streaming, no reasoning, no
JSON mode — and the note is written for a successor agent rather than as a
retelling: `GOAL`, `CURRENT` (with how far it got), `DECISIONS` (choice plus a
compressed reason), `STATE` (identifiers verbatim: paths, hosts, versions,
commands, error text), `CONSTRAINTS`, `PROBLEMS`, `OPEN`, `EARLIER`. Its size is
bounded to about a quarter of the span (clamped to 400–4000 words), so it cannot
come back nearly as large as its input; a note the provider cuts at its output
limit is continued once rather than stored half-written.

The prompt no longer has to *remember* what the user asked: `chat.SeedDirectives`
copies the span's user instructions and accepted decisions (the model's own
`reason` on an action the user went along with) into the checkpoint **verbatim**,
ahead of the model's prose. The summarizer is told to refer to them rather than
repeat them, so the ground truth survives even a very terse note. They are
plain-text lines under `USER REQUESTS` / `ACCEPTED DECISIONS`; peer mail and tool
output are not seeded, and one line is capped at 2 KB. When a second compaction
folds an earlier checkpoint into a new one, those seeded lines are carried forward
verbatim rather than re-derived from the new span — the old instructions exist nowhere
else. Trigger it on demand in-session with `/compact`.

Automatic compaction also protects the recent working set **by size**: on top of
`keep_turns`, the verbatim tail reaches at least `keep_tokens` estimated tokens (unset:
a quarter of `summarize_after_tokens`, or of the elision trigger), extending backward by
whole turns. Counting turns alone compacts far too early in the case that matters most —
`keep_turns = 4` plus one pasted 200 KB file reaches the budget with two or three
instructions in flight, and the model is then left holding a paraphrase of the task it
is in the middle of. `/compact` is an explicit instruction to compress now, so it keeps
exactly the configured turns and no floor.

Finally, the span itself is **archived** before it leaves the conversation: the loop
writes its transcript to `<data dir>/context-archive/<session>/compact-<unix>-<bytes>.txt`
(`role.Runtime.ArchiveDir`, supplied locally by `cli` and for served workers through the
optional `runner.ArchiveBackend` port) and the checkpoint ends with an `ARCHIVE:` line
naming that file. Compaction stays lossy on the wire but becomes *reversible*: the model
can `read` the file when a detail in the note is too compressed to act on, instead of
guessing or re-running work — and it costs no tokens until it does. Archiving is best
effort (a failure is a notice, never a skipped checkpoint), and deleting a session removes
its archive directory.

A checkpoint renders in the web UI as its own dashed card (`🗜️ Summary`) whose body is
Markdown; the internal `[conversation summary so far]` label is a heading, not prose.

In both layers user input, assistant replies and answers are never dropped, and
the full transcript stays in the session store — compression only changes what
is *replayed* to the model. An **essential** turn opts out of elision, and the
summarizer is told to preserve its content in full (the transcript handed to it
marks the turn `[ESSENTIAL — preserve this content in full]`). The marker is
per-turn, revocable, and persisted, so mark the instruction or result a later
turn will depend on. (The over-run cut is the one exception to "assistant
replies are never dropped": what is dropped is the part of a reply the loop never
read, not the action it took.)

A summary is also written to the session as a **checkpoint** (a `system` turn of
kind `summary`). Attaching later replays that summary and only the turns after
it, so a long session resumes without re-summarizing — while every original turn
is still on disk (visible in `pai session show`).
