// Package engine runs a set of wait conditions to completion.
//
// A condition pairs one [source.Source] with zero or more [match.Matcher]s.
// The engine starts every condition's source concurrently, fans their
// observations into a single loop, decides which observations satisfy which
// condition, emits the resulting events through an [event.Encoder], and
// returns the exit code the process should use.
//
// Three rules shape the design:
//
//   - All timing goes through a [clock.Clock]. The engine never sleeps, so
//     tests drive backoff and timeouts deterministically.
//   - Retry is the default. A source returning an ordinary error is restarted
//     after a jittered exponential [Backoff]; only an error satisfying
//     [source.IsFatal] ends the run.
//   - Checkpoint before print. When a state store is configured, every match
//     is durably recorded before it is written to stdout, so a crash costs a
//     duplicate rather than a lost event.
package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/petertrerotola/monitaurus/internal/clock"
	"github.com/petertrerotola/monitaurus/internal/event"
	"github.com/petertrerotola/monitaurus/internal/event/state"
	"github.com/petertrerotola/monitaurus/internal/match"
	"github.com/petertrerotola/monitaurus/internal/source"
)

// Mode selects how multiple conditions combine.
type Mode string

const (
	// ModeAny satisfies the run as soon as one condition matches. It is the
	// default.
	ModeAny Mode = "any"
	// ModeAll requires every condition to have matched at least once.
	ModeAll Mode = "all"
)

// Condition is one thing to wait for: a source to observe and the matchers
// that decide whether what it saw counts.
type Condition struct {
	// Name identifies the condition in emitted events. It should be unique
	// within a run; when empty the engine substitutes the source identity.
	Name string
	// Source produces observations. Required.
	Source source.Source
	// Matchers must all report a match for the observation to satisfy this
	// condition. An empty slice means every observation matches, which is
	// how "wait until this source emits anything" is expressed.
	Matchers []match.Matcher
}

// Options configures a single [Run].
type Options struct {
	// Conditions are the things to wait for. At least one is required.
	Conditions []Condition
	// Mode selects how conditions combine. Empty means [ModeAny].
	Mode Mode
	// Timeout bounds the run. Zero means wait forever.
	Timeout time.Duration
	// Count is how many matches must accumulate before the run succeeds.
	// Values below one are treated as one.
	Count int
	// Resumable keeps run state on timeout and reports
	// [ExitResumableTimeout] instead of [ExitTimeout], so the caller can
	// pick the run back up.
	Resumable bool
	// Ack acknowledges every persisted event up to this sequence number
	// before the run starts, dropping them from the replay set. Zero
	// acknowledges nothing.
	Ack int
	// KeepaliveInterval emits a keepalive event on this cadence while
	// waiting. Zero disables keepalives.
	KeepaliveInterval time.Duration
	// Clock supplies time. Nil means the wall clock.
	Clock clock.Clock
	// Encoder writes events. Nil discards them.
	Encoder *event.Encoder
	// State persists delivery progress and dedupe keys. Nil means the run
	// is not resumable and events are numbered in memory only.
	State *state.Store
	// Backoff controls source restart delays. The zero value uses the
	// documented defaults.
	Backoff Backoff
	// IncludePayload attaches the observation body to match events.
	IncludePayload bool
}

// Result summarises how a run ended.
type Result struct {
	// ExitCode is the process exit status; see the Exit* constants.
	ExitCode int
	// Reason is a short human-readable explanation, also carried on the
	// done event.
	Reason string
	// Matches is how many match events the run emitted, excluding replays.
	Matches int
}

// ErrUsage marks a configuration problem, which maps to [ExitUsage].
var ErrUsage = errors.New("invalid configuration")

// Validate reports whether the options describe a runnable configuration.
// Every error it returns wraps [ErrUsage].
func (o Options) Validate() error {
	if len(o.Conditions) == 0 {
		return fmt.Errorf("%w: no conditions to wait for", ErrUsage)
	}
	switch o.Mode {
	case "", ModeAny, ModeAll:
	default:
		return fmt.Errorf("%w: unknown mode %q", ErrUsage, o.Mode)
	}
	if o.Timeout < 0 {
		return fmt.Errorf("%w: negative timeout %s", ErrUsage, o.Timeout)
	}
	seen := make(map[string]struct{}, len(o.Conditions))
	for i, c := range o.Conditions {
		if c.Source == nil {
			return fmt.Errorf("%w: condition %d has no source", ErrUsage, i)
		}
		name := c.displayName()
		if _, dup := seen[name]; dup {
			return fmt.Errorf("%w: duplicate condition name %q", ErrUsage, name)
		}
		seen[name] = struct{}{}
	}
	return nil
}

