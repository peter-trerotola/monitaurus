package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/peter-trerotola/monitaurus/internal/config"
	"github.com/peter-trerotola/monitaurus/internal/match"
	"github.com/peter-trerotola/monitaurus/internal/source"
)

// matchSourceKind is the source name the synthetic observation carries. A
// sample read off stdin did not come from any compiled-in source, and saying
// so is more honest than borrowing another source's name.
const matchSourceKind = "sample"

// matchOpts carries the flags that describe the sample rather than the
// matchers: where the body comes from, and the parts of an observation that
// are not the body.
type matchOpts struct {
	input  string
	target string
	meta   []string
}

// verdictLine is the one NDJSON object `match` writes. It is deliberately not
// an event from internal/event: this is a verdict about a sample, not
// something that happened in the world, and giving it the event envelope
// would invite a consumer to treat it as one.
type verdictLine struct {
	Matched   bool              `json:"matched"`
	Extracted map[string]string `json:"extracted,omitempty"`
	Error     string            `json:"error,omitempty"`
}

func newMatchCmd() *cobra.Command {
	rf := &runFlags{}
	mo := &matchOpts{}
	cmd := &cobra.Command{
		Use:   "match [flags]",
		Short: "Test a matcher set against a captured sample and exit",
		Long: "match answers the question `wait` would answer, against a sample you\n" +
			"already have, immediately. The matcher flags are the ones `wait` takes, so\n" +
			"a filter proved here can be pasted into a wait unchanged — which is the\n" +
			"point: a filter debugged against a sample costs seconds, and the same\n" +
			"filter debugged against a real event source costs the whole timeout.\n\n" +
			"The sample's body is read from stdin, or from --input FILE. --meta k=v\n" +
			"supplies the observation metadata a source would have attached (status,\n" +
			"exit_code) and --target the thing observed, which is what --glob tests.\n\n" +
			"Alternatively, -c <file> --name <condition> tests the matcher set one\n" +
			"condition in a configuration file declares. The condition's source is\n" +
			"ignored; nothing is observed either way.\n\n" +
			"Exactly one NDJSON verdict goes to stdout. The exit code is the answer:\n" +
			"0 matched, 1 did not match, 2 the invocation or a pattern was wrong.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runMatch(cmd, rf, mo)
		},
	}
	cmd.Flags().StringVarP(&rf.configPath, "config", "c", "", "read the matcher set from a YAML or JSON configuration file")
	cmd.Flags().StringVar(&rf.name, "name", "", "with -c, the condition whose matcher set to test")
	registerMatcherFlags(cmd.Flags(), rf)
	cmd.Flags().StringVar(&mo.input, "input", "", "read the sample body from this file instead of stdin")
	cmd.Flags().StringVar(&mo.target, "target", "", "the observation target --glob is tested against")
	cmd.Flags().StringArrayVar(&mo.meta, "meta", nil, "observation metadata, as key=value (repeatable)")
	return cmd
}

func runMatch(cmd *cobra.Command, rf *runFlags, mo *matchOpts) error {
	specs, err := matchSpecsFor(cmd, rf)
	if err != nil {
		return usageErr(err)
	}
	matchers, err := match.CompileAll(specs)
	if err != nil {
		// The compiler's own message names the offending pattern and
		// says what is wrong with it, so it is passed through rather
		// than paraphrased.
		return usageErr(err)
	}

	body, err := matchBody(cmd, mo)
	if err != nil {
		return usageErr(err)
	}
	meta, err := parseMeta(mo.meta)
	if err != nil {
		return usageErr(err)
	}

	obs := source.Observation{
		Source: matchSourceKind,
		Target: mo.target,
		At:     nowUTC(),
		Body:   body,
		Meta:   meta,
	}

	line, matched := evaluateSample(matchers, obs)
	if line.Error != "" {
		// stdout stays machine-readable, so the human-facing half of a
		// matcher failure goes to stderr, as it does during a run.
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "monitaurus: matcher:", line.Error)
	}
	if err := writeVerdict(cmd.OutOrStdout(), line); err != nil {
		return err
	}
	if matched {
		return nil
	}
	// Not matching is an answer, not a failure: it is reported as an exit
	// code with nothing more to say.
	return &exitError{code: exitRuntime, silent: true}
}

