package slacksrc

import (
	"context"
	"errors"
	"fmt"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"

	"github.com/peter-trerotola/monitaurus/internal/source"
)

// Socket is one Socket Mode session: a stream of events, a Run that drives it,
// and the acknowledgement Slack expects for each delivered request.
//
// It exists so that the streaming transport can be exercised against a fake
// channel of events, with no WebSocket and no network. [socketmode.Client]
// satisfies it through the adapter [Source] builds by default.
type Socket interface {
	// Events is the channel events arrive on. Closing it ends the session.
	Events() <-chan socketmode.Event
	// Run drives the session until ctx is done or the session fails. A nil
	// return still ends the session, which for a source meant to stay
	// connected is a drop.
	Run(ctx context.Context) error
	// Ack acknowledges one delivered request, which Slack requires within
	// three seconds or it redelivers.
	Ack(req socketmode.Request, payload ...any)
}

// Dialer opens a Socket Mode session.
type Dialer func(ctx context.Context) (Socket, error)

// runSocket streams over Socket Mode until ctx is done.
//
// A dropped session is reconnected immediately exactly once; if the reconnected
// session does not survive either, the error is returned plain so the engine
// applies its backoff and calls Run again.
func (s *Source) runSocket(ctx context.Context, out chan<- source.Observation) error {
	// The socket carries no channel names, so the id has to be known before
	// the first event can be filtered.
	if err := s.resolveChannel(ctx); err != nil {
		return err
	}

	reconnected := false
	for {
		err := s.session(ctx, out)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			err = ErrSessionEnded
		}
		if source.IsFatal(err) || reconnected {
			return err
		}
		// One immediate reconnect. Backoff beyond this is the engine's.
		reconnected = true
	}
}

// session opens one Socket Mode session and emits until it ends.
func (s *Source) session(ctx context.Context, out chan<- source.Observation) error {
	sock, err := s.dial(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.wrap("open socket mode session", err)
	}
	if sock == nil {
		return errors.New("slacksrc: dialer returned no session")
	}

	sessCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Buffered, so the driver goroutine can always finish even when the
	// loop below has already returned for another reason.
	done := make(chan error, 1)
	go func() { done <- sock.Run(sessCtx) }()

	events := sock.Events()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return s.wrap("socket mode session", err)
			}
			return ErrSessionEnded
		case ev, ok := <-events:
			if !ok {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return ErrSessionEnded
			}
			obs, err := s.handle(sock, ev)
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

// handle turns one Socket Mode event into the observations it implies.
//
// Events the client raises about its own connection are informational: the
// managed client reconnects on its own, and a session that truly ends is seen
// by the loop above as Run returning. A rejected credential is the exception —
// no reconnection fixes it, so it is fatal.
func (s *Source) handle(sock Socket, ev socketmode.Event) ([]source.Observation, error) {
	switch ev.Type {
	case socketmode.EventTypeInvalidAuth:
		return nil, source.Fatal(fmt.Errorf(
			"slacksrc: %s: slack refused the app-level token for socket mode; check the xapp- token and its connections:write scope", s.target()))
	case socketmode.EventTypeEventsAPI:
		// Slack redelivers anything unacknowledged within three
		// seconds, so the acknowledgement goes out before any work.
		if ev.Request != nil {
			sock.Ack(*ev.Request)
		}
		m, ok := messageFromEvent(s.channelID, ev)
		if !ok {
			return nil, nil
		}
		// A socket event has no baseline to establish — it describes
		// something that just happened — but it can be redelivered, so
		// the seen set still decides.
		if !s.seen.add(s.id(m)) {
			return nil, nil
		}
		if !s.matches(m) {
			return nil, nil
		}
		return []source.Observation{s.observe(m)}, nil
	default:
		return nil, nil
	}
}

// messageFromEvent pulls a channel message out of an Events API event, if that
// is what it is.
//
// An edit arrives as a "message_changed" wrapper around the new text under the
// original message's ts; the wrapper is unwrapped so the text is the message's,
// and the unchanged ts means the seen set treats the edit as already reported.
func messageFromEvent(channel string, ev socketmode.Event) (message, bool) {
	api, ok := ev.Data.(slackevents.EventsAPIEvent)
	if !ok {
		return message{}, false
	}
	msg, ok := api.InnerEvent.Data.(*slackevents.MessageEvent)
	if !ok || msg == nil {
		return message{}, false
	}
	if msg.SubType == "message_changed" && msg.Message != nil {
		inner := *msg.Message
		if inner.Channel == "" {
			inner.Channel = msg.Channel
		}
		msg = &inner
	}
	if msg.TimeStamp == "" {
		return message{}, false
	}
	ch := msg.Channel
	if ch == "" {
		ch = channel
	}
	return message{
		channel:  ch,
		user:     msg.User,
		username: msg.Username,
		botID:    msg.BotID,
		text:     msg.Text,
		ts:       msg.TimeStamp,
		threadTS: msg.ThreadTimeStamp,
		subtype:  msg.SubType,
	}, true
}

// realDial opens a Socket Mode session against Slack itself.
func (s *Source) realDial(context.Context) (Socket, error) {
	opts := []slack.Option{slack.OptionAppLevelToken(s.cfg.AppToken)}
	if s.cfg.APIURL != "" {
		opts = append(opts, slack.OptionAPIURL(s.cfg.APIURL))
	}
	if s.cfg.HTTPClient != nil {
		opts = append(opts, slack.OptionHTTPClient(s.cfg.HTTPClient))
	}
	return &managedSocket{client: socketmode.New(slack.New(s.cfg.BotToken, opts...))}, nil
}

// managedSocket adapts [socketmode.Client] to [Socket].
type managedSocket struct {
	client *socketmode.Client
}

func (m *managedSocket) Events() <-chan socketmode.Event { return m.client.Events }

func (m *managedSocket) Run(ctx context.Context) error { return m.client.RunContext(ctx) }

func (m *managedSocket) Ack(req socketmode.Request, payload ...any) {
	m.client.Ack(req, payload...)
}

var _ Socket = (*managedSocket)(nil)