func (c Condition) displayName() string {
	if c.Name != "" {
		return c.Name
	}
	if c.Source != nil {
		return c.Source.Identity()
	}
	return ""
}

// observed carries an observation together with the condition it came from.
type observed struct {
	cond int
	obs  source.Observation
}

// Run waits for the configured conditions and returns the exit code to use.
//
// Run always attempts to emit a done event before returning, even on failure.
// A non-nil error accompanies a non-zero exit code and describes the failure;
// a timeout or an unsatisfied wait is reported through the exit code with a
// nil error, since neither is a malfunction.
func Run(ctx context.Context, opts Options) (Result, error) {
	if err := opts.Validate(); err != nil {
		return Result{ExitCode: ExitUsage, Reason: err.Error()}, err
	}

	clk := opts.Clock
	if clk == nil {
		clk = clock.New()
	}
	mode := opts.Mode
	if mode == "" {
		mode = ModeAny
	}
	want := opts.Count
	if want < 1 {
		want = 1
	}

	r := &runner{opts: opts, clk: clk, mode: mode, want: want}
	res, err := r.run(ctx)

	// The done event is best-effort: a broken stdout must not mask the real
	// outcome, but it does downgrade a clean run to a runtime error.
	if derr := r.emit(event.Done(clk.Now(), res.ExitCode, res.Reason)); derr != nil && err == nil {
		res.ExitCode = ExitRuntimeError
		res.Reason = derr.Error()
		err = derr
	}
	return res, err
}

type runner struct {
	opts Options
	clk  clock.Clock
	mode Mode
	want int

	matches int
	seq     int
}

func (r *runner) emit(ev event.Event) error {
	if r.opts.Encoder == nil {
		return nil
	}
	return r.opts.Encoder.Encode(ev)
}

func (r *runner) emitDiag(ev event.Event) {
	// Diagnostics are advisory; a failure to write one is not worth
	// failing a run over.
	_ = r.emit(ev)
}

func (r *runner) run(ctx context.Context) (Result, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	open := event.New(event.KindOpen, r.clk.Now())
	open.Condition = r.conditionList()
	if err := r.emit(open); err != nil {
		return Result{ExitCode: ExitRuntimeError, Reason: err.Error()}, err
	}

	if res, err, done := r.resume(); done {
		return res, err
	}

	fired := make([]bool, len(r.opts.Conditions))
	obsCh := make(chan observed)
	errCh := make(chan error, 1)

	for i, c := range r.opts.Conditions {
		go r.supervise(ctx, i, c, obsCh, errCh)
	}

	var timeoutCh <-chan time.Time
	if r.opts.Timeout > 0 {
		timeoutCh = r.clk.After(r.opts.Timeout)
	}
	var keepaliveCh <-chan time.Time
	if r.opts.KeepaliveInterval > 0 {
		keepaliveCh = r.clk.After(r.opts.KeepaliveInterval)
	}

	for {
		select {
		case <-ctx.Done():
			return Result{
				ExitCode: ExitMatched,
				Reason:   "canceled",
				Matches:  r.matches,
			}, nil

		case <-timeoutCh:
			return r.onTimeout()

		case <-keepaliveCh:
			// Keepalives are advisory: a failure to write one
			// should not abort an otherwise healthy wait.
			_ = r.emit(event.New(event.KindKeepalive, r.clk.Now()))
			keepaliveCh = r.clk.After(r.opts.KeepaliveInterval)

		case err := <-errCh:
			// Only fatal errors reach the main loop; retryable ones
			// are handled inside supervise.
			return Result{
				ExitCode: ExitSourceFatal,
				Reason:   err.Error(),
				Matches:  r.matches,
			}, err

		case o := <-obsCh:
			satisfied, err := r.handle(o, fired)
			if err != nil {
				return Result{
					ExitCode: ExitRuntimeError,
					Reason:   err.Error(),
					Matches:  r.matches,
				}, err
			}
			if satisfied {
				return Result{
					ExitCode: ExitMatched,
					Reason:   "matched",
					Matches:  r.matches,
				}, nil
			}
		}
	}
}

// resume acknowledges persisted events and re-emits whatever is still
// outstanding. Its third return reports whether the run is already over.
func (r *runner) resume() (Result, error, bool) {
	st := r.opts.State
	if st == nil {
		return Result{}, nil, false
	}
	if r.opts.Ack > 0 {
		if err := st.Ack(r.opts.Ack); err != nil {
			return Result{ExitCode: ExitRuntimeError, Reason: err.Error()}, err, true
		}
	}
	r.seq = st.LastSeq()
	for _, ev := range st.Replay() {
		if err := r.emit(ev); err != nil {
			return Result{ExitCode: ExitRuntimeError, Reason: err.Error()}, err, true
		}
	}
	return Result{}, nil, false
}

