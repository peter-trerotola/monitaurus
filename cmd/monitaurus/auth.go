package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zalando/go-keyring"

	"github.com/peter-trerotola/monitaurus/internal/authwiz"
	"github.com/peter-trerotola/monitaurus/internal/secret"
)

// Keychain keys the Slack credentials are stored under, inside
// [secret.Service]. They are referred to from a condition as
// `keychain:monitaurus/slack-bot`.
const (
	slackBotKey = "slack-bot"
	slackAppKey = "slack-app"
)

// authOpts carries the `auth slack` flags.
type authOpts struct {
	apiURL  string
	noStore bool
}

func newAuthCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Set up the credentials a source needs",
		Long: "auth walks through creating the application a source authenticates as,\n" +
			"stores the resulting tokens in the OS keychain, and proves they work\n" +
			"before you depend on them in a wait.\n\n" +
			"No token is ever an argument: every value is read from the terminal, so\n" +
			"none of them reaches a shell history, a process listing or an agent's\n" +
			"transcript.",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(*cobra.Command, []string) error {
			return usagef("auth: a subcommand is required (slack)")
		},
	}
	cmd.AddCommand(newAuthSlackCmd())
	return cmd
}

func newAuthSlackCmd() *cobra.Command {
	o := &authOpts{}
	cmd := &cobra.Command{
		Use:   "slack",
		Short: "Create and wire up a Slack app for the slack source",
		Long: "slack prints the app manifest to paste into Slack's \"create from a\n" +
			"manifest\" flow, then asks for the two tokens it produces: the bot token\n" +
			"(xoxb-) the Web API is called with, and the app-level token (xapp-) that\n" +
			"opens Socket Mode. Both are stored in the OS keychain, the bot token is\n" +
			"checked against auth.test, and the ready-to-run wait is printed.\n\n" +
			"Nothing is opened in a browser: the URL and the manifest are printed, so\n" +
			"this works over SSH, in a container, and for an agent reading stdout.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runAuthSlack(cmd, o)
		},
	}
	cmd.Flags().StringVar(&o.apiURL, "api-url", authwiz.DefaultSlackAPIURL,
		"Slack Web API root the token is validated against")
	cmd.Flags().BoolVar(&o.noStore, "no-store", false,
		"do not touch the OS keychain; print the environment-variable form instead")
	return cmd
}

func runAuthSlack(cmd *cobra.Command, o *authOpts) error {
	out := cmd.OutOrStdout()
	printSlackManifestStep(out)

	in := bufio.NewReader(cmd.InOrStdin())
	bot, err := promptToken(out, in, "Bot user OAuth token", authwiz.BotTokenPrefix)
	if err != nil {
		return usageErr(err)
	}
	app, err := promptToken(out, in, "App-level token", authwiz.AppTokenPrefix)
	if err != nil {
		return usageErr(err)
	}

	stored := storeSlackTokens(out, o, bot, app)

	id, err := authwiz.ValidateSlackToken(cmd.Context(), nil, o.apiURL, bot)
	if err != nil {
		return usageErr(err)
	}
	_, _ = fmt.Fprintf(out, "\nSlack accepted the bot token: %s\n", id)

	printSlackReadyStep(out, stored)
	return nil
}

// printSlackManifestStep is step one: what to create, and where.
func printSlackManifestStep(out io.Writer) {
	_, _ = fmt.Fprintf(out, `Step 1 — create the Slack app
=============================

Open this URL, choose "From a manifest", pick your workspace, and paste the
JSON below:

  %s

%s

Then, in the app's settings:
  • Install the app to the workspace (OAuth & Permissions) and copy the
    "Bot User OAuth Token" — it begins %s.
  • Under "Basic Information" → "App-Level Tokens", generate a token with the
    %s scope and copy it — it begins %s.
  • Invite the bot to each channel you want to watch: /invite @%s

`,
		authwiz.SlackNewAppURL, authwiz.SlackManifest(),
		authwiz.BotTokenPrefix, strings.Join(authwiz.SlackAppScopes, ", "),
		authwiz.AppTokenPrefix, authwiz.SlackAppName)
}

