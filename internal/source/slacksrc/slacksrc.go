// Package slacksrc observes a Slack channel and turns every message it sees
// into a [source.Observation].
//
// # Two transports, one observation
//
// Slack can be watched two ways and this package supports both, producing the
// identical observation either way:
//
//   - Socket Mode, used when [Config.AppToken] is set. An app-level token opens
//     a WebSocket over which Slack pushes message events the moment they are
//     posted, with no polling and no public endpoint. This is the preferred
//     transport.
//   - Web API polling, used when [Config.AppToken] is empty. conversations.history
//     (or conversations.replies, when [Config.Thread] narrows the watch to one
//     thread) is called once per [Config.Interval].
//
// # Baseline and dedupe
//
// Starting a watch must not replay history, so the first poll only records
// which messages are already there and emits nothing. After that, a message is
// emitted the first time its timestamp is seen. As in internal/source/ghsrc the
// memory is a bounded, insertion-ordered set of the last [SeenLimit]
// identifiers rather than a high-water timestamp, because Slack can restate a
// message (a Socket Mode redelivery, a thread read that overlaps the previous
// one) and because an edited message keeps its original ts.
//
// # Filters
//
// [Config.Thread], [Config.User] and [Config.TextGlob] narrow what is emitted.
// They are source-side filters, not matchers: they decide what this source even
// looks at, while whether an observation satisfies a condition still belongs to
// internal/match. The glob is matched against the message text and against each
// URL the text contains, both as written and with the scheme stripped, so
// `*github.com/acme/*/pull/*` matches a pull request link pasted into a
// message.
//
// # Failure classification
//
// In keeping with the source contract this package holds no retry or backoff
// policy. A credential Slack refuses is re-resolved once through
// [Config.Reresolve] and then becomes a [source.FatalError]; a channel that
// does not exist, or that the bot was never invited to, is fatal with a hint
// saying so; a rate limit, a 5xx and a network failure come back as plain
// retryable errors — including the Retry-After Slack reported, in the message,
// because the waiting itself is the engine's job. A dropped Socket Mode session
// is reconnected immediately exactly once per [Source.Run]; a second drop is
// returned so the engine backs off.
package slacksrc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/slack-go/slack"

	"github.com/peter-trerotola/monitaurus/internal/clock"
	"github.com/peter-trerotola/monitaurus/internal/source"
)

// SourceKind is the value every observation carries in [source.Observation.Source].
const SourceKind = "slack"

// SeenLimit is how many message identifiers a source remembers per run. See
// the package documentation for why a bounded id set is used instead of a
// high-water timestamp.
const SeenLimit = 500

// PageSize is the number of messages requested from one history or replies
// call.
const PageSize = 100

// ChannelPageSize is the number of conversations requested per page while
// resolving a channel name to its id.
const ChannelPageSize = 200

// MaxChannelPages bounds the conversations.list walk, so an enormous workspace
// cannot turn one name resolution into an unbounded number of API calls.
const MaxChannelPages = 20

// ErrSessionEnded reports that a Socket Mode session ended. A Slack source is
// meant to stay connected, so a clean end is treated as a drop rather than as a
// clean stop.
var ErrSessionEnded = errors.New("slacksrc: socket mode session ended")

// channelIDPattern matches a Slack conversation id, which is what tells an id
// apart from a channel name without asking Slack.
var channelIDPattern = regexp.MustCompile(`^[CGD][A-Z0-9]{2,}$`)

// API is the slice of the Slack Web API this package uses. [slack.Client]
// satisfies it; tests inject a fake, which is what keeps every test in this
// package off the network.
type API interface {
	AuthTestContext(ctx context.Context) (*slack.AuthTestResponse, error)
	GetConversationsContext(ctx context.Context, params *slack.GetConversationsParameters) ([]slack.Channel, string, error)
	GetConversationHistoryContext(ctx context.Context, params *slack.GetConversationHistoryParameters) (*slack.GetConversationHistoryResponse, error)
	GetConversationRepliesContext(ctx context.Context, params *slack.GetConversationRepliesParameters) ([]slack.Message, bool, string, error)
}

