package event

import (
	"strings"
	"sync"
)

// Redactor replaces registered secret values with a stable placeholder.
//
// Every line an [Encoder] writes passes through its redactor, so a token that
// leaks into a response body or an error message never reaches stdout, stderr
// or the on-disk state file verbatim. A Redactor is safe for concurrent use;
// the zero value is ready to use and redacts nothing.
type Redactor struct {
	mu      sync.RWMutex
	names   []string
	secrets []string
}

// NewRedactor returns an empty redactor.
func NewRedactor() *Redactor { return &Redactor{} }

// MinSecretLength is the shortest secret Register accepts. A one- or
// two-character "secret" (a stub value in a fixture, a CI placeholder) occurs
// incidentally in almost every line — keys, timestamps, the word "event" —
// so replacing it would shred the NDJSON stream instead of protecting it.
const MinSecretLength = 4

// Register records secret under name, so later output replaces every
// occurrence of secret with "[redacted:name]".
//
// Empty secrets and secrets shorter than [MinSecretLength] are ignored, as
// are duplicate registrations of the same (name, secret) pair. Longer
// secrets are redacted first, so a secret that contains another is not
// partially rewritten.
func (r *Redactor) Register(name, secret string) {
	if r == nil || len(secret) < MinSecretLength {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, s := range r.secrets {
		if s == secret && r.names[i] == name {
			return
		}
	}
	// Insert keeping secrets sorted by descending length.
	idx := len(r.secrets)
	for i, s := range r.secrets {
		if len(secret) > len(s) {
			idx = i
			break
		}
	}
	r.secrets = append(r.secrets, "")
	r.names = append(r.names, "")
	copy(r.secrets[idx+1:], r.secrets[idx:])
	copy(r.names[idx+1:], r.names[idx:])
	r.secrets[idx] = secret
	r.names[idx] = name
}

// Len returns how many secrets are registered.
func (r *Redactor) Len() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.secrets)
}

// Redact returns s with every registered secret replaced by its placeholder.
func (r *Redactor) Redact(s string) string {
	if r == nil {
		return s
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for i, secret := range r.secrets {
		if !strings.Contains(s, secret) {
			continue
		}
		s = strings.ReplaceAll(s, secret, "[redacted:"+r.names[i]+"]")
	}
	return s
}

// RedactBytes returns b with every registered secret replaced by its
// placeholder. The input is not modified.
func (r *Redactor) RedactBytes(b []byte) []byte {
	if r == nil || r.Len() == 0 {
		return b
	}
	return []byte(r.Redact(string(b)))
}
