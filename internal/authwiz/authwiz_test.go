package authwiz_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/peter-trerotola/monitaurus/internal/authwiz"
)

// TestSlackManifestIsTheDocumentedApp pins the manifest's shape and every
// scope in it. An operator pastes this into Slack once and then forgets about
// it, so a scope silently appearing or disappearing here is a change nobody
// would notice until a watch stopped seeing messages.
func TestSlackManifestIsTheDocumentedApp(t *testing.T) {
	raw := authwiz.SlackManifest()

	var doc struct {
		DisplayInformation struct {
			Name string `json:"name"`
		} `json:"display_information"`
		Features struct {
			BotUser struct {
				DisplayName string `json:"display_name"`
			} `json:"bot_user"`
		} `json:"features"`
		OAuthConfig struct {
			Scopes struct {
				Bot []string `json:"bot"`
			} `json:"scopes"`
		} `json:"oauth_config"`
		Settings struct {
			SocketModeEnabled bool     `json:"socket_mode_enabled"`
			AppLevelScopes    []string `json:"app_level_scopes"`
		} `json:"settings"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("the manifest is not valid JSON: %v\n%s", err, raw)
	}

	if doc.DisplayInformation.Name != "monitaurus" {
		t.Errorf("display name = %q, want monitaurus", doc.DisplayInformation.Name)
	}
	if doc.Features.BotUser.DisplayName != "monitaurus" {
		t.Errorf("bot display name = %q, want monitaurus", doc.Features.BotUser.DisplayName)
	}
	if !doc.Settings.SocketModeEnabled {
		t.Error("socket mode is not enabled, so the app cannot be event-driven")
	}
	assertSameSet(t, "bot scopes", doc.OAuthConfig.Scopes.Bot,
		[]string{"channels:history", "channels:read", "groups:history", "users:read"})
	assertSameSet(t, "app-level scopes", doc.Settings.AppLevelScopes,
		[]string{"connections:write"})
}

// TestSlackManifestIsStable keeps the manifest byte-for-byte reproducible, so
// that two runs of the wizard print the same thing and a diff of the printed
// output means a real change.
func TestSlackManifestIsStable(t *testing.T) {
	first := authwiz.SlackManifest()
	for i := 0; i < 5; i++ {
		if got := authwiz.SlackManifest(); got != first {
			t.Fatalf("the manifest is not deterministic:\n%s\n--- vs ---\n%s", first, got)
		}
	}
	if !strings.Contains(first, "\n  ") {
		t.Error("the manifest is not indented; an operator has to read it in a terminal")
	}
}

func assertSameSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	gotSet := map[string]bool{}
	for _, s := range got {
		gotSet[s] = true
	}
	for _, s := range want {
		if !gotSet[s] {
			t.Errorf("%s are missing %q (got %v)", what, s, got)
		}
		delete(gotSet, s)
	}
	for s := range gotSet {
		t.Errorf("%s include %q, which is not in the documented set", what, s)
	}
}

func TestParseToken(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		prefix  string
		want    string
		wantErr string
	}{
		{
			name:   "a pasted bot token with its newline",
			raw:    "xoxb-1234-5678-abcdef\n",
			prefix: authwiz.BotTokenPrefix,
			want:   "xoxb-1234-5678-abcdef",
		},
		{
			name:   "surrounding whitespace is trimmed",
			raw:    "  xapp-1-A01-123-abc \r\n",
			prefix: authwiz.AppTokenPrefix,
			want:   "xapp-1-A01-123-abc",
		},
		{
			name:    "an empty line",
			raw:     "\n",
			prefix:  authwiz.BotTokenPrefix,
			wantErr: "no token entered",
		},
		{
			name:    "only whitespace",
			raw:     "   \t\n",
			prefix:  authwiz.BotTokenPrefix,
			wantErr: "no token entered",
		},
		{
			name:    "the two tokens pasted the wrong way round",
			raw:     "xapp-1-A01-123-abc\n",
			prefix:  authwiz.BotTokenPrefix,
			wantErr: "xoxb- token is expected",
		},
		{
			name:    "a sentence rather than a token",
			raw:     "my token is xoxb-123\n",
			prefix:  authwiz.BotTokenPrefix,
			wantErr: "contains whitespace",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := authwiz.ParseToken(tc.raw, tc.prefix)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("ParseToken = %q, want an error containing %q", got, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %q does not contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseToken: %v", err)
			}
			if got != tc.want {
				t.Errorf("ParseToken = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestParseTokenNeverEchoesTheSecret checks the promise the doc comment makes:
// a rejected value must not appear in the error, because the error is printed
// and the value is a credential.
func TestParseTokenNeverEchoesTheSecret(t *testing.T) {
	const tok = "xoxp-the-whole-secret-value-0123456789"
	_, err := authwiz.ParseToken(tok, authwiz.BotTokenPrefix)
	if err == nil {
		t.Fatal("a user token was accepted where a bot token is wanted")
	}
	if strings.Contains(err.Error(), "secret-value") {
		t.Errorf("the error quotes the token: %v", err)
	}
}

func TestParseTokenEmptyIsSentinel(t *testing.T) {
	_, err := authwiz.ParseToken("  ", authwiz.BotTokenPrefix)
	if !errors.Is(err, authwiz.ErrEmptyToken) {
		t.Errorf("error = %v, want ErrEmptyToken", err)
	}
}

// fakeSlack answers auth.test the way Slack does, recording the Authorization
// header so the test can prove the token travelled in it.
func fakeSlack(t *testing.T, body string, status int) (url string, auth *string) {
	t.Helper()
	seen := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth.test" {
			t.Errorf("called %s, want /api/auth.test", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("the token or arguments reached the query string: %q", r.URL.RawQuery)
		}
		seen = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/api/", &seen
}

func TestValidateSlackTokenResolvesTheWorkspace(t *testing.T) {
	api, auth := fakeSlack(t, `{"ok":true,"url":"https://acme.slack.com/","team":"Acme",
		"user":"monitaurus","team_id":"T012AB3C4","user_id":"U0BOT123"}`, http.StatusOK)

	id, err := authwiz.ValidateSlackToken(context.Background(), nil, api, "xoxb-real-token")
	if err != nil {
		t.Fatalf("ValidateSlackToken: %v", err)
	}
	if id.Team != "Acme" || id.TeamID != "T012AB3C4" {
		t.Errorf("team = %q/%q, want Acme/T012AB3C4", id.Team, id.TeamID)
	}
	if id.User != "monitaurus" || id.UserID != "U0BOT123" {
		t.Errorf("user = %q/%q, want monitaurus/U0BOT123", id.User, id.UserID)
	}
	if *auth != "Bearer xoxb-real-token" {
		t.Errorf("Authorization = %q, want the bearer token", *auth)
	}
	line := id.String()
	for _, want := range []string{"Acme", "T012AB3C4", "monitaurus"} {
		if !strings.Contains(line, want) {
			t.Errorf("Identity.String() = %q, which omits %q", line, want)
		}
	}
}

func TestValidateSlackTokenReportsInvalidAuth(t *testing.T) {
	api, _ := fakeSlack(t, `{"ok":false,"error":"invalid_auth"}`, http.StatusOK)

	_, err := authwiz.ValidateSlackToken(context.Background(), nil, api, "xoxb-stale")
	if err == nil {
		t.Fatal("ValidateSlackToken accepted a token Slack rejected")
	}
	// The code Slack used is what an operator will search for, so it has
	// to survive into the message.
	if !strings.Contains(err.Error(), "invalid_auth") {
		t.Errorf("error %q does not carry Slack's own code", err)
	}
	if strings.Contains(err.Error(), "xoxb-stale") {
		t.Errorf("the error quotes the token: %v", err)
	}
}

func TestValidateSlackTokenReportsOtherFailures(t *testing.T) {
	t.Run("an HTTP error", func(t *testing.T) {
		api, _ := fakeSlack(t, `{"ok":false,"error":"ratelimited"}`, http.StatusTooManyRequests)
		if _, err := authwiz.ValidateSlackToken(context.Background(), nil, api, "xoxb-x"); err == nil {
			t.Fatal("a 429 was treated as success")
		}
	})
	t.Run("a non-JSON body", func(t *testing.T) {
		api, _ := fakeSlack(t, `<html>captive portal</html>`, http.StatusOK)
		_, err := authwiz.ValidateSlackToken(context.Background(), nil, api, "xoxb-x")
		if err == nil || !strings.Contains(err.Error(), "not JSON") {
			t.Fatalf("error = %v, want a complaint that the response is not JSON", err)
		}
	})
	t.Run("an unusable API URL", func(t *testing.T) {
		_, err := authwiz.ValidateSlackToken(context.Background(), nil, "not-a-url", "xoxb-x")
		if err == nil || !strings.Contains(err.Error(), "http or https") {
			t.Fatalf("error = %v, want a complaint about the URL", err)
		}
	})
	t.Run("a cancelled context", func(t *testing.T) {
		api, _ := fakeSlack(t, `{"ok":true}`, http.StatusOK)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := authwiz.ValidateSlackToken(ctx, nil, api, "xoxb-x"); err == nil {
			t.Fatal("a cancelled context still produced a verdict")
		}
	})
}

// TestValidateSlackTokenAcceptsAnAPIRootWithoutASlash checks the join, which
// is the kind of thing that only breaks once someone passes --api-url by hand.
func TestValidateSlackTokenAcceptsAnAPIRootWithoutASlash(t *testing.T) {
	api, _ := fakeSlack(t, `{"ok":true,"team":"Acme"}`, http.StatusOK)
	if _, err := authwiz.ValidateSlackToken(context.Background(), nil, strings.TrimSuffix(api, "/"), "xoxb-x"); err != nil {
		t.Fatalf("ValidateSlackToken with no trailing slash: %v", err)
	}
}
