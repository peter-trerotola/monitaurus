// Package authwiz holds the parts of a guided credential setup that are worth
// testing on their own: the provider manifest to paste, the parsing of a token
// typed at a prompt, and the call that proves a token works.
//
// It prints nothing and stores nothing. The command layer owns the
// conversation with the operator and the keychain write; this package owns the
// facts — what scopes an app needs, what a token must look like, what the
// provider says when asked who the token belongs to — so that each of them can
// be asserted without driving a terminal.
//
// It is a leaf: it reaches for no other monitaurus package.
package authwiz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SlackAppName is the display name the generated manifest gives the app.
const SlackAppName = "monitaurus"

// SlackNewAppURL is where an operator creates the app. It is printed rather
// than opened: a browser cannot be assumed to exist, and an agent reading
// stdout needs the URL as text either way.
const SlackNewAppURL = "https://api.slack.com/apps?new_app=1"

// DefaultSlackAPIURL is the Slack Web API root. [ValidateSlackToken] takes it
// as an argument rather than reading it from here, so a test — or an operator
// behind a proxy — can point the validation call somewhere else.
const DefaultSlackAPIURL = "https://slack.com/api/"

// Token prefixes Slack gives the two tokens monitaurus needs.
const (
	// BotTokenPrefix marks a bot user OAuth token, which the Web API and
	// conversations.history are called with.
	BotTokenPrefix = "xoxb-"
	// AppTokenPrefix marks an app-level token, which opens the Socket Mode
	// connection.
	AppTokenPrefix = "xapp-"
)

// SlackBotScopes are the bot scopes a monitaurus Slack watch needs:
// channels:history and groups:history to read messages in public and private
// channels, channels:read to resolve a channel name to its id, users:read to
// resolve a --user filter to a member id.
var SlackBotScopes = []string{
	"channels:history",
	"channels:read",
	"groups:history",
	"users:read",
}

// SlackAppScopes are the app-level scopes. Socket Mode needs exactly one.
var SlackAppScopes = []string{"connections:write"}

// SlackManifest returns the app manifest to paste into Slack's "from a
// manifest" flow, as indented JSON.
//
// It is generated rather than written out as a string literal so that the
// scope lists above are the single source of truth, and it is indented because
// a human has to read it in a terminal before pasting it.
func SlackManifest() string {
	type oauth struct {
		Scopes map[string][]string `json:"scopes"`
	}
	doc := struct {
		DisplayInformation map[string]string `json:"display_information"`
		Features           map[string]any    `json:"features"`
		OAuthConfig        oauth             `json:"oauth_config"`
		Settings           map[string]any    `json:"settings"`
	}{
		DisplayInformation: map[string]string{
			"name":        SlackAppName,
			"description": "Waits for Slack messages so an agent does not have to poll for them.",
		},
		Features: map[string]any{
			"bot_user": map[string]any{
				"display_name":   SlackAppName,
				"always_online":  false,
				"default_online": false,
			},
		},
		OAuthConfig: oauth{Scopes: map[string][]string{"bot": SlackBotScopes}},
		Settings: map[string]any{
			"socket_mode_enabled":    true,
			"token_rotation_enabled": false,
			"event_subscriptions": map[string]any{
				"bot_events": []string{"message.channels", "message.groups"},
			},
			"app_level_scopes": SlackAppScopes,
		},
	}
	// Marshalling a value built from maps with string keys is
	// deterministic: encoding/json sorts map keys.
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		// Every field above is a plain string, bool, map or slice, so
		// this is unreachable; returning the error text rather than
		// panicking keeps a setup wizard from taking the process down.
		return fmt.Sprintf("{\"error\":%q}", err.Error())
	}
	return string(raw)
}

// ErrEmptyToken means the operator pressed return without pasting anything.
var ErrEmptyToken = errors.New("no token entered")

