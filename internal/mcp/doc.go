// Package mcp exposes monitaurus as a Model Context Protocol server, so an
// agent can call `wait` as a tool instead of shelling out to the binary.
//
// The server speaks JSON-RPC 2.0 over stdio with newline-delimited messages,
// which is what the MCP stdio transport prescribes: one JSON object per line,
// no framing headers. It implements the lifecycle (initialize, the
// initialized notification, ping) and the tools surface (tools/list,
// tools/call). Unknown notifications are ignored, as the specification
// requires; an unknown method is answered with -32601.
//
// Four tools wrap one engine run each:
//
//	watch_start   start a run from an inline condition or a config document
//	watch_result  report a run's status and the match events it produced
//	watch_cancel  cancel a run and report how it ended
//	watch_list    list every run this session started
//
// The package deliberately knows nothing about how a run is assembled from a
// document: the command layer injects a [RunFunc] that walks the same
// config -> secrets -> matchers -> sources path the CLI does, which is both
// what keeps secret resolution and redaction identical to `monitaurus wait`
// and what keeps the import graph pointing one way (see internal/arch).
package mcp
