---
layout: default
title: Home
---

# monitaurus

**🦖 The dinosaur that eats everything and spits out only what you want.**
monitaurus devours every event stream it can reach — http, files, commands,
sse, websockets, grpc, MCP tools, github — and emits only the events that match, as
NDJSON.

It is a single static Go binary that blocks until something happens in the
outside world — an HTTP endpoint answers, a file grows a line, a stream pushes a
message — and then reports what happened as one line. An agent pays for the
answer instead of paying for a polling loop.

## The 10-second demo

Wait for a line to appear in a log file:

```console
$ monitaurus wait file --path /tmp/app.log --regex 'ERROR' --timeout 10m
{"event":"open","ts":"2026-12-11T03:49:24.858496Z","condition":"default"}
{"event":"match","ts":"2026-12-11T03:49:26.194549Z","seq":1,"condition":"default","source":"file","target":"/tmp/app.log","matched":{"default":"true"},"payload":"ERROR boom"}
{"event":"done","ts":"2026-12-11T03:49:26.194597Z","exit_code":0,"reason":"matched"}
$ echo $?
0
```

One process, one answer, one line to parse. On timeout the exit code is 124 and
nothing else changes about how you read it.

> **Measured, not promised:** in a head-to-head benchmark, a Claude agent that
> polled for a 45-second deploy spent **5.1× the input tokens and 2.4× the
> dollars** of an identical agent using one `monitaurus wait` — and the gap
> grows linearly with wait time (≈30× at a 30-minute wait). The numbers,
> methodology, and caveats: [Why monitaurus]({{ "/why.html" | relative_url }}).

## Install

```sh
go install github.com/peter-trerotola/monitaurus/cmd/monitaurus@latest
monitaurus version
```

```sh
# Docker, multi-arch, built from scratch
docker run --rm ghcr.io/peter-trerotola/monitaurus:latest version
```

Release archives for linux, macOS (universal) and Windows on amd64 and arm64,
plus `.deb` and `.rpm` packages, are attached to
[every release](https://github.com/peter-trerotola/monitaurus/releases/latest).

```sh
# Homebrew (macOS)
brew install peter-trerotola/monitaurus/monitaurus
```

## Use with Claude Code

The binary carries its own agent guide. Install it as a Claude Code skill
with one command:

```sh
monitaurus skill install
```

That writes the guide to `~/.claude/skills/monitaurus/`, where Claude Code
finds it in every project; `monitaurus skill` prints it to read first, and
`--force` refreshes it after an upgrade. The full plugin — the skill plus a
Stop hook that keeps the agent's turn alive during a wait and a PreToolUse
hook that refuses hand-rolled polling loops — lives in
[contrib/claude-code](https://github.com/peter-trerotola/monitaurus/tree/main/contrib/claude-code).

## Read next

- **[Cookbook](cookbook.md)** — a copy-paste recipe per source/matcher pairing,
  with the output each one produces. Every recipe here is executed by the test
  suite, so none of them can quietly stop working.
- **[Wire format](schema.md)** — the full event envelope field reference, the
  exit-code contract, `--ack` replay semantics, debounce and dedup.
- **[Credentials and secrets](security.md)** — why no credential is ever an argv
  element, the credential reference schemes, and what redaction covers.

## The eight sources

| Source | Target |
| --- | --- |
| `file` | path, directory or `**` glob |
| `exec` | command line, re-run each `--interval` |
| `http` | URL, polled each `--interval` |
| `sse` | event-stream URL |
| `ws` | `ws`/`wss` URL |
| `grpc` | `addr` plus `pkg.Service/Method` |
| `mcp` | `tool@server`, called each `--interval` |
| `github` | `owner/name` plus an event |

`monitaurus sources` prints the same list as JSON, generated from the flag
definitions themselves, and is the authority if any documentation and the
binary ever disagree.

---

Source, issues and releases: **[github.com/peter-trerotola/monitaurus](https://github.com/peter-trerotola/monitaurus)**.
MIT licensed. Contributions welcome — see
[CONTRIBUTING.md](https://github.com/peter-trerotola/monitaurus/blob/main/CONTRIBUTING.md).
