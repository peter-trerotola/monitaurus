# monitaurus

`monitaurus` is a single-binary Go CLI that lets AI agents wait for external
events without burning tokens. Instead of polling an API in a loop — paying for
every turn of the loop in context and latency — an agent shells out to
`monitaurus wait` once, blocks until a condition is actually satisfied (an HTTP
endpoint returns the right JSON, a file appears, a websocket pushes a message, a
CI run goes green), and gets back a compact NDJSON event describing exactly what
happened. The agent spends tokens on the answer, not on the waiting.

> **Under construction.** This repository is spec-driven: the type contracts,
> event envelope, state-store semantics, and exit-code table are frozen first,
> and implementations land behind them wave by wave. Most subcommands are
> currently stubs that exit with code 2 (`not implemented`). Interfaces in
> `internal/source` and `internal/match` are stable; everything else should be
> considered in flux until the first tagged release.

## Exit codes

| Code | Meaning |
| ---- | ------------------------------------------------ |
| 0    | Condition matched, or clean shutdown |
| 1    | Runtime error |
| 2    | Usage or configuration error |
| 3    | Source reported a fatal (unrecoverable) error |
| 75   | Timeout in resumable mode — run state was kept |
| 124  | Timeout |

## License

MIT. See [LICENSE](LICENSE).
