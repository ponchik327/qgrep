// Package matcher decides whether a single line matches a pattern.
//
// It encapsulates the grep flags that affect matching (-i, -v, -E). The
// output-formatting flags (-n, -c) live elsewhere — they are concerns of the
// scanner that consumes a Matcher, not of the predicate itself.
package matcher

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
)

// Matcher reports whether a single line matches the configured pattern.
//
// Implementations must be safe for concurrent use: the coordinator and worker
// both fan out lines to multiple goroutines.
type Matcher interface {
	Match(line []byte) bool
}

// Options configure how a Matcher is built from a pattern.
type Options struct {
	IgnoreCase bool // -i
	Invert     bool // -v
	Regexp     bool // -E
}

// ErrEmptyPattern is returned when New is called with an empty pattern.
var ErrEmptyPattern = errors.New("matcher: empty pattern")

// New builds a Matcher for the given pattern and flags.
//
// When opts.Regexp is true the pattern is compiled as an RE2 regular
// expression; otherwise it is treated as a fixed substring (like `grep -F`).
// IgnoreCase applies to both modes. Invert wraps the resulting matcher with
// a NOT, matching the lines that the inner predicate rejects.
func New(pattern string, opts Options) (Matcher, error) {
	if pattern == "" {
		return nil, ErrEmptyPattern
	}

	inner, err := buildInner(pattern, opts)
	if err != nil {
		return nil, err
	}

	if opts.Invert {
		return &invertedMatcher{inner: inner}, nil
	}

	return inner, nil
}

// buildInner picks a fixed-string or regexp implementation based on opts.
func buildInner(pattern string, opts Options) (Matcher, error) {
	switch {
	case opts.Regexp:
		return newRegexp(pattern, opts.IgnoreCase)
	case opts.IgnoreCase:
		// Case-insensitive fixed match: compile a quoted regexp with (?i).
		return newRegexp(regexp.QuoteMeta(pattern), true)
	default:
		return &fixedMatcher{needle: []byte(pattern)}, nil
	}
}

// fixedMatcher does a plain case-sensitive substring search.
type fixedMatcher struct {
	needle []byte
}

// Match reports whether line contains the configured needle.
func (f *fixedMatcher) Match(line []byte) bool {
	return bytes.Contains(line, f.needle)
}

// regexpMatcher wraps a compiled RE2 expression.
type regexpMatcher struct {
	re *regexp.Regexp
}

// newRegexp compiles pattern, optionally prepending the (?i) flag.
func newRegexp(pattern string, ignoreCase bool) (*regexpMatcher, error) {
	if ignoreCase {
		pattern = "(?i)" + pattern
	}

	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("matcher: compile %q: %w", pattern, err)
	}

	return &regexpMatcher{re: re}, nil
}

// Match reports whether line matches the compiled regexp.
func (r *regexpMatcher) Match(line []byte) bool {
	return r.re.Match(line)
}

// invertedMatcher flips the verdict of an inner Matcher (the -v flag).
type invertedMatcher struct {
	inner Matcher
}

// Match returns true when the wrapped matcher returns false.
func (i *invertedMatcher) Match(line []byte) bool {
	return !i.inner.Match(line)
}