// Config describes the channel to watch and how to watch it.
type Config struct {
	// Channel is the channel to read, either a name ("deploys", "#deploys")
	// or a conversation id ("C0123ABCD"). A name is resolved to an id once,
	// on first use, and the result is cached for the life of the source. It
	// is required.
	Channel string
	// Thread optionally narrows the watch to one thread, named by the
	// parent message's ts. In polling mode the thread is read with
	// conversations.replies; in Socket Mode events outside the thread are
	// discarded.
	Thread string
	// User optionally keeps only messages from one sender, matched
	// case-insensitively against the message's user id, bot id or the
	// username Slack attaches to a bot message.
	User string
	// TextGlob optionally keeps only messages whose text, or one of whose
	// URLs, matches this doublestar glob.
	TextGlob string
	// BotToken is the resolved bot-token value (xoxb-…) the Web API calls
	// authenticate with. Socket Mode needs it too: the token that opens the
	// socket is AppToken, but channel resolution still goes through the Web
	// API.
	BotToken string
	// AppToken is the resolved app-level token (xapp-…). When it is set the
	// source uses Socket Mode; when it is empty the source polls.
	AppToken string
	// Reresolve, when non-nil, fetches the bot token again after Slack
	// rejects it, so a rotated credential takes effect without rebuilding
	// the source. It is consulted at most once per [Source.Run].
	Reresolve func() (string, error)
	// Interval is the delay between the start of one poll and the next. It
	// must be positive in polling mode and is ignored in Socket Mode.
	Interval time.Duration
	// Clock supplies observation timestamps and drives the poll ticker. Nil
	// means the wall clock.
	Clock clock.Clock
	// APIURL overrides the Slack API root, as [slack.OptionAPIURL] takes
	// it. It exists for tests and for a proxy; empty means Slack's own.
	APIURL string
	// HTTPClient performs Web API calls. Nil means [http.DefaultClient].
	HTTPClient *http.Client
	// API, when non-nil, is used instead of a client built from BotToken.
	// It is how a test supplies a fake.
	API API
	// NewAPI, when non-nil, builds the Web API client from a bot token. It
	// is called again after a credential is re-resolved, which is what lets
	// a rotated token take effect. Nil means a real [slack.Client], or the
	// fixed API above.
	NewAPI func(token string) API
	// Dial, when non-nil, opens a Socket Mode session. Nil means a real
	// session built from BotToken and AppToken.
	Dial Dialer
	// SeenLimit overrides [SeenLimit] for the remembered-id set. It is
	// mainly a test knob.
	SeenLimit int
}

// Source watches one Slack channel. It satisfies [source.Source].
type Source struct {
	cfg      Config
	clk      clock.Clock
	newAPI   func(token string) API
	dial     Dialer
	api      API
	glob     string
	identity string

	// channelID is the resolved conversation id, cached after the first
	// successful resolution.
	channelID string
	// channelName is the name the id resolved from, when a name was given.
	channelName string

	// seen remembers reported message ids; see the package documentation.
	seen *seenSet
	// baselined is false until the first successful poll has recorded what
	// already existed. Socket Mode has no baseline: an event that arrives
	// is by definition new.
	baselined bool
	// authRetried records that the credential has already been re-resolved
	// once during this run.
	authRetried bool
}

var _ source.Source = (*Source)(nil)

// New validates cfg and returns the source it describes.
//
// Which transport will be used is decided here, once, so a source never
// switches transports mid-run.
func New(cfg Config) (*Source, error) {
	channel := strings.TrimSpace(cfg.Channel)
	if channel == "" {
		return nil, source.Fatal(errors.New("slacksrc: Channel is required"))
	}
	cfg.Channel = channel
	if cfg.AppToken == "" && cfg.Interval <= 0 {
		return nil, source.Fatal(fmt.Errorf("slacksrc: polling needs a positive Interval, got %s", cfg.Interval))
	}
	if cfg.TextGlob != "" && !doublestar.ValidatePattern(cfg.TextGlob) {
		return nil, source.Fatal(fmt.Errorf("slacksrc: invalid TextGlob %q", cfg.TextGlob))
	}

	clk := cfg.Clock
	if clk == nil {
		clk = clock.New()
	}
	limit := cfg.SeenLimit
	if limit <= 0 {
		limit = SeenLimit
	}

	s := &Source{
		cfg:  cfg,
		clk:  clk,
		glob: cfg.TextGlob,
		seen: newSeenSet(limit),
	}

	switch {
	case cfg.NewAPI != nil:
		s.newAPI = cfg.NewAPI
	case cfg.API != nil:
		// A fixed client cannot be rebuilt, so a re-resolved token
		// reaches it only if the test supplied NewAPI instead.
		s.newAPI = func(string) API { return cfg.API }
	default:
		s.newAPI = s.realAPI
	}
	s.api = s.newAPI(cfg.BotToken)

	s.dial = cfg.Dial
	if s.dial == nil {
		s.dial = s.realDial
	}

	// A conversation id needs no resolution, so it is adopted now; a name
	// is resolved on first use, when there is a context to call under.
	if isChannelID(channel) {
		s.channelID = channel
	} else {
		s.channelName = strings.TrimPrefix(channel, "#")
	}

	s.identity = SourceKind + ":" + channel
	if cfg.Thread != "" {
		s.identity += ":" + cfg.Thread
	}
	return s, nil
}

