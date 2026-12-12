package event

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite golden files")

// fixedTS is the timestamp every golden file uses, so the files are stable.
var fixedTS = time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC)

// sample returns a representative event of each kind, exercising every field
// that kind is allowed to carry.
func sample(k Kind) Event {
	switch k {
	case KindOpen:
		ev := New(KindOpen, fixedTS)
		ev.Condition = "ci-green,deploy-done"
		return ev
	case KindMatch:
		ev := New(KindMatch, fixedTS)
		ev.Seq = 7
		ev.Condition = "ci-green"
		ev.Source = "http"
		ev.Target = "https://api.example.com/runs/42"
		ev.Matched = map[string]string{"ci-green": "true"}
		ev.Extracted = map[string]string{"conclusion": "success", "sha": "abc123"}
		ev.Payload = EncodePayload([]byte(`{"status":"completed","conclusion":"success"}`))
		return ev
	case KindKeepalive:
		return New(KindKeepalive, fixedTS)
	case KindError:
		return Errorf(fixedTS, errors.New(`condition "ci-green": dial tcp: connection refused`))
	case KindDone:
		return Done(fixedTS, 0, "matched")
	case KindLog:
		return Log(fixedTS, `condition "ci-green" failed (attempt 2), retrying in 1s`)
	default:
		panic("no sample for kind " + string(k))
	}
}

func TestGoldenEveryKind(t *testing.T) {
	for _, k := range Kinds() {
		t.Run(string(k), func(t *testing.T) {
			var events, diags bytes.Buffer
			enc := NewEncoder(&events, &diags)
			ev := sample(k)
			if err := enc.Encode(ev); err != nil {
				t.Fatalf("encode: %v", err)
			}

			// The kind decides which stream the line lands on.
			got, other := events.String(), diags.String()
			if k.Diagnostic() {
				got, other = other, got
			}
			if other != "" {
				t.Errorf("kind %s wrote to the wrong stream: %q", k, other)
			}
			if !strings.HasSuffix(got, "\n") {
				t.Errorf("line is not newline-terminated: %q", got)
			}
			if strings.Count(got, "\n") != 1 {
				t.Errorf("NDJSON requires exactly one line, got %q", got)
			}

			path := filepath.Join("testdata", string(k)+".json")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatalf("write golden: %v", err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden (re-run with -update): %v", err)
			}
			if got != string(want) {
				t.Errorf("golden mismatch\n got: %s\nwant: %s", got, want)
			}
		})
	}
}

// TestGoldenRoundTrips checks each golden line parses back to an equivalent
// event, so the files document a real wire format rather than a snapshot of a
// marshalling accident.
func TestGoldenRoundTrips(t *testing.T) {
	for _, k := range Kinds() {
		t.Run(string(k), func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", string(k)+".json"))
			if err != nil {
				t.Fatalf("read golden: %v", err)
			}
			var got Event
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("unmarshal golden: %v", err)
			}
			if got.Event != k {
				t.Errorf("discriminator = %q, want %q", got.Event, k)
			}
			if !got.TS.Equal(fixedTS) {
				t.Errorf("ts = %s, want %s", got.TS, fixedTS)
			}
			// ts must be RFC3339Nano in UTC.
			var probe map[string]json.RawMessage
			if err := json.Unmarshal(raw, &probe); err != nil {
				t.Fatalf("unmarshal probe: %v", err)
			}
			var ts string
			if err := json.Unmarshal(probe["ts"], &ts); err != nil {
				t.Fatalf("ts is not a string: %v", err)
			}
			if !strings.HasSuffix(ts, "Z") {
				t.Errorf("ts %q is not UTC", ts)
			}
			if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
				t.Errorf("ts %q is not RFC3339Nano: %v", ts, err)
			}
		})
	}
}

// TestSeqOnlyOnMatch guards the rule that sequence numbers belong to match
// events alone.
func TestSeqOnlyOnMatch(t *testing.T) {
	for _, k := range Kinds() {
		raw, err := os.ReadFile(filepath.Join("testdata", string(k)+".json"))
		if err != nil {
			t.Fatalf("read golden %s: %v", k, err)
		}
		hasSeq := bytes.Contains(raw, []byte(`"seq"`))
		if want := k == KindMatch; hasSeq != want {
			t.Errorf("kind %s: has seq = %v, want %v", k, hasSeq, want)
		}
	}
}

