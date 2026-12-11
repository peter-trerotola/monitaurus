// Command monitaurus waits for external events so that an AI agent does not
// have to poll for them.
//
// Wave 0 ships the command tree and the exit-code contract; every subcommand
// but `version` is a stub that exits 2.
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
