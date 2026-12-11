// Command monitaurus waits for external events so that an AI agent does not
// have to poll for them.
//
// The command tree is:
//
//	monitaurus wait  <file|exec|http|sse> [flags]   block until a condition holds
//	monitaurus watch <file|exec|http|sse> [flags]   stream every match until stopped
//	monitaurus wait|watch -c <file>                 the same, from a document
//	monitaurus check -c <file>                      validate a document
//	monitaurus sources                              list the compiled-in sources
//	monitaurus version
//
// Events are NDJSON on stdout and nothing else is; diagnostics are NDJSON on
// stderr, and --quiet silences them. The exit code is the answer a script
// branches on: 0 matched or stopped cleanly, 1 runtime failure, 2 usage or
// configuration, 3 a source gave up, 75 resumable timeout, 124 timeout.
//
// `hook` and `serve` are still stubs and exit 2.
package main

import (
	"fmt"
	"os"
)

func main() {
	os.Exit(run())
}

func run() int {
	cmd := newRootCmd()
	cmd.SetOut(os.Stdout)
	cmd.SetErr(os.Stderr)

	err := cmd.Execute()
	if err == nil {
		return exitOK
	}
	// Cobra has already printed usage errors it detected itself; print
	// anything else before translating it to an exit code.
	if !isSilent(err) {
		fmt.Fprintln(os.Stderr, "monitaurus:", err)
	}
	return exitCodeFor(err)
}
