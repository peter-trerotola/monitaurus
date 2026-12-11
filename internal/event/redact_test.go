package event

import "testing"

func TestRegisterIgnoresTinySecrets(t *testing.T) {
	r := NewRedactor()
	r.Register("STUB", "t")
	r.Register("STUB2", "ab!")
	if got := r.Len(); got != 0 {
		t.Fatalf("Len() = %d after registering sub-minimum secrets, want 0", got)
	}
	if got := r.Redact(`{"event":"match","ts":"t"}`); got != `{"event":"match","ts":"t"}` {
		t.Fatalf("tiny secret was redacted: %q", got)
	}
	r.Register("REAL", "tok4")
	if got := r.Redact("x tok4 y"); got != "x [redacted:REAL] y" {
		t.Fatalf("minimum-length secret not redacted: %q", got)
	}
}