// promptToken asks for one token on the terminal and validates its shape.
//
// The input is read as a plain line, with the terminal's echo left on.
// Suppressing it would mean golang.org/x/term, which this module does not
// depend on, and adding a dependency to hide a value that was just pasted out
// of a browser — where it was equally visible — is not a trade worth making.
// What matters is that the token is never an argv element, an environment
// variable or a config file, and a prompt achieves that on its own.
func promptToken(out io.Writer, in *bufio.Reader, label, prefix string) (string, error) {
	_, _ = fmt.Fprintf(out, "Step 2 — paste the %s (%s…): ", label, prefix)
	line, err := in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read the %s: %w", label, err)
	}
	tok, perr := authwiz.ParseToken(line, prefix)
	if perr != nil {
		return "", fmt.Errorf("%s: %w", label, perr)
	}
	return tok, nil
}

// storeSlackTokens writes both tokens to the OS keychain and reports whether
// it worked. A machine with no keyring — a container, a headless CI runner —
// is not a failure: the credentials are still usable through env:, so the
// fallback is printed and the wizard carries on to validation, which is the
// step that actually tells the operator something they do not know.
func storeSlackTokens(out io.Writer, o *authOpts, bot, app string) bool {
	if o.noStore {
		printEnvFallback(out, "--no-store was given, so nothing was written to the keychain.")
		return false
	}
	for _, kv := range []struct{ key, value string }{
		{slackBotKey, bot},
		{slackAppKey, app},
	} {
		if err := secret.Set(kv.key, kv.value); err != nil {
			printEnvFallback(out, keychainExcuse(err))
			return false
		}
	}
	_, _ = fmt.Fprintf(out, "\nStep 3 — stored both tokens in the %s keychain entry (%s, %s).\n",
		secret.Service, slackBotKey, slackAppKey)
	return true
}

// keychainExcuse turns a keyring failure into one line an operator can act on,
// without quoting anything the error may have echoed back.
func keychainExcuse(err error) string {
	if errors.Is(err, keyring.ErrUnsupportedPlatform) {
		return "This machine has no OS keychain, so nothing was stored."
	}
	return "The OS keychain refused the write (" + err.Error() + "), so nothing was stored."
}

// printEnvFallback explains how to carry the credentials without a keychain.
// The export lines deliberately show no value: an operator pastes their own,
// and a transcript of this output carries no secret.
func printEnvFallback(out io.Writer, why string) {
	_, _ = fmt.Fprintf(out, `
Step 3 — no keychain entry was written
======================================

%s Keep the tokens in your environment or in a file instead, and refer to
them by reference rather than by value:

  export SLACK_BOT_TOKEN=…   # the xoxb- token
  export SLACK_APP_TOKEN=…   # the xapp- token

  monitaurus wait slack --channel deploys --token env:SLACK_BOT_TOKEN \
    --app-token env:SLACK_APP_TOKEN --regex 'released' --timeout 1h

A file works too: --token file:~/.secrets/slack-bot, chmod 600.
`, why)
}

// printSlackReadyStep prints the command the operator can now run, referring
// to whichever credential store the previous step managed to use.
func printSlackReadyStep(out io.Writer, stored bool) {
	botRef, appRef := "env:SLACK_BOT_TOKEN", "env:SLACK_APP_TOKEN"
	if stored {
		botRef = "keychain:" + secret.Service + "/" + slackBotKey
		appRef = "keychain:" + secret.Service + "/" + slackAppKey
	}
	_, _ = fmt.Fprintf(out, `
Step 4 — wait for something
===========================

  monitaurus wait slack --channel deploys --token %s \
    --app-token %s --regex 'released' --timeout 1h

Run it as a background command and branch on the exit code: 0 matched, 124
timed out, 3 Slack refused the credentials. `+"`monitaurus skill`"+` has the
rest of the pattern.
`, botRef, appRef)
}
