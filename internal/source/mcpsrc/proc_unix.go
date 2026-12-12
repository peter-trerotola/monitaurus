//go:build unix

package mcpsrc

// baseEnvKeys is the minimal environment every stdio server gets before
// [Config.EnvPass] and [Config.Env] are added. An MCP server is usually a
// script run through a launcher — npx, uvx, python — so PATH and HOME are not
// optional the way they nearly are for a bare command.
var baseEnvKeys = []string{"PATH", "HOME", "TMPDIR", "LANG", "SHELL"}

// shellArgv wraps a server command line for execution.
func shellArgv(cmd string) []string { return []string{"/bin/sh", "-c", cmd} }