// TestExitCodeOnlyOnDone guards the rule that exit_code and reason belong to
// done events alone, and that a zero exit code is still emitted.
func TestExitCodeOnlyOnDone(t *testing.T) {
	for _, k := range Kinds() {
		raw, err := os.ReadFile(filepath.Join("testdata", string(k)+".json"))
		if err != nil {
			t.Fatalf("read golden %s: %v", k, err)
		}
		hasExit := bytes.Contains(raw, []byte(`"exit_code"`))
		if want := k == KindDone; hasExit != want {
			t.Errorf("kind %s: has exit_code = %v, want %v", k, hasExit, want)
		}
	}
	if !bytes.Contains(mustGolden(t, KindDone), []byte(`"exit_code":0`)) {
		t.Error("a zero exit code must still be emitted on done events")
	}
}

func mustGolden(t *testing.T, k Kind) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", string(k)+".json"))
	if err != nil {
		t.Fatalf("read golden %s: %v", k, err)
	}
	return raw
}

// TestSchemaIsAdditive asserts the two sides of the additive-only promise:
// unknown fields never break a decode, and only "event" and "ts" are ever
// required to be present.
func TestSchemaIsAdditive(t *testing.T) {
	t.Run("unknown fields decode", func(t *testing.T) {
		line := `{"event":"match","ts":"2026-01-02T03:04:05.123456789Z","seq":1,` +
			`"future_field":{"nested":[1,2,3]},"another":"x"}`
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("a future field must not break decoding: %v", err)
		}
		if ev.Event != KindMatch || ev.Seq != 1 {
			t.Errorf("known fields lost: %+v", ev)
		}
	})

	t.Run("unknown kinds decode", func(t *testing.T) {
		var ev Event
		line := `{"event":"something-new","ts":"2026-01-02T03:04:05.123456789Z"}`
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("a future kind must not break decoding: %v", err)
		}
		if ev.Event != "something-new" {
			t.Errorf("kind = %q", ev.Event)
		}
	})

	t.Run("only event and ts are required", func(t *testing.T) {
		// A minimal envelope must encode to exactly the required fields,
		// proving no other field is mandatory.
		var buf bytes.Buffer
		enc := NewEncoder(&buf, &buf)
		if err := enc.Encode(New(KindKeepalive, fixedTS)); err != nil {
			t.Fatalf("encode: %v", err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(buf.Bytes(), &fields); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(fields) != 2 {
			t.Errorf("minimal envelope has fields %v, want only event and ts", keys(fields))
		}
		for _, required := range []string{"event", "ts"} {
			if _, ok := fields[required]; !ok {
				t.Errorf("missing required field %q", required)
			}
		}
	})
}

func keys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestEncoderRedactsEveryStream(t *testing.T) {
	var events, diags bytes.Buffer
	enc := NewEncoder(&events, &diags)
	enc.Redactor().Register("gh-token", "ghp_supersecret")
	enc.Redactor().Register("api-token", "xoxb-abc")

	match := New(KindMatch, fixedTS)
	match.Extracted = map[string]string{"echoed": "token=ghp_supersecret"}
	match.Payload = EncodePayload([]byte(`{"auth":"Bearer ghp_supersecret"}`))
	if err := enc.Encode(match); err != nil {
		t.Fatalf("encode match: %v", err)
	}
	if err := enc.Encode(Log(fixedTS, "posting to the api with xoxb-abc")); err != nil {
		t.Fatalf("encode log: %v", err)
	}

	for name, got := range map[string]string{"events": events.String(), "diagnostics": diags.String()} {
		if strings.Contains(got, "ghp_supersecret") || strings.Contains(got, "xoxb-abc") {
			t.Errorf("%s stream leaked a secret: %s", name, got)
		}
	}
	if !strings.Contains(events.String(), "[redacted:gh-token]") {
		t.Errorf("event stream missing placeholder: %s", events.String())
	}
	if !strings.Contains(diags.String(), "[redacted:api-token]") {
		t.Errorf("diagnostic stream missing placeholder: %s", diags.String())
	}
}

func TestRedactorPrefersLongestSecret(t *testing.T) {
	// A short secret that is a prefix of a long one must not shred the long
	// one into a half-redacted string.
	r := NewRedactor()
	r.Register("short", "abcd")
	r.Register("long", "abcd-def-ghi")

	if got, want := r.Redact("abcd-def-ghi"), "[redacted:long]"; got != want {
		t.Errorf("Redact = %q, want %q", got, want)
	}
	if got, want := r.Redact("abcd"), "[redacted:short]"; got != want {
		t.Errorf("Redact = %q, want %q", got, want)
	}
}

func TestRedactorIgnoresEmptyAndDuplicates(t *testing.T) {
	r := NewRedactor()
	r.Register("empty", "")
	if r.Len() != 0 {
		t.Errorf("empty secret was registered")
	}
	r.Register("a", "secret")
	r.Register("a", "secret")
	if r.Len() != 1 {
		t.Errorf("duplicate registration added an entry: len = %d", r.Len())
	}
	var nilR *Redactor
	if got := nilR.Redact("secret"); got != "secret" {
		t.Errorf("nil redactor changed input: %q", got)
	}
}

func TestPayloadTruncation(t *testing.T) {
	var buf bytes.Buffer
	enc := NewEncoder(&buf, &buf)
	enc.SetMaxPayloadBytes(128)

	big := `{"data":"` + strings.Repeat("x", 4096) + `"}`
	ev := New(KindMatch, fixedTS)
	ev.Payload = EncodePayload([]byte(big))
	if err := enc.Encode(ev); err != nil {
		t.Fatalf("encode: %v", err)
	}

	var decoded Event
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("truncated line must still be valid JSON: %v", err)
	}
	var marker struct {
		Truncated bool   `json:"truncated"`
		Bytes     int    `json:"bytes"`
		Preview   string `json:"preview"`
	}
	if err := json.Unmarshal(decoded.Payload, &marker); err != nil {
		t.Fatalf("unmarshal truncation marker: %v", err)
	}
	if !marker.Truncated {
		t.Error("marker does not report truncation")
	}
	if marker.Bytes != len(big) {
		t.Errorf("marker bytes = %d, want %d", marker.Bytes, len(big))
	}
	if marker.Preview == "" || len(marker.Preview) >= len(big) {
		t.Errorf("preview length = %d, want a non-empty prefix", len(marker.Preview))
	}
}

