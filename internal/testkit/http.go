package testkit

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// Response is one scripted HTTP reply.
//
// A response is either a plain body or a server-sent-events stream, decided by
// whether SSE is populated. When a script runs out of responses the last one
// repeats, so a polling test does not have to script every poll.
type Response struct {
	// Status is the HTTP status code. Zero means 200.
	Status int
	// Body is the response body, used when SSE is empty.
	Body string
	// Header holds extra response headers.
	Header map[string]string
	// SSE, when non-empty, makes this a text/event-stream response. Each
	// element is written as one `data:` frame and flushed.
	SSE []string
	// KillAfter, when greater than zero, closes the connection abruptly
	// after that many SSE frames, simulating a mid-stream death. Frames
	// beyond it are never written.
	KillAfter int
}

// HTTPServer is a scripted HTTP test server.
type HTTPServer struct {
	*httptest.Server

	mu        sync.Mutex
	responses []Response
	calls     int
	requests  []*http.Request
}

// NewHTTPServer starts a server that replies with responses in order, repeating
// the last one once exhausted. It is shut down when the test finishes.
func NewHTTPServer(t *testing.T, responses ...Response) *HTTPServer {
	t.Helper()
	if len(responses) == 0 {
		responses = []Response{{Status: http.StatusOK, Body: "{}"}}
	}
	s := &HTTPServer{responses: responses}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Calls returns how many requests the server has handled.
func (s *HTTPServer) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// Requests returns the requests handled so far, oldest first. Bodies are not
// retained.
func (s *HTTPServer) Requests() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*http.Request, len(s.requests))
	copy(out, s.requests)
	return out
}

func (s *HTTPServer) next(r *http.Request) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.calls
	s.calls++
	s.requests = append(s.requests, r.Clone(r.Context()))
	if idx >= len(s.responses) {
		idx = len(s.responses) - 1
	}
	return s.responses[idx]
}

func (s *HTTPServer) serve(w http.ResponseWriter, r *http.Request) {
	resp := s.next(r)
	status := resp.Status
	if status == 0 {
		status = http.StatusOK
	}
	for k, v := range resp.Header {
		w.Header().Set(k, v)
	}

	if len(resp.SSE) == 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp.Body))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(status)
	flusher, ok := w.(http.Flusher)
	if !ok {
		panic("testkit: SSE response requires a flushable ResponseWriter")
	}
	for i, frame := range resp.SSE {
		if resp.KillAfter > 0 && i >= resp.KillAfter {
			// Abruptly end the stream: panicking with
			// http.ErrAbortHandler closes the connection without a
			// clean terminator, which is what a killed upstream
			// looks like to a client.
			panic(http.ErrAbortHandler)
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
		flusher.Flush()
	}
}
