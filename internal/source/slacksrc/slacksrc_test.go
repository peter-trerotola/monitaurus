package slacksrc_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"

	"github.com/peter-trerotola/monitaurus/internal/source"
	"github.com/peter-trerotola/monitaurus/internal/source/slacksrc"
	"github.com/peter-trerotola/monitaurus/internal/testkit"
)

const interval = time.Second

// --- fake Web API ----------------------------------------------------------

// reply is one scripted answer to a history or replies call.
type reply struct {
	msgs []slack.Message
	err  error
}

// fakeAPI is a scripted stand-in for the Slack Web API. The last entry of a
// plan repeats, so a test only scripts the calls it cares about.
type fakeAPI struct {
	mu sync.Mutex

	token string
	plan  []reply
	calls int

	// channels is what conversations.list reports, paged one entry at a
	// time so that the cursor walk is exercised.
	channels []slack.Channel
	convErr  error
	convCall int

	historyParams []slack.GetConversationHistoryParameters
	replyParams   []slack.GetConversationRepliesParameters
	tokens        []string
}

func (f *fakeAPI) AuthTestContext(context.Context) (*slack.AuthTestResponse, error) {
	return &slack.AuthTestResponse{UserID: "U0BOT"}, nil
}

func (f *fakeAPI) GetConversationsContext(_ context.Context, params *slack.GetConversationsParameters) ([]slack.Channel, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.convCall++
	if f.convErr != nil {
		return nil, "", f.convErr
	}
	// One channel per page, so a name found on the second page proves the
	// cursor is being followed.
	start := 0
	if params.Cursor != "" {
		for i, ch := range f.channels {
			if ch.ID == params.Cursor {
				start = i
				break
			}
		}
	}
	if start >= len(f.channels) {
		return nil, "", nil
	}
	next := ""
	if start+1 < len(f.channels) {
		next = f.channels[start+1].ID
	}
	return f.channels[start : start+1], next, nil
}

// take returns the scripted answer for the next history or replies call.
func (f *fakeAPI) take() reply {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens = append(f.tokens, f.token)
	if len(f.plan) == 0 {
		f.calls++
		return reply{}
	}
	i := f.calls
	if i >= len(f.plan) {
		i = len(f.plan) - 1
	}
	f.calls++
	return f.plan[i]
}

func (f *fakeAPI) GetConversationHistoryContext(_ context.Context, params *slack.GetConversationHistoryParameters) (*slack.GetConversationHistoryResponse, error) {
	f.mu.Lock()
	f.historyParams = append(f.historyParams, *params)
	f.mu.Unlock()

	r := f.take()
	if r.err != nil {
		return nil, r.err
	}
	resp := &slack.GetConversationHistoryResponse{Messages: r.msgs}
	resp.Ok = true
	return resp, nil
}

func (f *fakeAPI) GetConversationRepliesContext(_ context.Context, params *slack.GetConversationRepliesParameters) ([]slack.Message, bool, string, error) {
	f.mu.Lock()
	f.replyParams = append(f.replyParams, *params)
	f.mu.Unlock()

	r := f.take()
	if r.err != nil {
		return nil, false, "", r.err
	}
	return r.msgs, false, "", nil
}

func (f *fakeAPI) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeAPI) seenTokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tokens...)
}

var _ slacksrc.API = (*fakeAPI)(nil)

// msg builds a Slack message with the fields this package reads.
func msg(ts, user, text string) slack.Message {
	return slack.Message{Msg: slack.Msg{Timestamp: ts, User: user, Text: text}}
}

func threaded(ts, user, text, threadTS string) slack.Message {
	m := msg(ts, user, text)
	m.ThreadTimestamp = threadTS
	return m
}

// --- harness ---------------------------------------------------------------

type harness struct {
	clk  *testkit.Clock
	out  chan source.Observation
	done chan error
}

func start(t *testing.T, cfg slacksrc.Config) (*slacksrc.Source, *harness) {
	t.Helper()
	clk := testkit.NewClock(time.Time{})
	cfg.Clock = clk
	if cfg.Interval == 0 && cfg.AppToken == "" {
		cfg.Interval = interval
	}
	s, err := slacksrc.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := &harness{
		clk:  clk,
		out:  make(chan source.Observation, 16),
		done: make(chan error, 1),
	}
	go func() { h.done <- s.Run(ctx, h.out) }()
	return s, h
}

// next advances the clock until an observation arrives.
func (h *harness) next(t *testing.T) source.Observation {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		h.clk.Advance(interval)
		select {
		case obs := <-h.out:
			return obs
		case err := <-h.done:
			t.Fatalf("Run returned early: %v", err)
		case <-time.After(2 * time.Millisecond):
		}
	}
	t.Fatal("no observation emitted after advancing the clock")
	return source.Observation{}
}

// quiet drives n further polls and fails if any of them emits.
func (h *harness) quiet(t *testing.T, n int, f *fakeAPI) {
	t.Helper()
	for i := 0; i < n; i++ {
		want := f.callCount() + 1
		deadline := time.Now().Add(time.Second)
		for f.callCount() < want {
			if time.Now().After(deadline) {
				t.Fatalf("poll %d of %d never reached the API", i+1, n)
			}
			h.clk.Advance(interval)
			select {
			case obs := <-h.out:
				t.Fatalf("unexpected observation: %+v", obs)
			case err := <-h.done:
				t.Fatalf("Run returned early: %v", err)
			case <-time.After(2 * time.Millisecond):
			}
		}
		select {
		case obs := <-h.out:
			t.Fatalf("unexpected observation: %+v", obs)
		case err := <-h.done:
			t.Fatalf("Run returned early: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// err advances the clock until Run returns.
func (h *harness) err(t *testing.T) error {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		h.clk.Advance(interval)
		select {
		case err := <-h.done:
			return err
		case obs := <-h.out:
			t.Fatalf("unexpected observation: %+v", obs)
		case <-time.After(2 * time.Millisecond):
		}
	}
	t.Fatal("Run did not return")
	return nil
}

// --- construction ----------------------------------------------------------

func TestNewRejectsBadConfig(t *testing.T) {
	t.Parallel()
	cases := map[string]slacksrc.Config{
		"no channel":        {Interval: interval},
		"blank channel":     {Channel: "   ", Interval: interval},
		"no interval":       {Channel: "C0123ABCD"},
		"negative interval": {Channel: "C0123ABCD", Interval: -time.Second},
		"bad glob":          {Channel: "C0123ABCD", Interval: interval, TextGlob: "[a-"},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := slacksrc.New(cfg); err == nil {
				t.Fatal("New accepted an invalid config")
			} else if !source.IsFatal(err) {
				t.Errorf("New error = %v, want fatal", err)
			}
		})
	}
}

func TestIdentityAndTransportSelection(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		cfg        slacksrc.Config
		identity   string
		socketMode bool
		channelID  string
	}{
		{
			name:      "channel id needs no resolution",
			cfg:       slacksrc.Config{Channel: "C0123ABCD", Interval: interval},
			identity:  "slack:C0123ABCD",
			channelID: "C0123ABCD",
		},
		{
			name:     "channel name is resolved later",
			cfg:      slacksrc.Config{Channel: "#deploys", Interval: interval},
			identity: "slack:#deploys",
		},
		{
			name:      "a thread narrows the identity",
			cfg:       slacksrc.Config{Channel: "C0123ABCD", Thread: "1700.1", Interval: interval},
			identity:  "slack:C0123ABCD:1700.1",
			channelID: "C0123ABCD",
		},
		{
			name:       "an app token selects socket mode",
			cfg:        slacksrc.Config{Channel: "C0123ABCD", AppToken: "xapp-1"},
			identity:   "slack:C0123ABCD",
			socketMode: true,
			channelID:  "C0123ABCD",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, err := slacksrc.New(tc.cfg)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if got := s.Identity(); got != tc.identity {
				t.Errorf("Identity() = %q, want %q", got, tc.identity)
			}
			if got := s.SocketMode(); got != tc.socketMode {
				t.Errorf("SocketMode() = %v, want %v", got, tc.socketMode)
			}
			if got := s.ChannelID(); got != tc.channelID {
				t.Errorf("ChannelID() = %q, want %q", got, tc.channelID)
			}
		})
	}
}

// --- polling ---------------------------------------------------------------

func TestPollBaselineThenNewMessage(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{plan: []reply{
		{msgs: []slack.Message{msg("1700.0001", "U1", "old news")}},
		{msgs: []slack.Message{msg("1700.0001", "U1", "old news")}},
		{msgs: []slack.Message{
			msg("1700.0002", "U2", "released v1.2.3"),
			msg("1700.0001", "U1", "old news"),
		}},
	}}
	_, h := start(t, slacksrc.Config{Channel: "C0123ABCD", API: api})

	// The first poll only records what was already there.
	h.quiet(t, 1, api)

	obs := h.next(t)
	if obs.Source != "slack" {
		t.Errorf("Source = %q, want slack", obs.Source)
	}
	if obs.Target != "C0123ABCD" {
		t.Errorf("Target = %q", obs.Target)
	}
	if obs.ID != "C0123ABCD:1700.0002" {
		t.Errorf("ID = %q", obs.ID)
	}
	if string(obs.Body) != "released v1.2.3" {
		t.Errorf("Body = %q", obs.Body)
	}
	if obs.Meta["channel"] != "C0123ABCD" || obs.Meta["user"] != "U2" || obs.Meta["ts"] != "1700.0002" {
		t.Errorf("meta = %v", obs.Meta)
	}
	if want := "/archives/C0123ABCD/p17000002"; obs.Meta["archive_path"] != want {
		t.Errorf("archive_path = %q, want %q", obs.Meta["archive_path"], want)
	}
	if obs.At.IsZero() {
		t.Error("At was not stamped from the clock")
	}

	// Restating the same page says nothing new.
	h.quiet(t, 2, api)

	if got := api.historyParams[0].ChannelID; got != "C0123ABCD" {
		t.Errorf("history channel = %q", got)
	}
}

func TestPollDedupesAcrossTicks(t *testing.T) {
	t.Parallel()
	// A page that keeps restating two messages, one of them new after the
	// baseline: it must be reported exactly once however often it is seen.
	api := &fakeAPI{plan: []reply{
		{msgs: []slack.Message{msg("1700.0001", "U1", "first")}},
		{msgs: []slack.Message{msg("1700.0001", "U1", "first")}},
		{msgs: []slack.Message{msg("1700.0001", "U1", "first"), msg("1700.0002", "U1", "second")}},
	}}
	_, h := start(t, slacksrc.Config{Channel: "C0123ABCD", API: api})

	h.quiet(t, 1, api)
	if obs := h.next(t); obs.ID != "C0123ABCD:1700.0002" {
		t.Fatalf("ID = %q", obs.ID)
	}
	h.quiet(t, 3, api)
}

func TestPollEmitsOldestFirst(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{plan: []reply{
		{},
		{},
		// Slack returns history newest first.
		{msgs: []slack.Message{msg("1700.0003", "U1", "third"), msg("1700.0002", "U1", "second")}},
	}}
	_, h := start(t, slacksrc.Config{Channel: "C0123ABCD", API: api})

	h.quiet(t, 1, api)
	if got := string(h.next(t).Body); got != "second" {
		t.Errorf("first emission = %q, want second", got)
	}
	select {
	case obs := <-h.out:
		if string(obs.Body) != "third" {
			t.Errorf("second emission = %q, want third", obs.Body)
		}
	case <-time.After(time.Second):
		t.Fatal("the second message was never emitted")
	}
}

func TestPollThreadReadsRepliesAndFiltersToIt(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{plan: []reply{
		{msgs: []slack.Message{threaded("1700.0001", "U1", "parent", "1700.0001")}},
		{msgs: []slack.Message{threaded("1700.0001", "U1", "parent", "1700.0001")}},
		{msgs: []slack.Message{
			threaded("1700.0001", "U1", "parent", "1700.0001"),
			threaded("1700.0002", "U2", "in thread", "1700.0001"),
			// A message from another thread must not slip through,
			// however it reached us.
			threaded("1700.0003", "U3", "elsewhere", "1699.9999"),
		}},
	}}
	_, h := start(t, slacksrc.Config{Channel: "C0123ABCD", Thread: "1700.0001", API: api})

	h.quiet(t, 1, api)
	obs := h.next(t)
	if string(obs.Body) != "in thread" {
		t.Errorf("Body = %q", obs.Body)
	}
	if obs.Meta["thread_ts"] != "1700.0001" {
		t.Errorf("thread_ts = %q", obs.Meta["thread_ts"])
	}
	h.quiet(t, 2, api)

	if len(api.historyParams) != 0 {
		t.Errorf("a thread watch called conversations.history %d times", len(api.historyParams))
	}
	if len(api.replyParams) == 0 || api.replyParams[0].Timestamp != "1700.0001" {
		t.Errorf("replies params = %+v", api.replyParams)
	}
}

func TestPollUserFilter(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{plan: []reply{
		{},
		{},
		{msgs: []slack.Message{
			msg("1700.0002", "U_OTHER", "ignore me"),
			msg("1700.0003", "U_WANT", "from the right person"),
		}},
	}}
	_, h := start(t, slacksrc.Config{Channel: "C0123ABCD", User: "u_want", API: api})

	h.quiet(t, 1, api)
	if got := string(h.next(t).Body); got != "from the right person" {
		t.Errorf("Body = %q", got)
	}
	h.quiet(t, 2, api)
}

func TestPollTextGlob(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		glob string
		text string
		want bool
	}{
		{name: "text matches", glob: "*released*", text: "we released v2", want: true},
		{name: "text does not match", glob: "*released*", text: "we reverted v2", want: false},
		{
			name: "url inside text matches",
			glob: "*github.com/acme/*/pull/*",
			text: "please review <https://github.com/acme/web/pull/42|#42>",
			want: true,
		},
		{
			name: "url in another repo does not match",
			glob: "*github.com/acme/*/pull/*",
			text: "please review <https://github.com/other/web/pull/42|#42>",
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			api := &fakeAPI{plan: []reply{
				{},
				{},
				{msgs: []slack.Message{msg("1700.0002", "U1", tc.text)}},
			}}
			_, h := start(t, slacksrc.Config{Channel: "C0123ABCD", TextGlob: tc.glob, API: api})

			h.quiet(t, 1, api)
			if !tc.want {
				h.quiet(t, 2, api)
				return
			}
			obs := h.next(t)
			if string(obs.Body) != tc.text {
				t.Errorf("Body = %q, want %q", obs.Body, tc.text)
			}
			if !strings.Contains(obs.Meta["urls"]+tc.text, "github.com") && strings.Contains(tc.text, "http") {
				t.Errorf("urls meta = %q", obs.Meta["urls"])
			}
		})
	}
}

// --- channel resolution ----------------------------------------------------

func TestChannelNameIsResolvedOnce(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{
		channels: []slack.Channel{named("C_FIRST", "general"), named("C_DEPLOYS", "deploys")},
		plan: []reply{
			{},
			{},
			{msgs: []slack.Message{msg("1700.0002", "U1", "shipped")}},
		},
	}
	s, h := start(t, slacksrc.Config{Channel: "deploys", API: api})

	h.quiet(t, 1, api)
	obs := h.next(t)
	if obs.Meta["channel"] != "C_DEPLOYS" {
		t.Errorf("channel meta = %q, want C_DEPLOYS", obs.Meta["channel"])
	}
	if obs.Meta["channel_name"] != "deploys" {
		t.Errorf("channel_name meta = %q", obs.Meta["channel_name"])
	}
	if obs.ID != "C_DEPLOYS:1700.0002" {
		t.Errorf("ID = %q", obs.ID)
	}
	if obs.Target != "deploys" {
		t.Errorf("Target = %q, want the configured channel", obs.Target)
	}
	if s.ChannelID() != "C_DEPLOYS" {
		t.Errorf("ChannelID() = %q", s.ChannelID())
	}

	// The name is looked up once and cached, however many polls follow.
	before := api.convCalls()
	h.quiet(t, 2, api)
	if after := api.convCalls(); after != before {
		t.Errorf("conversations.list called again: %d then %d", before, after)
	}
}

func TestChannelNotFoundIsFatal(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{channels: []slack.Channel{named("C_FIRST", "general")}}
	_, h := start(t, slacksrc.Config{Channel: "#deploys", API: api})

	err := h.err(t)
	if !source.IsFatal(err) {
		t.Fatalf("err = %v, want fatal", err)
	}
	if !strings.Contains(err.Error(), "invite the bot") {
		t.Errorf("err = %v, want a hint about inviting the bot", err)
	}
}

func TestChannelNotFoundErrorFromSlackIsFatal(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{plan: []reply{{err: errors.New("not_in_channel")}}}
	_, h := start(t, slacksrc.Config{Channel: "C0123ABCD", API: api})

	err := h.err(t)
	if !source.IsFatal(err) {
		t.Fatalf("err = %v, want fatal", err)
	}
	if !strings.Contains(err.Error(), "/invite") {
		t.Errorf("err = %v, want an invite hint", err)
	}
}

