package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// `auth slack` is driven with scripted stdin and a fake Slack, and always with
// --no-store: a test must not write into the developer's real login keychain,
// and the keychain-unavailable branch is the one a container or a CI runner
// takes anyway, so testing it is testing the common path rather than ducking
// the hard one.

// fakeSlackAPI stands in for the Slack Web API, recording the Authorization
// header so a test can prove the token went in a header and not an argument.
func fakeSlackAPI(t *testing.T, body string) (apiURL string, seen *string) {
	t.Helper()
	auth := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/api/", &auth
}

// authSlack runs the wizard with the two tokens scripted on stdin.
func authSlack(t *testing.T, stdin, apiURL string, extra ...string) result {
	t.Helper()
	args := append([]string{"auth", "slack", "--no-store", "--api-url", apiURL}, extra...)
	cmd := cli(t, args...)
	cmd.Stdin = strings.NewReader(stdin)
	return waitFor(t, cmd)
}

func TestAuthSlackWalksThroughTheWholeSetup(t *testing.T) {
	t.Parallel()
	api, auth := fakeSlackAPI(t, `{"ok":true,"team":"Acme","team_id":"T012AB3C4",
		"user":"monitaurus","user_id":"U0BOT123","url":"https://acme.slack.com/"}`)

	res := authSlack(t, "xoxb-real-bot-token\nxapp-1-A01-real-app-token\n", api)
	if res.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", res.code, res.stdout, res.stderr)
	}

	// Step 1: the manifest and the URL, printed rather than opened.
	for _, want := range []string{
		"https://api.slack.com/apps?new_app=1",
		"From a manifest",
		`"socket_mode_enabled": true`,
		"channels:history",
		"channels:read",
		"groups:history",
		"users:read",
		"connections:write",
		`"name": "monitaurus"`,
	} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("stdout does not carry %q:\n%s", want, res.stdout)
		}
	}

	// Step 2 and 4: the workspace the token resolved to, and the command
	// to run next.
	for _, want := range []string{"Acme", "T012AB3C4", "monitaurus wait slack", "--channel"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("stdout does not carry %q:\n%s", want, res.stdout)
		}
	}

	// The token travelled in a header.
	if *auth != "Bearer xoxb-real-bot-token" {
		t.Errorf("Authorization = %q, want the bot token as a bearer", *auth)
	}
	// And nowhere else: neither token may be echoed back to the operator.
	for _, secret := range []string{"xoxb-real-bot-token", "xapp-1-A01-real-app-token"} {
		if strings.Contains(res.stdout, secret) || strings.Contains(res.stderr, secret) {
			t.Errorf("the wizard echoed a token back; it would end up in a transcript")
		}
	}
}

// TestAuthSlackPrintsTheEnvFallback covers the branch a machine with no
// keychain takes: the credentials are still usable, so the wizard says how
// rather than failing.
func TestAuthSlackPrintsTheEnvFallback(t *testing.T) {
	t.Parallel()
	api, _ := fakeSlackAPI(t, `{"ok":true,"team":"Acme"}`)

	res := authSlack(t, "xoxb-bot\nxapp-1-app\n", api)
	if res.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr:\n%s", res.code, res.stderr)
	}
	for _, want := range []string{
		"no keychain entry was written",
		"SLACK_BOT_TOKEN",
		"SLACK_APP_TOKEN",
		"env:SLACK_BOT_TOKEN",
		"--app-token env:SLACK_APP_TOKEN",
	} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("the fallback does not mention %q:\n%s", want, res.stdout)
		}
	}
}

func TestAuthSlackRejectsSlackRefusingTheToken(t *testing.T) {
	t.Parallel()
	api, _ := fakeSlackAPI(t, `{"ok":false,"error":"invalid_auth"}`)

	res := authSlack(t, "xoxb-stale\nxapp-1-app\n", api)
	// A credential the provider refuses is a description the operator must
	// fix, which is exit 2.
	if res.code != 2 {
		t.Fatalf("exit code = %d, want 2\nstdout:\n%s\nstderr:\n%s", res.code, res.stdout, res.stderr)
	}
	if !strings.Contains(res.stderr, "invalid_auth") {
		t.Errorf("stderr does not carry Slack's own code:\n%s", res.stderr)
	}
}

func TestAuthSlackRejectsMisorderedTokens(t *testing.T) {
	t.Parallel()
	api, _ := fakeSlackAPI(t, `{"ok":true,"team":"Acme"}`)

	cases := map[string]string{
		"the two tokens swapped": "xapp-1-app\nxoxb-bot\n",
		"an empty first line":    "\nxapp-1-app\n",
		"a user token":           "xoxp-user\nxapp-1-app\n",
		"nothing at all":         "",
		"a good bot, a bad app":  "xoxb-bot\nnot-a-token\n",
	}
	for name, stdin := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res := authSlack(t, stdin, api)
			if res.code != 2 {
				t.Fatalf("exit code = %d, want 2\nstdout:\n%s\nstderr:\n%s",
					res.code, res.stdout, res.stderr)
			}
			// The manifest is step one, so it must already have been
			// printed before the prompt that failed.
			if !strings.Contains(res.stdout, "new_app=1") {
				t.Errorf("the wizard failed before printing the manifest:\n%s", res.stdout)
			}
		})
	}
}

func TestAuthSlackRejectsAnUnreachableAPI(t *testing.T) {
	t.Parallel()
	// Port 0 is never listening, so this is a connection failure rather
	// than a slow test.
	res := authSlack(t, "xoxb-bot\nxapp-1-app\n", "http://127.0.0.1:0/api/")
	if res.code != 2 {
		t.Fatalf("exit code = %d, want 2\nstdout:\n%s\nstderr:\n%s", res.code, res.stdout, res.stderr)
	}
	if !strings.Contains(res.stderr, "auth.test") {
		t.Errorf("stderr does not say which call failed:\n%s", res.stderr)
	}
}

func TestAuthWithoutASubcommandIsAUsageError(t *testing.T) {
	t.Parallel()
	res := runCLI(t, "auth")
	if res.code != 2 {
		t.Fatalf("exit code = %d, want 2\nstderr:\n%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stderr, "slack") {
		t.Errorf("stderr does not name the available subcommand:\n%s", res.stderr)
	}
}
