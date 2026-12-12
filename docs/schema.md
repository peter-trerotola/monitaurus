---
layout: default
title: Wire format
---

# The monitaurus wire format

Everything monitaurus reports is NDJSON: one JSON object per line, one line per
event. Event-stream kinds (`open`, `match`, `keepalive`, `done`) go to stdout.
Diagnostic kinds (`log`, `error`) go to stderr. That split is the whole reason
stdout can be piped into a parser while a human still watches the noise.

## The additive-only promise

Only `event` and `ts` are ever present on every line. Every other field is
omitted when empty.

A future release may **add** a field or an `event` kind. It will never remove a
field, rename one, change the type of one, or make a previously optional field
mandatory. Consumers must therefore:

- ignore fields they do not recognise, and
- tolerate an unrecognised `event` value rather than failing on it.

Writing `jq -r 'select(.event == "match") | .payload'` is safe forever. Writing
a strict schema validator that rejects unknown keys is not.

### What the promise does not cover

The promise is about the **shape** of an event, not about the set of sources
that can produce one. A release may remove a source, and that is a breaking
change announced as one, with a major version behind it — the `source` field
is still a string, still present on every `match`, and a consumer that reads it
as a string keeps working. It is only a consumer that *enumerates* the legal
values of `source` that can break, which is why `monitaurus sources` is the
authority on that set rather than this document.

