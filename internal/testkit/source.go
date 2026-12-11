package testkit

import (
	"context"
	"sync"

	"github.com/petertrerotola/monitaurus/internal/source"
)

// ScriptedSource is a [source.Source] that emits a fixed list of observations
// and then returns a scripted error, which makes it the workhorse for engine
// tests: emit nothing and fail to exercise backoff, fail fatally to exercise
// exit code 3, emit a match to exercise the happy path.
type ScriptedSource struct {
	// Name is returned by Identity.
	Name string
	// Emit is sent, in order, on every run.
	Emit []source.Observation
	// Errs are returned by successive runs: the first run returns Errs[0],
	// the second Errs[1], and so on. A short slice means later runs block
	// until their context is cancelled, which models a healthy long-lived
	// source.
	Errs []error

	mu   sync.Mutex
	runs int
}

// Identity returns the source's name.
func (s *ScriptedSource) Identity() string { return s.Name }

// Runs returns how many times Run has been called.
func (s *ScriptedSource) Runs() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs
}

// Run emits the scripted observations and returns the error scripted for this
// attempt.
func (s *ScriptedSource) Run(ctx context.Context, out chan<- source.Observation) error {
	s.mu.Lock()
	attempt := s.runs
	s.runs++
	s.mu.Unlock()

	for _, obs := range s.Emit {
		select {
		case out <- obs:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if attempt < len(s.Errs) {
		return s.Errs[attempt]
	}
	<-ctx.Done()
	return ctx.Err()
}
