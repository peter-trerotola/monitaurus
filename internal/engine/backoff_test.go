package engine

import (
	"testing"
	"time"
)

func TestBackoffScheduleWithFullBound(t *testing.T) {
	// Taking the full bound exposes the exponential schedule itself.
	b := Backoff{Jitter: func(bound time.Duration) time.Duration { return bound }}

	tests := []struct {
		attempt int
		want    time.Duration
	}{
		{-1, 500 * time.Millisecond}, // attempts below one are clamped
		{0, 500 * time.Millisecond},
		{1, 500 * time.Millisecond},
		{2, time.Second},
		{3, 2 * time.Second},
		{4, 4 * time.Second},
		{5, 8 * time.Second},
		{6, 16 * time.Second},
		{7, 32 * time.Second},
		{8, 64 * time.Second},
		{9, 2 * time.Minute},  // capped
		{30, 2 * time.Minute}, // still capped, no overflow
		{300, 2 * time.Minute},
	}
	for _, tc := range tests {
		if got := b.Delay(tc.attempt); got != tc.want {
			t.Errorf("Delay(%d) = %s, want %s", tc.attempt, got, tc.want)
		}
	}
}

func TestBackoffDefaults(t *testing.T) {
	var zero Backoff
	for attempt := 1; attempt <= 20; attempt++ {
		got := zero.Delay(attempt)
		if got <= 0 {
			t.Errorf("Delay(%d) = %s, want a positive delay", attempt, got)
		}
		if got > DefaultBackoffCap {
			t.Errorf("Delay(%d) = %s, want at most the cap %s", attempt, got, DefaultBackoffCap)
		}
	}
	// Explicitly nonsensical settings fall back to the defaults rather than
	// producing a zero or shrinking schedule.
	odd := Backoff{Base: -time.Second, Factor: 0.5, Cap: -time.Minute,
		Jitter: func(bound time.Duration) time.Duration { return bound }}
	if got, want := odd.Delay(1), DefaultBackoffBase; got != want {
		t.Errorf("Delay(1) with bad settings = %s, want the default %s", got, want)
	}
	if got, want := odd.Delay(2), 2*DefaultBackoffBase; got != want {
		t.Errorf("Delay(2) with bad settings = %s, want %s", got, want)
	}
}

func TestBackoffFullJitterStaysInBounds(t *testing.T) {
	b := Backoff{Base: time.Second, Factor: 2, Cap: 10 * time.Second}
	seen := map[time.Duration]bool{}
	for i := 0; i < 2000; i++ {
		got := b.Delay(2) // bound is 2s
		if got <= 0 || got > 2*time.Second {
			t.Fatalf("Delay = %s, want a value in (0, 2s]", got)
		}
		seen[got] = true
	}
	// Full jitter means the delay varies; a constant would defeat its
	// whole purpose of desynchronising concurrent waiters.
	if len(seen) < 100 {
		t.Errorf("only %d distinct delays in 2000 draws, want full jitter to spread them", len(seen))
	}
}

func TestBackoffCustomSchedule(t *testing.T) {
	b := Backoff{
		Base:   time.Minute,
		Factor: 3,
		Cap:    time.Hour,
		Jitter: func(bound time.Duration) time.Duration { return bound / 2 },
	}
	for attempt, want := range map[int]time.Duration{
		1: 30 * time.Second,  // 1m / 2
		2: 90 * time.Second,  // 3m / 2
		3: 270 * time.Second, // 9m / 2
		5: 30 * time.Minute,  // capped at 1h, halved
	} {
		if got := b.Delay(attempt); got != want {
			t.Errorf("Delay(%d) = %s, want %s", attempt, got, want)
		}
	}
}
