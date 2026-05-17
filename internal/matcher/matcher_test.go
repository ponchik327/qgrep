package matcher_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ponchik327/qgrep/internal/matcher"
)

func TestNew_EmptyPattern(t *testing.T) {
	t.Parallel()

	_, err := matcher.New("", matcher.Options{})
	require.ErrorIs(t, err, matcher.ErrEmptyPattern)
}

func TestNew_InvalidRegexp(t *testing.T) {
	t.Parallel()

	_, err := matcher.New("[unclosed", matcher.Options{Regexp: true})
	require.Error(t, err)
}

func TestMatch_TableDriven(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		pattern string
		opts    matcher.Options
		line    string
		want    bool
	}{
		// Fixed string, default (case-sensitive).
		{"fixed/exact match", "hello", matcher.Options{}, "hello", true},
		{"fixed/substring", "ell", matcher.Options{}, "hello world", true},
		{"fixed/no match", "xyz", matcher.Options{}, "hello world", false},
		{"fixed/case sensitive miss", "Hello", matcher.Options{}, "hello world", false},
		// Treats metacharacters as literals (it's -F-like, not regexp).
		{"fixed/literal dot does not match any char", "a.c", matcher.Options{}, "abc", false},
		{"fixed/literal dot matches itself", "a.c", matcher.Options{}, "a.c", true},

		// -i fixed.
		{"ignorecase/match upper in lower", "HELLO", matcher.Options{IgnoreCase: true}, "hello world", true},
		{"ignorecase/match lower in upper", "world", matcher.Options{IgnoreCase: true}, "HELLO WORLD", true},
		{"ignorecase/still no match", "xyz", matcher.Options{IgnoreCase: true}, "HELLO WORLD", false},
		// QuoteMeta protects metacharacters even with -i.
		{"ignorecase/literal dot still literal", "a.c", matcher.Options{IgnoreCase: true}, "ABC", false},

		// -E regexp.
		{"regexp/anchored", "^foo", matcher.Options{Regexp: true}, "foo bar", true},
		{"regexp/anchored miss", "^bar", matcher.Options{Regexp: true}, "foo bar", false},
		{"regexp/charclass", "[0-9]+", matcher.Options{Regexp: true}, "answer is 42", true},
		{"regexp/charclass miss", "[0-9]+", matcher.Options{Regexp: true}, "no digits here", false},
		{"regexp/case sensitive by default", "FOO", matcher.Options{Regexp: true}, "foo bar", false},

		// -E + -i.
		{"regexp+ignorecase", "FOO", matcher.Options{Regexp: true, IgnoreCase: true}, "foo bar", true},

		// -v invert wraps everything.
		{"invert/fixed match becomes false", "hello", matcher.Options{Invert: true}, "hello world", false},
		{"invert/fixed miss becomes true", "xyz", matcher.Options{Invert: true}, "hello world", true},
		{"invert/regexp", "^foo", matcher.Options{Regexp: true, Invert: true}, "bar foo", true},
		{"invert/ignorecase", "HELLO", matcher.Options{IgnoreCase: true, Invert: true}, "hello world", false},
		{"invert/all flags together", "FOO", matcher.Options{Regexp: true, IgnoreCase: true, Invert: true}, "foo bar", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m, err := matcher.New(tc.pattern, tc.opts)
			require.NoError(t, err)
			assert.Equal(t, tc.want, m.Match([]byte(tc.line)))
		})
	}
}

func TestMatch_EmptyLine(t *testing.T) {
	t.Parallel()

	m, err := matcher.New("anything", matcher.Options{})
	require.NoError(t, err)
	assert.False(t, m.Match([]byte("")))

	// Inverted: an empty line does not contain "anything", so invert makes it true.
	inv, err := matcher.New("anything", matcher.Options{Invert: true})
	require.NoError(t, err)
	assert.True(t, inv.Match([]byte("")))
}