func (r *runner) onTimeout() (Result, error) {
	if r.opts.Resumable {
		return Result{
			ExitCode: ExitResumableTimeout,
			Reason:   "timeout (state kept, resumable)",
			Matches:  r.matches,
		}, nil
	}
	if st := r.opts.State; st != nil {
		if err := st.Remove(); err != nil {
			r.emitDiag(event.Errorf(r.clk.Now(), err))
		}
	}
	return Result{ExitCode: ExitTimeout, Reason: "timeout", Matches: r.matches}, nil
}

// handle evaluates one observation and reports whether the run is satisfied.
func (r *runner) handle(o observed, fired []bool) (bool, error) {
	cond := r.opts.Conditions[o.cond]
	name := cond.displayName()

	if st := r.opts.State; st != nil && o.obs.ID != "" {
		if !st.MarkSeen(o.obs.Source, o.obs.ID) {
			return false, nil
		}
	}

	extracted := map[string]string{}
	for _, m := range cond.Matchers {
		v, err := m.Match(o.obs)
		if err != nil {
			r.emitDiag(event.Errorf(r.clk.Now(), fmt.Errorf("condition %q: matcher: %w", name, err)))
			return false, nil
		}
		if !v.Matched {
			return false, nil
		}
		for k, val := range v.Extracted {
			extracted[k] = val
		}
	}

	if err := r.emitMatch(name, o.obs, extracted); err != nil {
		return false, err
	}
	r.matches++
	fired[o.cond] = true

	if r.matches < r.want {
		return false, nil
	}
	if r.mode == ModeAll {
		for _, f := range fired {
			if !f {
				return false, nil
			}
		}
	}
	return true, nil
}

func (r *runner) emitMatch(name string, obs source.Observation, extracted map[string]string) error {
	ev := event.New(event.KindMatch, r.clk.Now())
	ev.Condition = name
	ev.Source = obs.Source
	ev.Target = obs.Target
	ev.Matched = map[string]string{name: "true"}
	if len(extracted) > 0 {
		ev.Extracted = extracted
	}
	if r.opts.IncludePayload {
		ev.Payload = event.EncodePayload(obs.Body)
	}

	if st := r.opts.State; st != nil {
		// Checkpoint before printing: a crash here replays, it does not
		// drop.
		checkpointed, err := st.Checkpoint(ev)
		if err != nil {
			return fmt.Errorf("checkpoint match: %w", err)
		}
		r.seq = checkpointed.Seq
		return r.emit(checkpointed)
	}
	r.seq++
	ev.Seq = r.seq
	return r.emit(ev)
}

// supervise runs one condition's source, restarting it after retryable
// failures and reporting fatal ones on errCh.
func (r *runner) supervise(ctx context.Context, idx int, c Condition, obsCh chan<- observed, errCh chan<- error) {
	name := c.displayName()
	attempt := 0

	for {
		if ctx.Err() != nil {
			return
		}
		err := r.runOnce(ctx, idx, c, obsCh)
		switch {
		case ctx.Err() != nil:
			return
		case err == nil:
			// A clean return means the source is finished. Nothing
			// more will arrive from it; leave the loop so the run
			// can still be satisfied by another condition or time
			// out.
			return
		case source.IsFatal(err):
			select {
			case errCh <- fmt.Errorf("condition %q: %w", name, err):
			case <-ctx.Done():
			}
			return
		}

		attempt++
		delay := r.opts.Backoff.Delay(attempt)
		r.emitDiag(event.Log(r.clk.Now(), fmt.Sprintf(
			"condition %q failed (attempt %d), retrying in %s: %v", name, attempt, delay, err)))
		if serr := clock.Sleep(ctx, r.clk, delay); serr != nil {
			return
		}
	}
}

// runOnce starts the source once, forwarding its observations until it stops.
func (r *runner) runOnce(ctx context.Context, idx int, c Condition, obsCh chan<- observed) error {
	local := make(chan source.Observation)
	forwarded := make(chan struct{})

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		defer close(forwarded)
		for {
			select {
			case <-runCtx.Done():
				return
			case obs, ok := <-local:
				if !ok {
					return
				}
				select {
				case obsCh <- observed{cond: idx, obs: obs}:
				case <-runCtx.Done():
					return
				}
			}
		}
	}()

	err := c.Source.Run(runCtx, local)
	cancel()
	<-forwarded

	if err != nil && errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return nil
	}
	return err
}

func (r *runner) conditionList() string {
	names := make([]string, 0, len(r.opts.Conditions))
	for _, c := range r.opts.Conditions {
		names = append(names, c.displayName())
	}
	out := ""
	for i, n := range names {
		if i > 0 {
			out += ","
		}
		out += n
	}
	return out
}
