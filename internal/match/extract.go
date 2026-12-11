package match

import (
	"fmt"
	"strconv"
	"strings"
)

// NamedExtractor asks a matcher to pull one extra named field out of every
// observation it matches, as requested on the command line with
// --extract name=expr.
//
// Expr is interpreted in the host matcher's own language: a capture group name
// or index for the regex matcher, a jq expression for the jq matcher, a CSS
// selector (optionally suffixed with "@attr") for the CSS matcher, and a
// JSONPath expression for the JSONPath matcher. Matchers with no expression
// language of their own — glob and status — reject extractors at compile time.
type NamedExtractor struct {
	// Name is the key the extracted value is stored under in
	// [Verdict].Extracted.
	Name string
	// Expr is the matcher-specific expression that produces the value.
	Expr string
}

// ParseExtractor parses a "name=expr" argument into a [NamedExtractor].
func ParseExtractor(arg string) (NamedExtractor, error) {
	name, expr, ok := strings.Cut(arg, "=")
	if !ok {
		return NamedExtractor{}, fmt.Errorf("extractor %q: want name=expr", arg)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return NamedExtractor{}, fmt.Errorf("extractor %q: empty name", arg)
	}
	if strings.TrimSpace(expr) == "" {
		return NamedExtractor{}, fmt.Errorf("extractor %q: empty expression", arg)
	}
	return NamedExtractor{Name: name, Expr: expr}, nil
}

// ParseExtractors parses a list of "name=expr" arguments, failing on the first
// malformed or duplicated entry.
func ParseExtractors(args []string) ([]NamedExtractor, error) {
	if len(args) == 0 {
		return nil, nil
	}
	out := make([]NamedExtractor, 0, len(args))
	seen := make(map[string]bool, len(args))
	for _, arg := range args {
		ne, err := ParseExtractor(arg)
		if err != nil {
			return nil, err
		}
		if seen[ne.Name] {
			return nil, fmt.Errorf("extractor %q: duplicate name", ne.Name)
		}
		seen[ne.Name] = true
		out = append(out, ne)
	}
	return out, nil
}

// validateExtractorNames rejects empty and duplicated extractor names.
func validateExtractorNames(kind Kind, extractors []NamedExtractor) error {
	seen := make(map[string]bool, len(extractors))
	for _, ne := range extractors {
		if strings.TrimSpace(ne.Name) == "" {
			return fmt.Errorf("%s matcher: extractor with empty name", kind)
		}
		if seen[ne.Name] {
			return fmt.Errorf("%s matcher: duplicate extractor name %q", kind, ne.Name)
		}
		seen[ne.Name] = true
	}
	return nil
}

// rejectExtractors reports an error if extractors were supplied to a matcher
// that has no expression language to evaluate them in.
func rejectExtractors(kind Kind, extractors []NamedExtractor) error {
	if len(extractors) > 0 {
		return fmt.Errorf("%s matcher: does not support --extract expressions", kind)
	}
	return nil
}

// setExtracted stores value under name, allocating the map on first use.
func setExtracted(dst map[string]string, name, value string) map[string]string {
	if dst == nil {
		dst = make(map[string]string, 4)
	}
	dst[name] = value
	return dst
}

// mergeExtracted copies src over dst, later values winning, allocating dst
// only when src has something to contribute.
func mergeExtracted(dst, src map[string]string) map[string]string {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = make(map[string]string, len(src))
	}
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// stringify renders a decoded JSON value as a flat string. Objects and arrays
// are rendered as compact JSON by the caller; scalars keep their natural form
// so that 200 does not become 200.000000.
func stringify(v any) (string, bool) {
	switch t := v.(type) {
	case nil:
		return "", false
	case string:
		return t, true
	case bool:
		return strconv.FormatBool(t), true
	case int:
		return strconv.Itoa(t), true
	case int64:
		return strconv.FormatInt(t, 10), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	}
	return "", false
}