// ParseToken validates a token as typed at a prompt: surrounding whitespace is
// trimmed, because a paste routinely carries a trailing newline or a stray
// space, and the prefix is checked, because pasting the two Slack tokens the
// wrong way round is the mistake this whole command exists to prevent.
//
// The returned error never quotes the token.
func ParseToken(raw, prefix string) (string, error) {
	tok := strings.TrimSpace(raw)
	if tok == "" {
		return "", ErrEmptyToken
	}
	if strings.ContainsAny(tok, " \t") {
		return "", fmt.Errorf("the value contains whitespace, so it is not one %s token", prefix)
	}
	if !strings.HasPrefix(tok, prefix) {
		return "", fmt.Errorf("a %s token is expected here; the value begins %q", prefix, shortPrefix(tok))
	}
	return tok, nil
}

// shortPrefix returns just enough of a rejected value to see which token it
// was — the vendor prefix is not the secret part — and never more.
func shortPrefix(tok string) string {
	const n = 5
	if len(tok) <= n {
		return tok
	}
	return tok[:n] + "…"
}

// Identity is who a token belongs to, as the provider reports it. No field is
// a secret: it is exactly what is safe to print back so the operator can
// confirm they wired up the workspace they meant to.
type Identity struct {
	// Team is the workspace's display name.
	Team string
	// TeamID is the workspace's id.
	TeamID string
	// User is the bot user's name.
	User string
	// UserID is the bot user's id.
	UserID string
	// URL is the workspace URL.
	URL string
}

// String renders the identity as one line for an operator.
func (i Identity) String() string {
	out := i.Team
	if i.TeamID != "" {
		out += " (" + i.TeamID + ")"
	}
	if i.User != "" {
		out += " as " + i.User
	}
	if i.UserID != "" {
		out += " (" + i.UserID + ")"
	}
	return out
}

// authTestTimeout bounds the validation call. It is a single request against a
// public API during an interactive setup, so a hang must become an error the
// operator can read rather than a wizard that never returns.
const authTestTimeout = 15 * time.Second

// ValidateSlackToken asks Slack who the bot token belongs to, with auth.test.
//
// apiURL overrides the API root so a test can answer with a fake; an empty
// value means [DefaultSlackAPIURL]. The token travels in the Authorization
// header, never in the URL or a query string, so it cannot end up in an access
// log. An error from Slack is returned with the code Slack used
// ("invalid_auth", "account_inactive"), because that code is what a reader has
// to search for.
func ValidateSlackToken(ctx context.Context, client *http.Client, apiURL, token string) (Identity, error) {
	endpoint, err := authTestURL(apiURL)
	if err != nil {
		return Identity{}, err
	}
	if client == nil {
		client = &http.Client{Timeout: authTestTimeout}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return Identity{}, fmt.Errorf("slack auth.test: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	// auth.test takes no arguments, but Slack still wants a content type
	// on a POST.
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req)
	if err != nil {
		return Identity{}, fmt.Errorf("slack auth.test: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// A body cap keeps a confused endpoint — a captive portal, a proxy
	// error page — from being read into memory without limit.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Identity{}, fmt.Errorf("slack auth.test: read response: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return Identity{}, fmt.Errorf("slack auth.test: HTTP %d", resp.StatusCode)
	}

	var out struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		Team   string `json:"team"`
		TeamID string `json:"team_id"`
		User   string `json:"user"`
		UserID string `json:"user_id"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return Identity{}, fmt.Errorf("slack auth.test: response is not JSON: %w", err)
	}
	if !out.OK {
		detail := out.Error
		if detail == "" {
			detail = "no reason given"
		}
		return Identity{}, fmt.Errorf("slack rejected the bot token: %s", detail)
	}
	return Identity{
		Team:   out.Team,
		TeamID: out.TeamID,
		User:   out.User,
		UserID: out.UserID,
		URL:    out.URL,
	}, nil
}

// authTestURL joins the API root and the method name, tolerating a root given
// with or without its trailing slash.
func authTestURL(apiURL string) (string, error) {
	root := strings.TrimSpace(apiURL)
	if root == "" {
		root = DefaultSlackAPIURL
	}
	u, err := url.Parse(root)
	if err != nil {
		return "", fmt.Errorf("invalid API URL %q: %w", apiURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("invalid API URL %q: want an http or https URL", apiURL)
	}
	return strings.TrimSuffix(u.String(), "/") + "/auth.test", nil
}