// realAPI builds a Slack Web API client for token.
func (s *Source) realAPI(token string) API {
	opts := []slack.Option{}
	if s.cfg.APIURL != "" {
		opts = append(opts, slack.OptionAPIURL(s.cfg.APIURL))
	}
	if s.cfg.HTTPClient != nil {
		opts = append(opts, slack.OptionHTTPClient(s.cfg.HTTPClient))
	}
	return slack.New(token, opts...)
}

// isChannelID reports whether a configured channel is already an id.
func isChannelID(v string) bool { return channelIDPattern.MatchString(v) }

// Identity returns "slack:<channel>", with the thread appended when the watch
// is narrowed to one. It is derived from the configuration rather than from the
// resolved id, so it is stable from construction and never contains a token.
func (s *Source) Identity() string { return s.identity }

// SocketMode reports whether this source will stream over Socket Mode rather
// than poll. It exists so logs and tests can see which transport was chosen.
func (s *Source) SocketMode() bool { return s.cfg.AppToken != "" }

// ChannelID returns the resolved conversation id, or the empty string before
// the first resolution.
func (s *Source) ChannelID() string { return s.channelID }

// Run observes until ctx is done, over whichever transport the configuration
// chose.
func (s *Source) Run(ctx context.Context, out chan<- source.Observation) error {
	if s.SocketMode() {
		return s.runSocket(ctx, out)
	}
	return s.runPoll(ctx, out)
}

// runPoll polls the Web API on the configured interval. The first poll goes out
// immediately and establishes the baseline; later ones are one interval apart.
func (s *Source) runPoll(ctx context.Context, out chan<- source.Observation) error {
	tick := s.clk.After(0)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick:
			tick = s.clk.After(s.cfg.Interval)
			obs, err := s.poll(ctx)
			if err != nil {
				return err
			}
			for _, o := range obs {
				select {
				case out <- o:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
	}
}

// poll makes one Web API call and turns its messages into the observations they
// imply.
func (s *Source) poll(ctx context.Context) ([]source.Observation, error) {
	if err := s.resolveChannel(ctx); err != nil {
		return nil, err
	}

	msgs, err := s.read(ctx)
	if err != nil {
		return nil, err
	}

	// Slack returns history newest first; emission is oldest first so that
	// a run reports what happened in the order it happened.
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].ts < msgs[j].ts })

	first := !s.baselined
	s.baselined = true

	var obs []source.Observation
	for _, m := range msgs {
		// Every message is recorded, matching or not: the baseline is
		// about what already existed, not about what was interesting.
		if !s.seen.add(s.id(m)) || first {
			continue
		}
		if !s.matches(m) {
			continue
		}
		obs = append(obs, s.observe(m))
	}
	return obs, nil
}

// read fetches one page of the watched conversation: the thread when one is
// configured, the channel's recent history otherwise.
func (s *Source) read(ctx context.Context) ([]message, error) {
	var msgs []message
	err := s.withAuthRetry(func() error {
		if s.cfg.Thread != "" {
			raw, _, _, err := s.api.GetConversationRepliesContext(ctx, &slack.GetConversationRepliesParameters{
				ChannelID: s.channelID,
				Timestamp: s.cfg.Thread,
				Limit:     PageSize,
			})
			if err != nil {
				return err
			}
			msgs = fromMessages(s.channelID, raw)
			return nil
		}
		resp, err := s.api.GetConversationHistoryContext(ctx, &slack.GetConversationHistoryParameters{
			ChannelID: s.channelID,
			Limit:     PageSize,
		})
		if err != nil {
			return err
		}
		if resp == nil {
			return errors.New("slack returned no history payload")
		}
		if rerr := resp.Err(); rerr != nil {
			return rerr
		}
		msgs = fromMessages(s.channelID, resp.Messages)
		return nil
	})
	if err != nil {
		return nil, s.wrap("read "+s.target(), err)
	}
	return msgs, nil
}