**v2.0.0 removed the `slack` source.** Slack is waited on through the `mcp`
source now, which reaches it — and every other service with an MCP server —
through one uniform surface, with no custom Slack app to create. A `match`
produced by that path carries `"source":"mcp"` and a `target` of
`tool@server`. `monitaurus wait slack` still exists as a signpost: it exits 2
and names the replacement. See
[the cookbook](cookbook.md#wait-on-any-mcp-server) for the migration.

## Field reference

| Field | Type | On which kinds | Meaning |
| --- | --- | --- | --- |
| `event` | string | all | The discriminator: `open`, `match`, `keepalive`, `done`, `log`, `error`. Always present. |
| `ts` | string | all | When the event was produced, RFC 3339 with nanoseconds, always UTC. Always present. |
| `seq` | number | `match` | Monotonic sequence number, from 1. The only kind that carries one; it is what `--ack N` acknowledges. |
| `replay` | bool | `match` | `true` when this event was produced by an earlier run and is being re-emitted from persisted state. Absent means `false`. |
| `condition` | string | `open`, `match`, `error` | On `match`, the condition's name (`--name`, or `default`). On `open`, every declared condition name joined by commas. |
| `source` | string | `match` | The source kind that observed it, as listed by `monitaurus sources`. |
| `target` | string | `match` | The specific thing observed: the file path, the command line, the URL, the channel. |
| `matched` | object | `match` | Which conditions this observation satisfied, as condition name → `"true"`. A single-condition run reports `{"default":"true"}`. |
| `extracted` | object | `match`, `error` | Named values pulled out of the observation by `--extract`, plus the engine-owned keys below. All values are strings. |
| `payload` | any | `match` | The observed body: the parsed JSON when the body was JSON, a JSON string otherwise. Omitted for a body-less observation, and replaced by a truncation marker past the payload ceiling. |
| `message` | string | `log`, `error` | Human-readable diagnostic text. |
| `exit_code` | number | `done` | The process exit status. Always emitted on `done`, including the value `0`. |
| `reason` | string | `done` | Why the run finished: `matched`, `timeout`, `timeout (state kept, resumable)`, `canceled`, or an error string. |

### Engine-owned `extracted` keys

These names are reserved. A matcher that extracts a value under one of them is
overwritten, and their meaning is part of the contract.

| Key | On | Meaning |
| --- | --- | --- |
| `batch_size` | `match` | How many match events this debounced batch contains. |
| `batch_index` | `match` | This event's zero-based position inside its batch. |
| `batch_id` | `match` | Batch identifier, counting from 1 within a run. |
| `attempt` | `error` | Consecutive-failure count for a retrying source, from 1. |
| `retry_in` | `error` | Backoff delay before the next start, as a Go duration string. |
| `retry_in_ms` | `error` | The same delay in whole milliseconds. |
| `status` | `match` | Set by `--status`: the HTTP status (or process exit code) the matcher saw. |
| `target` | `match` | Set by `--glob`: the observation target the glob matched. |

### The `mcp` source's payload

A `match` from the `mcp` source is one `tools/call` result. Its `payload` is
the tool's `structuredContent` when the server sent any, and otherwise the
tool's text content — passed through byte for byte when that text is itself
JSON, which is what most servers return. A tool that reports failure (MCP's
`isError`) produces an ordinary `match`, not an `error`: it is an observation,
and the matcher decides what it means, exactly as a non-zero exit is for the
`exec` source.

`target` is `tool@server`, where the server is the name it reported at
`initialize`.

`--extract name=expr` adds your own keys alongside these. The expression is
written in the host matcher's language: a jq expression with `--jq`, a capture
group's name or index with `--regex`, a CSS selector (optionally `@attr`) with
`--css`, a JSONPath expression with `--jsonpath`. The `--glob` and `--status`
matchers have no expression language and reject extractors at compile time — if
those are the only matchers on the condition, a match-everything regex carries
the extractors instead, so `--extract` works on its own.

### Payload truncation

A payload is capped at 64 KiB by default, or at `--max-payload` bytes. An
oversized payload is replaced — so the line stays valid JSON — by a marker:

```json
{"truncated":true,"bytes":194000,"preview":"{\"items\":[{\"id\":1,..."}
```

`bytes` is the original size; `preview` is a UTF-8-safe prefix of at most half
the ceiling.

## Exit codes

The exit code is the contract. A shell script or an agent branches on it
without parsing anything.

| Code | Name | Meaning |
| --- | --- | --- |
| 0 | matched | The wait was satisfied, or `watch` was stopped by SIGINT/SIGTERM and flushed cleanly. |
| 1 | runtime error | Something failed that was neither your configuration nor a source giving up — in practice, a stream monitaurus could not write to. |
| 2 | usage | The invocation or the configuration was invalid. **Nothing was observed.** A bad flag, an unparseable config, a matcher that will not compile, a credential that will not resolve, and a source this build does not have all land here. |
| 3 | source fatal | A source reported an unrecoverable failure: credentials the server refused twice, a target whose parent directory does not exist, a command that cannot be started. Retrying is futile. |
| 75 | resumable timeout | The run timed out with `--resumable` set. Run state was kept on disk; resume with the same `--run-id`. Mirrors `EX_TEMPFAIL` from `sysexits.h`. |
| 124 | timeout | The run timed out and no state was kept. Matches `timeout(1)`. |

A retryable failure is *not* an exit code. A refused connection produces an
`error` line on stderr, a backoff, and another attempt; the run still ends in 0
or 124 depending on whether the target eventually answered:

```console
$ monitaurus wait http --url http://127.0.0.1:1/x --status 200 --timeout 2s
{"event":"open","ts":"2026-12-11T03:50:02.912125Z","condition":"default"}
{"event":"done","ts":"2026-12-11T03:50:04.914427Z","exit_code":124,"reason":"timeout"}
$ echo $?
124
```

with, on stderr:

```json
{"event":"error","ts":"2026-12-11T03:50:02.912881Z","condition":"default","extracted":{"attempt":"1","retry_in":"106.253411ms","retry_in_ms":"106"},"message":"condition \"default\" failed (attempt 1), retrying in 106.253411ms: httpsrc: GET http://127.0.0.1:1/x: Get \"http://127.0.0.1:1/x\": dial tcp 127.0.0.1:1: connect: connection refused"}
```

## `seq`, `--ack` and replay

Delivery is at-least-once with an acknowledgement cursor. The guarantee is that
a crash costs you a duplicate, never a lost event.

A run keeps state on disk when it is given `--run-id`, `--resumable` or
`--ack`. State lives in `$XDG_STATE_HOME/monitaurus/<run-id>.json`, falling
back to `~/.local/state/monitaurus/`. For every match the store assigns the
next `seq`, appends the event to the unacknowledged list and fsyncs **before**
the line is written to stdout. On the next run with the same `--run-id`,
anything still unacknowledged is re-emitted with `"replay":true`, and you
collapse the duplicate by passing back the highest `seq` you actually
processed.

### A worked example

A resumable run that finds nothing keeps its state and exits 75:

```console
$ monitaurus wait file --path /tmp/r.log --regex 'READY' --resumable --run-id demo-1 --timeout 2s
{"event":"open","ts":"2026-12-11T03:50:38.243275Z","condition":"default"}
{"event":"done","ts":"2026-12-11T03:50:40.245653Z","exit_code":75,"reason":"timeout (state kept, resumable)"}
$ echo $?
75
```

Resume it with the same id. This time the line appears, so `seq` 1 is assigned,
checkpointed and printed:

```console
$ monitaurus wait file --path /tmp/r.log --regex 'READY' --resumable --run-id demo-1 --timeout 5s
{"event":"open","ts":"2026-12-11T03:50:40.270204Z","condition":"default"}
{"event":"match","ts":"2026-12-11T03:50:41.297905Z","seq":1,"condition":"default","source":"file","target":"/tmp/r.log","matched":{"default":"true"},"payload":"READY"}
{"event":"done","ts":"2026-12-11T03:50:41.314781Z","exit_code":0,"reason":"matched"}
```

The state file now holds `seq` 1 as unacknowledged:

```json
{"version":1,"run_id":"demo-1","last_seq":1,"acked":0,"unacked":[{"event":"match","ts":"2026-12-11T03:50:41.297905Z","seq":1,"condition":"default","source":"file","target":"/tmp/r.log","matched":{"default":"true"},"payload":"READY"}],"updated_at":"2026-12-11T03:50:41.29793Z"}
```

Pretend the consumer died before reading that line. The next run with the same
id replays it, before observing anything new:

```console
$ monitaurus wait file --path /tmp/r.log --regex 'NEVER' --resumable --run-id demo-1 --timeout 2s
{"event":"open","ts":"2026-12-11T03:50:41.340634Z","condition":"default"}
{"event":"match","ts":"2026-12-11T03:50:41.297905Z","seq":1,"replay":true,"condition":"default","source":"file","target":"/tmp/r.log","matched":{"default":"true"},"payload":"READY"}
{"event":"done","ts":"2026-12-11T03:50:43.342629Z","exit_code":75,"reason":"timeout (state kept, resumable)"}
```

Note that `ts` on a replayed event is the *original* timestamp, not the time of
the replay. Now acknowledge it, and the replay stops for good:

```console
$ monitaurus wait file --path /tmp/r.log --regex 'NEVER' --resumable --run-id demo-1 --ack 1 --timeout 2s
{"event":"open","ts":"2026-12-11T03:50:43.355861Z","condition":"default"}
{"event":"done","ts":"2026-12-11T03:50:45.372154Z","exit_code":75,"reason":"timeout (state kept, resumable)"}
```

Rules worth knowing:

- `--ack N` acknowledges *everything* up to and including `N`. Acking at or
  below the current cursor is a no-op, so retrying an ack is safe.
- A run that is **not** `--resumable` and ends in exit 0 deletes its state
  file. A `--resumable` run keeps it even after a match, which is why the
  example above still replays — acknowledge what you consumed.
- A non-resumable run that times out also deletes its state file, which is
  what makes 124 and 75 genuinely different codes.
- Sequence numbers are per run id. A run with no state store numbers its
  matches in memory from 1 and forgets them on exit.

## Across-run dedupe

When a run keeps state, every observation whose source gave it an identifier —
a message id, an ETag, a commit SHA — is remembered permanently in the state
file's `seen` list. A resumed run never re-delivers one. Observations without
an identifier are not deduped this way: a source that cannot name what it saw
has opted out.

## Debounce

`--debounce <duration>` turns on throttle-collect batching. The model is
watchexec's:

1. The first observation from a condition opens a window.
2. Everything that condition produces inside the window is collected, not
   evaluated.
3. When the window closes, the whole batch is matched and delivered as a unit.

A file written in two chunks therefore fires once rather than twice. Every
match event in a delivered batch carries `batch_size`, `batch_index` and
`batch_id` in `extracted`, so a consumer can reassemble the unit.

A batch is delivered whole: the run's satisfaction (`--count`, `--any`/`--all`)
is re-checked only after every event in the batch has been written, so
`--count` can be overshot by at most one batch. Debounce windows are measured
on the engine's clock; it never sleeps outside them.

## Within-run dedupe

Independently of the state store, the engine can suppress an observation it
already emitted recently. The key is `(source, id)`, or `(source,
sha256(body))` when the source did not identify the observation; entries expire
once the window passes, so a genuinely recurring event is still reported.

This is a sliding in-memory window, complementary to the permanent across-run
dedupe above: the store is consulted first. It is engine-level machinery with
no `wait`/`watch` flag of its own in this build — the state store's permanent
dedupe is what a CLI run gets.

## Conditions, counts and modes

- `--count N` requires N matches before `wait` exits 0.
- `--any` ends the run as soon as one condition matches; `--all` requires every
  declared condition to have matched at least once. They are mutually
  exclusive, and a config document's `defaults.mode` says the same thing.
- A config file with no explicit mode defaults to `all`.
- `watch` never satisfies itself by counting: it streams every match and ends
  only on a signal or a timeout.

## `keepalive`

`--keepalive <duration>` emits `{"event":"keepalive","ts":...}` whenever that
long passes with nothing written to the event stream. Any real event resets the
cadence, so the interval measures silence rather than wall time. It is how a
consumer tells a live wait from a hung one. Diagnostics on stderr do not reset
it.
