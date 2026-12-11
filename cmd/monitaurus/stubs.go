package main

import "github.com/spf13/cobra"

// The subcommands below are stubs: the flag surface and help text are frozen
// so that scripts and docs can be written against them, while the
// implementations land in a later wave. A stub exits 2.

func newHookCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hook",
		Short: "Run as an agent hook, reading a request on stdin",
		RunE: func(*cobra.Command, []string) error {
			return notImplemented("hook")
		},
	}
	return cmd
}

func newServeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve monitaurus as a Model Context Protocol server",
		RunE: func(*cobra.Command, []string) error {
			return notImplemented("serve")
		},
	}
	cmd.Flags().String("transport", "stdio", `MCP transport ("stdio")`)
	return cmd
}