// resolveChannel turns a channel name into a conversation id, once.
//
// A name that no conversation in the workspace answers to can never work, so it
// is fatal rather than retried forever.
func (s *Source) resolveChannel(ctx context.Context) error {
	if s.channelID != "" {
		return nil
	}

	want := strings.ToLower(s.channelName)
	var found string
	err := s.withAuthRetry(func() error {
		cursor := ""
		for page := 0; page < MaxChannelPages; page++ {
			channels, next, err := s.api.GetConversationsContext(ctx, &slack.GetConversationsParameters{
				Cursor:          cursor,
				Limit:           ChannelPageSize,
				ExcludeArchived: true,
				Types:           []string{"public_channel", "private_channel"},
			})
			if err != nil {
				return err
			}
			for _, ch := range channels {
				if strings.ToLower(ch.Name) == want {
					found = ch.ID
					return nil
				}
			}
			if next == "" {
				return nil
			}
			cursor = next
		}
		return nil
	})
	if err != nil {
		return s.wrap("resolve channel "+s.cfg.Channel, err)
	}
	if found == "" {
		return source.Fatal(fmt.Errorf(
			"slacksrc: no channel named %q is visible to this token; check the name, and invite the bot to the channel (/invite @yourbot)",
			s.cfg.Channel))
	}
	s.channelID = found
	return nil
}

// withAuthRetry runs fn, re-resolving the bot token and retrying once if Slack
// refuses the credential. It returns the raw Slack error; classification into
// fatal or retryable is the caller's, through [Source.wrap].
func (s *Source) withAuthRetry(fn func() error) error {
	err := fn()
	if err == nil || classify(err) != kindAuth || s.authRetried {
		return err
	}
	s.authRetried = true
	if s.cfg.Reresolve == nil {
		return err
	}
	token, rerr := s.cfg.Reresolve()
	if rerr != nil {
		return fmt.Errorf("re-resolve bot token after %w: %w", err, rerr)
	}
	s.cfg.BotToken = token
	s.api = s.newAPI(token)
	return fn()
}

// target names what this source is watching, for error messages.
func (s *Source) target() string {
	if s.cfg.Thread != "" {
		return s.cfg.Channel + " thread " + s.cfg.Thread
	}
	return s.cfg.Channel
}

// id is the observation identifier for a message: the channel and the ts, which
// is the pair Slack itself treats as a message's identity.
func (s *Source) id(m message) string { return m.channel + ":" + m.ts }

// observe turns a message into the observation it is.
func (s *Source) observe(m message) source.Observation {
	meta := map[string]string{
		"channel": m.channel,
		"ts":      m.ts,
	}
	if s.channelName != "" {
		meta["channel_name"] = s.channelName
	}
	if m.user != "" {
		meta["user"] = m.user
	}
	if m.threadTS != "" {
		meta["thread_ts"] = m.threadTS
	}
	if m.botID != "" {
		meta["bot_id"] = m.botID
	}
	if m.username != "" {
		meta["username"] = m.username
	}
	if m.subtype != "" {
		meta["subtype"] = m.subtype
	}
	// The workspace domain is needed for a full permalink and costs an API
	// call, so only the path — which is derivable from what we already have
	// — is reported.
	if p := archivePath(m.channel, m.ts); p != "" {
		meta["archive_path"] = p
	}
	if urls := extractURLs(m.text); len(urls) > 0 {
		meta["urls"] = strings.Join(urls, " ")
	}

	return source.Observation{
		Source: SourceKind,
		Target: s.cfg.Channel,
		At:     s.clk.Now(),
		ID:     s.id(m),
		Body:   []byte(m.text),
		Meta:   meta,
	}
}

// archivePath builds the message's path under a workspace's archive, such as
// "/archives/C0123ABCD/p1700000000000100". Prefixing it with the workspace's
// own host yields a permalink.
func archivePath(channel, ts string) string {
	if channel == "" || ts == "" {
		return ""
	}
	return "/archives/" + channel + "/p" + strings.ReplaceAll(ts, ".", "")
}