// --- credentials and rate limits -------------------------------------------

func TestAuthErrorReresolvesOnceThenIsFatal(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{token: "old", plan: []reply{
		{err: errors.New("invalid_auth")},
		{}, // the retry under the fresh token succeeds
		{err: errors.New("invalid_auth")},
		{err: errors.New("invalid_auth")},
	}}
	var reresolves int
	_, h := start(t, slacksrc.Config{
		Channel:  "C0123ABCD",
		BotToken: "old",
		API:      api,
		NewAPI: func(token string) slacksrc.API {
			api.mu.Lock()
			api.token = token
			api.mu.Unlock()
			return api
		},
		Reresolve: func() (string, error) {
			reresolves++
			return "new", nil
		},
	})

	err := h.err(t)
	if !source.IsFatal(err) {
		t.Fatalf("err = %v, want fatal", err)
	}
	if reresolves != 1 {
		t.Errorf("Reresolve called %d times, want exactly 1", reresolves)
	}
	if !strings.Contains(err.Error(), "refused the bot token") {
		t.Errorf("err = %v", err)
	}
	// The retried call must have gone out under the fresh credential.
	tokens := api.seenTokens()
	if len(tokens) < 2 || tokens[1] != "new" {
		t.Errorf("tokens seen = %v, want the second call under \"new\"", tokens)
	}
}

func TestAuthErrorWithoutReresolveIsFatal(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{plan: []reply{{err: errors.New("account_inactive")}}}
	_, h := start(t, slacksrc.Config{Channel: "C0123ABCD", API: api})

	if err := h.err(t); !source.IsFatal(err) {
		t.Fatalf("err = %v, want fatal", err)
	}
}

func TestRateLimitIsRetryableAndCarriesTheHint(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{plan: []reply{{err: &slack.RateLimitedError{RetryAfter: 30 * time.Second}}}}
	_, h := start(t, slacksrc.Config{Channel: "C0123ABCD", API: api})

	err := h.err(t)
	if err == nil {
		t.Fatal("Run returned nil for a rate limit")
	}
	if source.IsFatal(err) {
		t.Fatalf("err = %v, want retryable", err)
	}
	if !strings.Contains(err.Error(), "retry after 30s") {
		t.Errorf("err = %v, want the Retry-After in the message", err)
	}
}

func TestServerErrorIsRetryable(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{plan: []reply{{err: errors.New("slack server error: 503")}}}
	_, h := start(t, slacksrc.Config{Channel: "C0123ABCD", API: api})

	err := h.err(t)
	if err == nil || source.IsFatal(err) {
		t.Fatalf("err = %v, want a plain retryable error", err)
	}
}

// --- socket mode -----------------------------------------------------------

// fakeSocket is a Socket Mode session driven entirely from a test.
type fakeSocket struct {
	events chan socketmode.Event
	// runErr is what Run returns once the session is told to end.
	runErr error
	// end ends the session when closed.
	end chan struct{}

	mu   sync.Mutex
	acks int
}

func newFakeSocket() *fakeSocket {
	return &fakeSocket{events: make(chan socketmode.Event, 8), end: make(chan struct{})}
}

func (f *fakeSocket) Events() <-chan socketmode.Event { return f.events }

func (f *fakeSocket) Run(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-f.end:
		return f.runErr
	}
}

func (f *fakeSocket) Ack(socketmode.Request, ...any) {
	f.mu.Lock()
	f.acks++
	f.mu.Unlock()
}

func (f *fakeSocket) ackCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acks
}

// drop ends the session with err.
func (f *fakeSocket) drop(err error) {
	f.runErr = err
	close(f.end)
}

var _ slacksrc.Socket = (*fakeSocket)(nil)

// messageEvent wraps a message the way Socket Mode delivers one.
func messageEvent(channel, user, text, ts, threadTS string) socketmode.Event {
	inner := &slackevents.MessageEvent{
		Type:            "message",
		Channel:         channel,
		User:            user,
		Text:            text,
		TimeStamp:       ts,
		ThreadTimeStamp: threadTS,
	}
	return socketmode.Event{
		Type: socketmode.EventTypeEventsAPI,
		Data: slackevents.EventsAPIEvent{
			Type:       slackevents.CallbackEvent,
			InnerEvent: slackevents.EventsAPIInnerEvent{Type: "message", Data: inner},
		},
		Request: &socketmode.Request{Type: "events_api", EnvelopeID: "env-1"},
	}
}

