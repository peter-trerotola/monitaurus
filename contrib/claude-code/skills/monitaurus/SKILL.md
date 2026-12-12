---
name: monitaurus
description: Wait for an external event — a CI run finishing, a PR review, a deploy going green, a log line, a Slack or Linear update via its MCP server, an HTTP endpoint changing — without polling in a loop. Use whenever you would otherwise sleep-and-check, poll an API repeatedly, or schedule a blind wakeup.
---

# Waiting for events with monitaurus

Never write `while … sleep … done` polling loops — every check burns a tool
call and tokens, and this plugin's PreToolUse hook will refuse the command
anyway. Run `monitaurus wait` as a **background Bash** command instead: it
blocks as a subprocess costing zero tokens, and the harness wakes you when
it exits.

## The pattern

0. **Prove the filter before you wait — always.** An untested matcher is the
   #1 real-world failure: the wait sits silent for the whole `--timeout`,
   and you discover the filter was wrong only when it expires. Before any
   `wait`, run the same matcher flags through `monitaurus match` against a
   sample that SHOULD match (and, when cheap, one that shouldn't) and
   require exit 0 before proceeding — see "Test your filter first" below.
   Skip this only when the filter is trivially literal (a fixed string you
   can see in a sample you already have).

1. Optionally record the wait so the Stop hook keeps the turn alive:

   ```
   monitaurus hook register --run-id deploy-done --note "waiting for deploy" --deadline 30m
   ```

2. Start the wait with `run_in_background: true` on the Bash tool:

   ```
   monitaurus wait http --url https://api.example.com/status --jq '.state == "done"' --interval 15s --timeout 30m
   ```

3. When it exits, branch on the exit code, then parse the **last stdout
   line** (NDJSON; the `match` event carries `extracted` fields):

   | Exit | Meaning | Do |
   | --- | --- | --- |
   | 0 | matched | read the final `match` line, continue the task |
   | 3 | source fatal (bad auth, missing repo/path) | fix the command, don't retry blindly |
   | 75 | resumable timeout | rerun with the same `--run-id` to continue |
   | 124 | timeout, no match | report that the event never happened |
   | 2 | your flags/config were wrong | read stderr, fix the invocation |

4. Acknowledge so the Stop hook releases the turn:

   ```
   monitaurus hook ack --run-id deploy-done
   ```

## Test your filter first

**This is step 0, not a nicety.** A wrong `--jq` or `--regex` costs you the
entire timeout before you find out — the wait doesn't error, it just never
matches. Get one sample of the payload (run the probe command once, curl the
endpoint once, take a line from the log) and prove the filter against it:
`match` takes the same matcher flags as `wait` and answers immediately. A
filter that has never printed `"matched":true` against a real sample does not
go into a `wait`. When the matching case hasn't happened yet (e.g. waiting
for `state=="done"` while it's `"running"`), prove the filter against a
hand-constructed sample of the expected payload shape — and prove the
current payload does NOT match, which catches inverted logic too.

```
monitaurus match --jq '.state == "done"' --extract version=.version
monitaurus match --regex 'ERROR|panic' --input /tmp/app.log
monitaurus match --status 2xx --meta status=503
monitaurus match --glob '**/*.log' --target /var/log/app/app.log
monitaurus match -c checks.yaml --name checks-green
```

The sample body comes from stdin or `--input FILE`, so piping works:
`gh pr checks 42 --json state | monitaurus match --jq 'all(.[]; .state=="SUCCESS")'`.

One verdict line goes to stdout — `{"matched":true,"extracted":{…}}` — and the
exit code is the answer: **0 matched, 1 did not match, 2 the pattern would not
compile** (the message says which one and why). Paste the filter that printed
`"matched":true` straight into your `wait`.

## One-liners per source

```
monitaurus wait file --path server.log --regex 'ERROR|panic' --timeout 10m
monitaurus wait exec --cmd 'gh pr checks 42 --json state' --jq '.[] | select(.state=="FAILURE")' --interval 30s
monitaurus wait github --repo acme/api --event checks --pr 42 --timeout 20m
monitaurus wait sse --url https://ntfy.sh/mytopic/sse --regex deployed --timeout 1h
monitaurus wait ws --url wss://events.example.com/feed --send '{"op":"subscribe"}' --jq '.type=="alert"'
monitaurus wait mcp --server-cmd 'npx -y slack-mcp-server' --env SLACK_MCP_XOXP_TOKEN=env:SLACK_MCP_XOXP_TOKEN --tool get_channel_history --args '{"channel_id":"C0123ABCD"}' --jq 'any(.messages[]?.text; test("(?i)ship it"))' --timeout 1h
monitaurus watch file --path app.log --regex ERROR
```

`watch` streams every match until stopped; `wait` exits on the first (or
`--count N`).

## Wait on any MCP server

The `mcp` source is the widest one: it calls a tool on any MCP server every
`--interval` and treats the result as an observation. If a service has an MCP
server — Slack, Linear, Jira, Sentry, Grafana, GitHub, Postgres — you can wait
on it without a new source. Name the server one of three ways:

```
--server-cmd 'npx -y linear-mcp-server'      # start it locally, speak stdio
--url https://mcp.example.com/mcp            # a streamable-http endpoint
--config-ref ~/.claude.json#linear           # reuse a server you already have
```

`--config-ref <file>#<server>` is usually the shortest path: it reads the entry
out of `~/.claude.json`, a project's `.mcp.json` or `~/.cursor/mcp.json`, so
the command and its environment are not described twice. One exception, stated
plainly rather than failed later: a **claude.ai remote connector** cannot be
waited on, because it authenticates with an interactive OAuth flow. Use a local
server or a token-authenticated endpoint for that service instead.

The payload is the tool's `structuredContent`, or its text when that is JSON —
so write `--jq` against the tool's documented output. A tool that reports
failure is a match, not an error; the matcher decides. A missing tool, bad
`--args` or a twice-refused credential ends the run (exit 3) and the message
says which.

Prove the filter first, as always: run the tool once by hand, save the result,
and `monitaurus match --jq '…' < result.json`.

> The `slack` source was removed in v2. `monitaurus wait slack` now exits 2 and
> points here.

## Rules

- **Never put a literal token in a command** — your own transcript leaks it.
  Use credential references: `--token env:GITHUB_TOKEN`,
  `--token 'cmd:gh auth token'`, `--token file:~/.secrets/api-token`. The same
  rule covers `--env NAME=env:NAME` for an MCP server: a literal is refused.
- Multiple conditions: write a YAML/JSON config and run
  `monitaurus wait -c checks.yaml --any` (first to fire wins) or `--all`.
  Validate with `monitaurus check -c checks.yaml` first.
- `monitaurus sources` lists every source and its flags as JSON.
- Deep recipes live in the repo's `docs/cookbook.md`; an MCP surface
  (`monitaurus serve`) exists for harnesses that prefer tools over Bash.