// matches reports whether a message passes this source's filters.
func (s *Source) matches(m message) bool {
	if s.channelID != "" && m.channel != "" && m.channel != s.channelID {
		return false
	}
	if t := s.cfg.Thread; t != "" && m.threadTS != t && m.ts != t {
		return false
	}
	if u := s.cfg.User; u != "" && !senderIs(m, u) {
		return false
	}
	if s.glob != "" && !globMatches(s.glob, m.text) {
		return false
	}
	return true
}

// senderIs reports whether a message came from the named sender, which may be
// spelled as a user id, a bot id or the username on a bot message.
func senderIs(m message, want string) bool {
	want = strings.TrimPrefix(strings.TrimSpace(want), "@")
	for _, have := range []string{m.user, m.botID, m.username} {
		if have != "" && strings.EqualFold(have, want) {
			return true
		}
	}
	return false
}

// globMatches reports whether pattern matches the message text or any URL in
// it.
//
// A URL is tried as written and with its scheme stripped, because doublestar
// treats "/" as a path separator: "*github.com/acme/*/pull/*" cannot reach
// across the "//" of "https://", but matches the stripped form exactly.
func globMatches(pattern, text string) bool {
	if ok, err := doublestar.Match(pattern, text); err == nil && ok {
		return true
	}
	for _, u := range extractURLs(text) {
		for _, cand := range []string{u, stripScheme(u)} {
			if ok, err := doublestar.Match(pattern, cand); err == nil && ok {
				return true
			}
		}
	}
	return false
}

// stripScheme removes a leading "scheme://" so that a glob written in terms of
// host and path matches.
func stripScheme(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		return u[i+3:]
	}
	return u
}

// urlPattern finds http and https URLs in message text. Slack writes a link as
// <https://host/path|label>, so the run stops at the delimiters that form.
var urlPattern = regexp.MustCompile(`https?://[^\s<>|"'\x60]+`)

// extractURLs returns the URLs a message's text contains, in order, without
// duplicates.
func extractURLs(text string) []string {
	found := urlPattern.FindAllString(text, -1)
	if len(found) == 0 {
		return nil
	}
	out := make([]string, 0, len(found))
	seen := make(map[string]struct{}, len(found))
	for _, u := range found {
		// Slack-escaped text and ordinary prose both leave trailing
		// punctuation attached to a URL.
		u = strings.TrimRight(u, ".,;:!?)]}")
		if u == "" {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

// message is the handful of fields this package needs out of a Slack message,
// shared by both transports so that they produce identical observations.
type message struct {
	channel  string
	user     string
	username string
	botID    string
	text     string
	ts       string
	threadTS string
	subtype  string
}

// fromMessages converts Web API messages into the internal form.
func fromMessages(channel string, raw []slack.Message) []message {
	out := make([]message, 0, len(raw))
	for _, m := range raw {
		if m.Timestamp == "" {
			// Without a ts there is nothing to dedupe on and no way
			// to name the message, so it is not reportable.
			continue
		}
		out = append(out, message{
			channel:  channel,
			user:     m.User,
			username: m.Username,
			botID:    m.BotID,
			text:     m.Text,
			ts:       m.Timestamp,
			threadTS: m.ThreadTimestamp,
			subtype:  m.SubType,
		})
	}
	return out
}

// seenSet is a bounded, insertion-ordered set of message identifiers.
//
// Membership, not a timestamp watermark, decides whether a message is new, so a
// redelivered or late-surfacing message is still handled correctly. Once the
// set is full the oldest insertion is dropped, which is the only way a message
// can be reported twice.
type seenSet struct {
	limit int
	ids   map[string]struct{}
	order []string
}

func newSeenSet(limit int) *seenSet {
	return &seenSet{limit: limit, ids: make(map[string]struct{}, limit)}
}

// add records id and reports whether it was new.
func (s *seenSet) add(id string) bool {
	if _, ok := s.ids[id]; ok {
		return false
	}
	s.ids[id] = struct{}{}
	s.order = append(s.order, id)
	if len(s.order) > s.limit {
		drop := len(s.order) - s.limit
		for _, old := range s.order[:drop] {
			delete(s.ids, old)
		}
		s.order = append([]string(nil), s.order[drop:]...)
	}
	return true
}
