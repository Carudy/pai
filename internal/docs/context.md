# Context and compaction

The model has a finite context window, so PAI bounds what it sends.

## What is in a request

The head, the history, an optional situation block (for persistent sessions,
listing what woke them), and the tail. The head and tail are described in
`pai docs concepts`.

## Bounding

Long tool output is elided in the middle, keeping the head and tail of the
output so the beginning and the end stay readable. Older turns are not dropped
silently: when the conversation grows past the compaction threshold it is
summarized into a checkpoint and a recent tail of turns is kept verbatim.

## Knobs

All under `[context]` in `config.toml`; `pai config list` shows the effective
values:

- `summarize_after_tokens` — when the running context is estimated to exceed
  this, compaction runs.
- `keep_tokens` — how much recent history is kept after compaction (as a
  floor; the budget scales it for large windows).
- `elide_min_bytes`, `elide_head_lines`, `elide_tail_lines` — when and how much
  of a long observation is elided.
- `search_limit` — the output budget for a web/paper search.

A session can also have its own compaction threshold, set per session (0 means
never compact automatically).

## Compacting now

You can compact a session on demand (the web UI's "Compress now", or the
relevant command). Compaction costs a model call and loses detail from the
summarized region, so it is not automatic on every turn.

## Inspecting

The web UI's context panel and `pai session` show the current estimate and the
cards that make up a request, so you can see what the model actually receives.
