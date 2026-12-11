package main

import (
	"errors"

	"github.com/petertrerotola/monitaurus/internal/engine"
)

// Exit codes the CLI returns, re-exported from the engine so that the contract
// has exactly one definition.
const (
	exitOK      = engine.ExitMatched
	exitRuntime = engine.ExitRuntimeError
	exitUsage   = engine.ExitUsage
)

// exitError carries an explicit exit code out of a command's RunE.
type exitError struct {
	code   int
	err    error
	silent bool
}

func (e *exitError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *exitError) Unwrap() error { return e.err }

// notImplemented is the stub result for a subcommand a later wave owns. It
// exits with the usage code, since asking for a feature this build does not
// have is a usage problem, not a runtime failure.
func notImplemented(name string) error {
	return &exitError{
		code: exitUsage,
		err:  errors.New(name + ": not implemented in this build"),
	}
}

// exitCodeFor maps an error returned from the command tree to a process exit
// code.
func exitCodeFor(err error) int {
	if err == nil {
		return exitOK
	}
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	if errors.Is(err, engine.ErrUsage) {
		return exitUsage
	}
	return exitRuntime
}

// isSilent reports whether the error's message has already been printed.
func isSilent(err error) bool {
	var ee *exitError
	return errors.As(err, &ee) && ee.silent
}
