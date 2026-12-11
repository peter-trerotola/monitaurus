package testkit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

// WSServer is a websocket test server that echoes what it receives and can
// push unsolicited messages.
type WSServer struct {
	*httptest.Server

	// Greeting is sent to every client immediately after the handshake,
	// when non-empty.
	Greeting string

	mu    sync.Mutex
	conns int
}

// NewWSServer starts an echo websocket server. It is shut down when the test
// finishes. Use [WSServer.URL] for the http:// form and [WSServer.WSURL] for
// the ws:// form most clients expect.
func NewWSServer(t *testing.T, greeting string) *WSServer {
	t.Helper()
	s := &WSServer{Greeting: greeting}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// WSURL returns the server's address with a ws:// scheme.
func (s *WSServer) WSURL() string {
	return "ws" + strings.TrimPrefix(s.URL, "http")
}

// Conns returns how many clients have connected.
func (s *WSServer) Conns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns
}

func (s *WSServer) serve(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()

	s.mu.Lock()
	s.conns++
	s.mu.Unlock()

	ctx := r.Context()
	if s.Greeting != "" {
		if err := c.Write(ctx, websocket.MessageText, []byte(s.Greeting)); err != nil {
			return
		}
	}
	for {
		typ, msg, err := c.Read(ctx)
		if err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) || errors.Is(err, context.Canceled) {
				return
			}
			return
		}
		if err := c.Write(ctx, typ, msg); err != nil {
			return
		}
	}
}
