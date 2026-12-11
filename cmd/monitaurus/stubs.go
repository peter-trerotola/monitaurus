package main

import "github.com/spf13/cobra"

// Each subcommand below is a stub: the flag surface and help text are frozen
// here in wave 0 so that scripts and docs can be written against them, while
// the implementations land in later waves. A stub exits 2.

func newWaitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "wait [flags] <condition>...",
		Short: "Block until a condition is satisfied, then print one event",
		RunE: func(*cobra.Command, []string) error {
			return notImplemented("wait")
		},
	}
	f := cmd.Flags()
	f.Duration("timeout", 0, "give up after this long (0 waits forever)")
	f.String("mode", "any", `satisfy on the first condition ("any") or on all of them ("all")`)
	f.Int("count", 1, "number of matches required before exiting")
	f.Int("ack", 0, "acknowledge persisted events up to this sequence number")
	f.String("run-id", "", "resume the run with this id")
	f.Bool("resumable", false, "keep run state on timeout and exit 75")
	f.Duration("keepalive", 0, "emit a keepalive event on this cadence (0 disables)")
	return cmd
}

func newWatchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "watch [flags] <condition>...",
		Short: "Stream every match instead of exiting on the first",
		RunE: func(*cobra.Command, []string) error {
			return notImplemented("watch")
		},
	}
	cmd.Flags().Duration("timeout", 0, "give up after this long (0 waits forever)")
	cmd.Flags().Duration("keepalive", 0, "emit a keepalive event on this cadence (0 disables)")
	return cmd
}

func newCheckCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check [flags] <condition>...",
		Short: "Evaluate a condition once and report whether it holds",
		RunE: func(*cobra.Command, []string) error {
			return notImplemented("check")
		},
	}
	return cmd
}

func newSourcesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sources",
		Short: "List the available sources and matchers",
		RunE: func(*cobra.Command, []string) error {
			return notImplemented("sources")
		},
	}
	return cmd
}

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