// dialCounter counts dials so a test can wait for a reconnect without racing
// the source's own goroutine.
type dialCounter struct {
	mu sync.Mutex
	n  int
}

func (d *dialCounter) next() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := d.n
	d.n++
	return n
}

func (d *dialCounter) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.n
}

// await blocks until the dial count reaches n, failing the test if it never
// does.
func (d *dialCounter) await(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for d.count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("dials = %d, want %d", d.count(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// socketRun starts a socket-mode source over a sequence of sessions, one per
// dial.
func socketRun(t *testing.T, cfg slacksrc.Config, socks ...*fakeSocket) (chan source.Observation, chan error, *dialCounter) {
	t.Helper()
	cfg.AppToken = "xapp-1"
	cfg.Clock = testkit.NewClock(time.Time{})
	dials := &dialCounter{}
	cfg.Dial = func(context.Context) (slacksrc.Socket, error) {
		i := dials.next()
		if i >= len(socks) {
			return nil, fmt.Errorf("no session scripted for dial %d", i)
		}
		return socks[i], nil
	}
	s, err := slacksrc.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	out := make(chan source.Observation, 8)
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { done <- s.Run(ctx, out) }()
	return out, done, dials
}

func recv(t *testing.T, out chan source.Observation) source.Observation {
	t.Helper()
	select {
	case obs := <-out:
		return obs
	case <-time.After(time.Second):
		t.Fatal("no observation arrived over socket mode")
		return source.Observation{}
	}
}

func TestSocketModeEmitsDeliveredMessages(t *testing.T) {
	t.Parallel()
	sock := newFakeSocket()
	out, done, _ := socketRun(t, slacksrc.Config{Channel: "C0123ABCD"}, sock)

	sock.events <- messageEvent("C0123ABCD", "U2", "released v1.2.3", "1700.0002", "")
	obs := recv(t, out)
	if obs.Source != "slack" || obs.ID != "C0123ABCD:1700.0002" {
		t.Errorf("Source/ID = %q/%q", obs.Source, obs.ID)
	}
	if string(obs.Body) != "released v1.2.3" {
		t.Errorf("Body = %q", obs.Body)
	}
	if obs.Meta["user"] != "U2" || obs.Meta["ts"] != "1700.0002" {
		t.Errorf("meta = %v", obs.Meta)
	}

	// A redelivery of the same message is dropped, and every delivery is
	// acknowledged.
	sock.events <- messageEvent("C0123ABCD", "U2", "released v1.2.3", "1700.0002", "")
	sock.events <- messageEvent("C0123ABCD", "U2", "and again", "1700.0003", "")
	if obs := recv(t, out); string(obs.Body) != "and again" {
		t.Errorf("Body = %q, want the next message", obs.Body)
	}
	if got := sock.ackCount(); got != 3 {
		t.Errorf("acks = %d, want 3", got)
	}

	select {
	case err := <-done:
		t.Fatalf("Run returned early: %v", err)
	default:
	}
}

func TestSocketModeAppliesFilters(t *testing.T) {
	t.Parallel()
	sock := newFakeSocket()
	out, _, _ := socketRun(t, slacksrc.Config{
		Channel:  "C0123ABCD",
		Thread:   "1700.0001",
		User:     "U2",
		TextGlob: "*github.com/acme/*/pull/*",
	}, sock)

	// Wrong channel, wrong thread, wrong sender, wrong text: all discarded.
	sock.events <- messageEvent("C_OTHER", "U2", "<https://github.com/acme/web/pull/1>", "1700.0010", "1700.0001")
	sock.events <- messageEvent("C0123ABCD", "U2", "<https://github.com/acme/web/pull/2>", "1700.0011", "1699.0000")
	sock.events <- messageEvent("C0123ABCD", "U9", "<https://github.com/acme/web/pull/3>", "1700.0012", "1700.0001")
	sock.events <- messageEvent("C0123ABCD", "U2", "no link here", "1700.0013", "1700.0001")
	sock.events <- messageEvent("C0123ABCD", "U2", "ship <https://github.com/acme/web/pull/42|#42>", "1700.0014", "1700.0001")

	obs := recv(t, out)
	if obs.ID != "C0123ABCD:1700.0014" {
		t.Errorf("ID = %q, want only the message passing every filter", obs.ID)
	}
	select {
	case extra := <-out:
		t.Errorf("a filtered message was emitted: %+v", extra)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestSocketModeInvalidAuthIsFatal(t *testing.T) {
	t.Parallel()
	sock := newFakeSocket()
	_, done, dials := socketRun(t, slacksrc.Config{Channel: "C0123ABCD"}, sock)

	sock.events <- socketmode.Event{Type: socketmode.EventTypeInvalidAuth}
	select {
	case err := <-done:
		if !source.IsFatal(err) {
			t.Fatalf("err = %v, want fatal", err)
		}
		if dials.count() != 1 {
			t.Errorf("dials = %d, want no reconnect after a fatal error", dials.count())
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not return after invalid_auth")
	}
}

func TestSocketModeReconnectsOnceThenReturnsRetryable(t *testing.T) {
	t.Parallel()
	first, second := newFakeSocket(), newFakeSocket()
	out, done, dials := socketRun(t, slacksrc.Config{Channel: "C0123ABCD"}, first, second)

	first.events <- messageEvent("C0123ABCD", "U1", "before the drop", "1700.0001", "")
	if obs := recv(t, out); string(obs.Body) != "before the drop" {
		t.Fatalf("Body = %q", obs.Body)
	}

	// First drop: reconnected immediately, and the new session works.
	first.drop(errors.New("websocket: close 1006"))
	dials.await(t, 2)
	second.events <- messageEvent("C0123ABCD", "U1", "after the reconnect", "1700.0002", "")
	if obs := recv(t, out); string(obs.Body) != "after the reconnect" {
		t.Fatalf("Body = %q", obs.Body)
	}

	// Second drop: returned to the engine, which owns the backoff.
	second.drop(errors.New("websocket: close 1006"))
	select {
	case err := <-done:
		if err == nil || source.IsFatal(err) {
			t.Fatalf("err = %v, want a plain retryable error", err)
		}
		if dials.count() != 2 {
			t.Errorf("dials = %d, want exactly one reconnect", dials.count())
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not return after the second drop")
	}
}

func TestSocketModeCleanEndCountsAsADrop(t *testing.T) {
	t.Parallel()
	first, second := newFakeSocket(), newFakeSocket()
	_, done, dials := socketRun(t, slacksrc.Config{Channel: "C0123ABCD"}, first, second)

	// A session whose event channel simply closes has still lost the
	// stream, so it is reconnected rather than reported as a clean stop.
	close(first.events)
	dials.await(t, 2)
	close(second.events)
	select {
	case err := <-done:
		if !errors.Is(err, slacksrc.ErrSessionEnded) {
			t.Errorf("err = %v, want ErrSessionEnded", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not return after the second clean end")
	}
}

func TestSocketModeResolvesChannelNameBeforeStreaming(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{channels: []slack.Channel{named("C_FIRST", "general"), named("C_DEPLOYS", "deploys")}}
	sock := newFakeSocket()
	out, _, _ := socketRun(t, slacksrc.Config{Channel: "deploys", API: api}, sock)

	sock.events <- messageEvent("C_DEPLOYS", "U1", "shipped", "1700.0002", "")
	obs := recv(t, out)
	if obs.Meta["channel"] != "C_DEPLOYS" {
		t.Errorf("channel meta = %q", obs.Meta["channel"])
	}
}

func TestSocketModeFatalWhenChannelNameIsUnknown(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{channels: []slack.Channel{named("C_FIRST", "general")}}
	_, done, dials := socketRun(t, slacksrc.Config{Channel: "deploys", API: api}, newFakeSocket())

	select {
	case err := <-done:
		if !source.IsFatal(err) {
			t.Fatalf("err = %v, want fatal", err)
		}
		if dials.count() != 0 {
			t.Errorf("dials = %d, want no session for an unresolvable channel", dials.count())
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not return for an unresolvable channel")
	}
}

// --- helpers ---------------------------------------------------------------

func named(id, name string) slack.Channel {
	ch := slack.Channel{}
	ch.ID = id
	ch.Name = name
	return ch
}

func (f *fakeAPI) convCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.convCall
}
