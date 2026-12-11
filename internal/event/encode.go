package event

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"unicode/utf8"
)

// DefaultMaxPayloadBytes is the default ceiling on an event's payload field.
const DefaultMaxPayloadBytes = 64 << 10 // 64 KiB

// Encoder writes events as NDJSON, routing each kind to the right stream and
// passing every line through a [Redactor].
//
// Event-stream kinds (open, match, keepalive, done) go to the event writer,
// which is stdout in the CLI. Diagnostic kinds (log, error) go to the
// diagnostic writer, which is stderr. Keeping them apart is what lets an agent
// pipe stdout straight into a JSON parser while a human still sees the noise.
//
// An Encoder is safe for concurrent use.
type Encoder struct {
	mu          sync.Mutex
	events      io.Writer
	diagnostics io.Writer
	redactor    *Redactor
	maxPayload  int
}

// NewEncoder returns an encoder writing event-stream lines to events and
// diagnostic lines to diagnostics. A nil writer discards its stream. The
// payload ceiling starts at [DefaultMaxPayloadBytes] and the redactor starts
// empty; use [Encoder.SetMaxPayloadBytes] and [Encoder.Redactor] to change
// them.
func NewEncoder(events, diagnostics io.Writer) *Encoder {
	return &Encoder{
		events:      events,
		diagnostics: diagnostics,
		redactor:    NewRedactor(),
		maxPayload:  DefaultMaxPayloadBytes,
	}
}

// Redactor returns the encoder's redactor, so callers can register secrets.
func (e *Encoder) Redactor() *Redactor { return e.redactor }

// SetMaxPayloadBytes caps how many bytes of payload an event may carry. A
// value of zero or less restores [DefaultMaxPayloadBytes].
func (e *Encoder) SetMaxPayloadBytes(n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n <= 0 {
		n = DefaultMaxPayloadBytes
	}
	e.maxPayload = n
}

// MaxPayloadBytes returns the current payload ceiling.
func (e *Encoder) MaxPayloadBytes() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.maxPayload
}

// Encode marshals ev, truncating its payload if needed, redacts the resulting
// line and writes it — with a trailing newline — to the stream its kind
// belongs on.
func (e *Encoder) Encode(ev Event) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	ev.TS = ev.TS.UTC()
	if len(ev.Payload) > e.maxPayload {
		ev.Payload = truncatePayload(ev.Payload, e.maxPayload)
	}

	line, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal %s event: %w", ev.Event, err)
	}
	line = e.redactor.RedactBytes(line)

	w := e.events
	if ev.Event.Diagnostic() {
		w = e.diagnostics
	}
	if w == nil {
		return nil
	}
	if _, err := w.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write %s event: %w", ev.Event, err)
	}
	return nil
}

// EncodePayload renders body as an event payload: the bytes verbatim when they
// are valid JSON, and a JSON string otherwise. Invalid UTF-8 is replaced so the
// result is always encodable. A nil or empty body yields a nil payload.
func EncodePayload(body []byte) json.RawMessage {
	if len(body) == 0 {
		return nil
	}
	if json.Valid(body) {
		return json.RawMessage(bytes.TrimSpace(body))
	}
	s := string(body)
	if !utf8.ValidString(s) {
		s = string([]rune(s))
	}
	quoted, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	return json.RawMessage(quoted)
}

// truncatePayload replaces an oversized payload with a marker object that
// records the original size and keeps a prefix, so the line stays valid JSON
// and a consumer can tell truncation happened.
func truncatePayload(p json.RawMessage, max int) json.RawMessage {
	preview := string(p)
	// Leave room for the marker's own keys.
	limit := max / 2
	if limit < 1 {
		limit = 1
	}
	if len(preview) > limit {
		preview = preview[:limit]
	}
	for !utf8.ValidString(preview) && len(preview) > 0 {
		preview = preview[:len(preview)-1]
	}
	marker := struct {
		Truncated bool   `json:"truncated"`
		Bytes     int    `json:"bytes"`
		Preview   string `json:"preview"`
	}{Truncated: true, Bytes: len(p), Preview: preview}
	out, err := json.Marshal(marker)
	if err != nil {
		return json.RawMessage(`{"truncated":true}`)
	}
	return out
}
