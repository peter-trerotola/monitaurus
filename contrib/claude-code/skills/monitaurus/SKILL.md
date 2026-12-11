---
name: monitaurus
description: Wait for an external event — a CI run finishing, a PR review, a deploy going green, a log line, a Slack message, an HTTP endpoint changing — without polling in a loop. Use whenever you would otherwise sleep-and-check, poll an API repeatedly, or schedule a blind wakeup.
---

# Waiting for events with monitaurus

Never write `while … sleep … done` polling loops — every check burns a tool
call and tokens, and this plugin's PreToolUse hook will refuse the command
anyway. Run `monitaurus wait` as a **background Bash** command instead: it
blocks as a subprocess costing zero tokens, and the harness wakes you when
it exits.

## The pattern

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

## One-liners per source

```
monitaurus wait file --path server.log --regex 'ERROR|panic' --timeout 10m
monitaurus wait exec --cmd 'gh pr checks 42 --json state' --jq '.[] | select(.state=="FAILURE")' --interval 30s
monitaurus wait github --repo acme/api --event checks --pr 42 --timeout 20m
monitaurus wait sse --url https://ntfy.sh/mytopic/sse --regex deployed --timeout 1h
monitaurus wait ws --url wss://events.example.com/feed --send '{"op":"subscribe"}' --jq '.type=="alert"'
monitaurus wait slack --channel deploys --regex 'released' --timeout 1h
monitaurus watch file --path app.log --regex ERROR
```

`watch` streams every match until stopped; `wait` exits on the first (or
`--count N`).

## Rules

- **Never put a literal token in a command** — your own transcript leaks it.
  Use credential references: `--token env:GITHUB_TOKEN`,
  `--token 'cmd:gh auth token'`, `--token file:~/.secrets/slack`.
- Multiple conditions: write a YAML/JSON config and run
  `monitaurus wait -c checks.yaml --any` (first to fire wins) or `--all`.
  Validate with `monitaurus check -c checks.yaml` first.
- `monitaurus sources` lists every source and its flags as JSON.
- Deep recipes live in the repo's `docs/cookbook.md`; an MCP surface
  (`monitaurus serve`) exists for harnesses that prefer tools over Bash.
