package match

import "fmt"

// Kind names one of the built-in matcher implementations.
type Kind string

// The supported matcher kinds.
const (
	KindRegex    Kind = "regex"
	KindJQ       Kind = "jq"
	KindCSS      Kind = "css"
	KindJSONPath Kind = "jsonpath"
	KindGlob     Kind = "glob"
	KindStatus   Kind = "status"
	KindAll      Kind = "all"
)

// Spec is the declarative description of a matcher, as assembled from flags or
// a config file. [Compile] turns it into a ready-to-use [Matcher]; every
// pattern, selector and expression it carries is compiled exactly once, at
// startup, so an invalid one is reported before any observation is seen.
type Spec struct {
	// Kind selects the matcher implementation.
	Kind Kind
	// Pattern is the matcher's primary expression: a regular expression, a
	// jq program, a CSS selector, a JSONPath expression, a glob, or an
	// expected status such as "2xx". Unused by [KindAll].
	Pattern string
	// Extract is an optional secondary expression whose result populates
	// [Verdict].Extracted. Only the jq matcher uses it.
	Extract string
	// Extractors are additional named fields to pull out of matched
	// observations.
	Extractors []NamedExtractor
	// MatchBodyLines lets the glob matcher also test each line of the body,
	// not just the observation's target.
	MatchBodyLines bool
	// Negate inverts the compiled matcher's verdict, errors excepted.
	Negate bool
	// Sub holds the sub-specs ANDed together by [KindAll].
	Sub []Spec
}

// Compile builds a [Matcher] from spec, returning an error for any invalid
// pattern, selector or expression. The returned matcher never compiles
// anything: Match does matching only.
func Compile(spec Spec) (Matcher, error) {
	m, err := compileBase(spec)
	if err != nil {
		return nil, err
	}
	if spec.Negate {
		m = Negate(m)
	}
	return m, nil
}

func compileBase(spec Spec) (Matcher, error) {
	switch spec.Kind {
	case KindRegex:
		return CompileRegex(RegexSpec{Pattern: spec.Pattern, Extractors: spec.Extractors})
	case KindJQ:
		return CompileJQ(JQSpec{Expr: spec.Pattern, Extract: spec.Extract, Extractors: spec.Extractors})
	case KindCSS:
		return CompileCSS(CSSSpec{Selector: spec.Pattern, Extractors: spec.Extractors})
	case KindJSONPath:
		return CompileJSONPath(JSONPathSpec{Path: spec.Pattern, Extractors: spec.Extractors})
	case KindGlob:
		return CompileGlob(GlobSpec{Pattern: spec.Pattern, MatchBodyLines: spec.MatchBodyLines, Extractors: spec.Extractors})
	case KindStatus:
		return CompileStatus(StatusSpec{Expect: spec.Pattern, Extractors: spec.Extractors})
	case KindAll:
		return compileAll(spec.Sub)
	case "":
		return nil, fmt.Errorf("matcher spec: missing kind")
	}
	return nil, fmt.Errorf("matcher spec: unknown kind %q", spec.Kind)
}

func compileAll(subs []Spec) (Matcher, error) {
	if len(subs) == 0 {
		return nil, fmt.Errorf("all matcher: needs at least one sub-matcher")
	}
	ms := make([]Matcher, 0, len(subs))
	for i, sub := range subs {
		m, err := Compile(sub)
		if err != nil {
			return nil, fmt.Errorf("all matcher: sub-matcher %d: %w", i, err)
		}
		ms = append(ms, m)
	}
	return All(ms...), nil
}

// CompileAll compiles every spec in specs, in order, failing fast on the first
// invalid one.
func CompileAll(specs []Spec) ([]Matcher, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	out := make([]Matcher, 0, len(specs))
	for i, spec := range specs {
		m, err := Compile(spec)
		if err != nil {
			return nil, fmt.Errorf("matcher %d: %w", i, err)
		}
		out = append(out, m)
	}
	return out, nil
}
