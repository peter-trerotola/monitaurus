package main

import (
	"runtime"
	"runtime/debug"

	"github.com/spf13/cobra"
)

// Version is the build's version string. It is overwritten at release time
// with -ldflags "-X main.Version=vX.Y.Z"; a source build reports the module
// version the Go toolchain recorded, or "dev".
var Version = ""

func version() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "monitaurus",
		Short: "Wait for external events without burning agent tokens",
		Long: "monitaurus blocks until something happens in the outside world — an HTTP\n" +
			"endpoint answers, a file appears, a websocket pushes a message — and then\n" +
			"reports what happened as a single NDJSON event. An agent pays for the\n" +
			"answer instead of paying for a polling loop.",
		SilenceUsage:  true,
		SilenceErrors: true,
		// Running the bare command with no subcommand is a usage error.
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = cmd.Help()
			return &exitError{code: exitUsage, silent: true}
		},
	}

	// A malformed flag is a usage problem, not a runtime one. Children
	// inherit this func, so it covers the whole tree.
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &exitError{code: exitUsage, err: err}
	})

	root.PersistentFlags().Bool("json", true, "emit NDJSON events on stdout")
	root.PersistentFlags().Bool("quiet", false, "suppress diagnostic output on stderr")

	root.AddCommand(
		newWaitCmd(),
		newWatchCmd(),
		newCheckCmd(),
		newSourcesCmd(),
		newHookCmd(),
		newServeCmd(),
		newVersionCmd(),
	)
	return root
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the monitaurus version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.Printf("monitaurus %s %s/%s %s\n",
				version(), runtime.GOOS, runtime.GOARCH, runtime.Version())
			return nil
		},
	}
}
