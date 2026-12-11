package engine

import (
	"math"
	"math/rand/v2"
	"time"
)

// Backoff defaults for restarting a source after a retryable error.
const (
	// DefaultBackoffBase is the first retry delay.
	DefaultBackoffBase = 500 * time.Millisecond
	// DefaultBackoffFactor is the multiplier applied per consecutive
	// failure.
	DefaultBackoffFactor = 2.0
	// DefaultBackoffCap is the ceiling on the retry delay.
	DefaultBackoffCap = 2 * time.Minute
)

// Backoff computes how long to wait before restarting a failed source.
//
// The schedule is exponential with full jitter: attempt n waits a uniformly
// random duration in [0, min(Cap, Base*Factor^(n-1))]. Full jitter is what
// keeps a fleet of agents watching the same endpoint from synchronising into a
// thundering herd.
type Backoff struct {
	// Base is the first delay's upper bound. Zero means
	// [DefaultBackoffBase].
	Base time.Duration
	// Factor multiplies the bound per consecutive failure. A value of one
	// or less means [DefaultBackoffFactor].
	Factor float64
	// Cap is the maximum bound. Zero means [DefaultBackoffCap].
	Cap time.Duration
	// Jitter picks the actual delay within [0, bound]. Zero means uniform
	// random. Tests substitute a deterministic function here.
	Jitter func(bound time.Duration) time.Duration
}

func (b Backoff) withDefaults() Backoff {
	if b.Base <= 0 {
		b.Base = DefaultBackoffBase
	}
	if b.Factor <= 1 {
		b.Factor = DefaultBackoffFactor
	}
	if b.Cap <= 0 {
		b.Cap = DefaultBackoffCap
	}
	if b.Jitter == nil {
		b.Jitter = fullJitter
	}
	return b
}

// Delay returns how long to wait before retry number attempt, where the first
// retry is attempt 1. Attempts below 1 are treated as 1.
func (b Backoff) Delay(attempt int) time.Duration {
	bo := b.withDefaults()
	if attempt < 1 {
		attempt = 1
	}
	bound := float64(bo.Base) * math.Pow(bo.Factor, float64(attempt-1))
	if bound > float64(bo.Cap) || math.IsInf(bound, 1) {
		bound = float64(bo.Cap)
	}
	return bo.Jitter(time.Duration(bound))
}

func fullJitter(bound time.Duration) time.Duration {
	if bound <= 0 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(bound)) + 1)
}