func TestEncoderDefaultsAndOverrides(t *testing.T) {
	enc := NewEncoder(nil, nil)
	if got := enc.MaxPayloadBytes(); got != DefaultMaxPayloadBytes {
		t.Errorf("default max payload = %d, want %d", got, DefaultMaxPayloadBytes)
	}
	enc.SetMaxPayloadBytes(10)
	if got := enc.MaxPayloadBytes(); got != 10 {
		t.Errorf("max payload = %d, want 10", got)
	}
	enc.SetMaxPayloadBytes(0)
	if got := enc.MaxPayloadBytes(); got != DefaultMaxPayloadBytes {
		t.Errorf("zero must restore the default, got %d", got)
	}
	// Nil writers discard rather than panic.
	if err := enc.Encode(New(KindOpen, fixedTS)); err != nil {
		t.Errorf("encode to nil writer: %v", err)
	}
}

func TestEncodePayload(t *testing.T) {
	tests := []struct {
		name string
		body []byte
		want string
	}{
		{"nil", nil, ""},
		{"empty", []byte{}, ""},
		{"json object", []byte(`{"a":1}`), `{"a":1}`},
		{"json with whitespace", []byte("  {\"a\":1}\n"), `{"a":1}`},
		{"json array", []byte(`[1,2]`), `[1,2]`},
		{"plain text", []byte("not json"), `"not json"`},
		{"text needing escapes", []byte("line\"one\nline two"), `"line\"one\nline two"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := string(EncodePayload(tc.body))
			if got != tc.want {
				t.Errorf("EncodePayload = %q, want %q", got, tc.want)
			}
			if got != "" && !json.Valid([]byte(got)) {
				t.Errorf("EncodePayload produced invalid JSON: %q", got)
			}
		})
	}
}

func TestEncodeNormalisesTimestampToUTC(t *testing.T) {
	zone := time.FixedZone("UTC+7", 7*60*60)
	var buf bytes.Buffer
	enc := NewEncoder(&buf, &buf)
	if err := enc.Encode(Event{Event: KindOpen, TS: fixedTS.In(zone)}); err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !strings.Contains(buf.String(), "2026-01-02T03:04:05.123456789Z") {
		t.Errorf("timestamp was not normalised to UTC: %s", buf.String())
	}
}

func TestKindDiagnostic(t *testing.T) {
	for k, want := range map[Kind]bool{
		KindOpen: false, KindMatch: false, KindKeepalive: false, KindDone: false,
		KindError: true, KindLog: true,
	} {
		if got := k.Diagnostic(); got != want {
			t.Errorf("%s.Diagnostic() = %v, want %v", k, got, want)
		}
	}
}

func TestEncodeReportsWriteFailure(t *testing.T) {
	enc := NewEncoder(failWriter{}, failWriter{})
	if err := enc.Encode(New(KindMatch, fixedTS)); err == nil {
		t.Error("a failed write must surface as an error")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }
