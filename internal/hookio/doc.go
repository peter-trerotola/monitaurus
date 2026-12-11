// Package hookio implements the agent-hook transport: reading a hook request
// from stdin, writing a hook response to stdout, and the small amount of
// framing that sits between monitaurus and an agent runtime's hook protocol.
//
// Wave 0 reserves the package and its position in the import graph. The
// framing types land with the `monitaurus hook` subcommand in a later wave.
package hookio