// evaluateSample runs every matcher against obs, ANDing the verdicts and
// merging the extracted fields exactly as the engine does, so a verdict here
// and a match event during a run cannot disagree.
func evaluateSample(matchers []match.Matcher, obs source.Observation) (verdictLine, bool) {
	extracted := map[string]string{}
	for _, m := range matchers {
		v, err := m.Match(obs)
		if err != nil {
			return verdictLine{Error: err.Error()}, false
		}
		if !v.Matched {
			return verdictLine{}, false
		}
		for k, val := range v.Extracted {
			extracted[k] = val
		}
	}
	if len(extracted) == 0 {
		extracted = nil
	}
	return verdictLine{Matched: true, Extracted: extracted}, true
}

func writeVerdict(w io.Writer, line verdictLine) error {
	raw, err := json.Marshal(line)
	if err != nil {
		return fmt.Errorf("encode verdict: %w", err)
	}
	if _, err := fmt.Fprintf(w, "%s\n", raw); err != nil {
		return fmt.Errorf("write verdict: %w", err)
	}
	return nil
}

// matchSpecsFor assembles the specs to compile, from either a configuration
// file's condition or the matcher flags. Both paths go through
// [matcherSpecs], which is the same function `wait` uses, so the two commands
// cannot build a matcher set differently.
func matchSpecsFor(cmd *cobra.Command, rf *runFlags) ([]match.Spec, error) {
	if rf.configPath == "" {
		if rf.name != "" {
			return nil, fmt.Errorf("--name selects a condition from -c <file>; without -c there is no document to select from")
		}
		return matcherSpecs(config.Condition{
			Regex:    rf.regex,
			JQ:       rf.jq,
			CSS:      rf.css,
			JSONPath: rf.jsonpath,
			Glob:     rf.glob,
			Status:   rf.status,
			Negate:   rf.negate,
			Extract:  extractMap(rf.extract),
		})
	}

	for _, name := range matcherFlagNames {
		if cmd.Flags().Changed(name) {
			return nil, fmt.Errorf("-c and --%s describe two different matcher sets; use one or the other", name)
		}
	}
	if rf.name == "" {
		return nil, fmt.Errorf("match -c <file> needs --name <condition> to say which matcher set to test")
	}
	f, err := config.Load(rf.configPath)
	if err != nil {
		return nil, err
	}
	c, ok := f.Conditions[rf.name]
	if !ok {
		return nil, fmt.Errorf("%s has no condition %q; it declares %s", rf.configPath, rf.name, strings.Join(conditionNames(f), ", "))
	}
	return matcherSpecs(c)
}

// conditionNames lists a document's conditions in sorted order, for the error
// raised when --name does not name one of them.
func conditionNames(f *config.File) []string {
	names := make([]string, 0, len(f.Conditions))
	for name := range f.Conditions {
		names = append(names, name)
	}
	// A document has a handful of conditions, so an insertion sort keeps
	// this free of a sort import for one call site.
	for i := 1; i < len(names); i++ {
		for j := i; j > 0 && names[j] < names[j-1]; j-- {
			names[j], names[j-1] = names[j-1], names[j]
		}
	}
	return names
}

// extractMap turns the repeatable --extract flag into the map a condition
// carries. Malformed entries are left for [matcherSpecs] to reject through
// match.ParseExtractors, so the flag and the config file report the same
// complaint about the same input.
func extractMap(args []string) map[string]string {
	if len(args) == 0 {
		return nil
	}
	out := make(map[string]string, len(args))
	for _, a := range args {
		name, expr, _ := strings.Cut(a, "=")
		out[strings.TrimSpace(name)] = expr
	}
	return out
}

// matchBody reads the sample. An empty sample is allowed: "this source emits
// nothing but the fact that it fired" is a real condition, and --status and
// --glob both decide without a body.
func matchBody(cmd *cobra.Command, mo *matchOpts) ([]byte, error) {
	if mo.input == "" {
		b, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return nil, fmt.Errorf("read the sample from stdin: %w", err)
		}
		return b, nil
	}
	b, err := os.ReadFile(mo.input)
	if err != nil {
		return nil, fmt.Errorf("read the sample: %w", err)
	}
	return b, nil
}

// parseMeta splits the repeatable --meta flag. The separator is "=" rather
// than the ":" --header uses, because metadata keys are field names such as
// status and exit_code, not header names, and a value may itself contain a
// colon.
func parseMeta(args []string) (map[string]string, error) {
	if len(args) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(args))
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("--meta %q: want \"key=value\"", a)
		}
		out[k] = v
	}
	return out, nil
}
