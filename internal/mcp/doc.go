// Package mcp exposes monitaurus as a Model Context Protocol server, so an
// agent can call `wait` as a tool instead of shelling out to the binary.
//
// Wave 0 reserves the package and its position in the import graph. The server
// implementation lands with the `monitaurus serve` subcommand in a later wave.
package mcp
