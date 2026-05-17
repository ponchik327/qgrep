package local_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ponchik327/qgrep/internal/local"
)

// writeTemp drops content into a temp file and returns its path.
func writeTemp(t *testing.T, name, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

func TestRun_FixedMatch(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "in.txt", "alpha\nbeta\ngamma\nbeta delta\n")

	var out bytes.Buffer
	code, err := local.Run(t.Context(), &out, local.Options{
		Pattern: "beta",
		File:    path,
		Chunks:  2,
	})
	require.NoError(t, err)
	assert.Equal(t, local.ExitMatch, code)
	assert.Equal(t, "beta\nbeta delta\n", out.String())
}

func TestRun_NoMatchExitsOne(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "in.txt", "one\ntwo\nthree\n")

	var out bytes.Buffer
	code, err := local.Run(t.Context(), &out, local.Options{Pattern: "absent", File: path})
	require.NoError(t, err)
	assert.Equal(t, local.ExitNoMatch, code)
	assert.Empty(t, out.String())
}

func TestRun_IgnoreCase(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "in.txt", "Hello\nhello\nHELLO\nworld\n")

	var out bytes.Buffer
	code, err := local.Run(t.Context(), &out, local.Options{
		Pattern: "hello", File: path, IgnoreCase: true, Chunks: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, local.ExitMatch, code)
	assert.Equal(t, "Hello\nhello\nHELLO\n", out.String())
}

func TestRun_Invert(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "in.txt", "keep1\ndrop\nkeep2\ndrop\n")

	var out bytes.Buffer
	code, err := local.Run(t.Context(), &out, local.Options{
		Pattern: "drop", File: path, Invert: true,
	})
	require.NoError(t, err)
	assert.Equal(t, local.ExitMatch, code)
	assert.Equal(t, "keep1\nkeep2\n", out.String())
}

func TestRun_Regexp(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "in.txt", "abc\nfoo42\nbar\n7zz\n")

	var out bytes.Buffer
	code, err := local.Run(t.Context(), &out, local.Options{
		Pattern: "[0-9]+", File: path, Regexp: true, Chunks: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, local.ExitMatch, code)
	assert.Equal(t, "foo42\n7zz\n", out.String())
}

func TestRun_Count(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "in.txt", "x\ny\nx\nz\nx\n")

	var out bytes.Buffer
	code, err := local.Run(t.Context(), &out, local.Options{
		Pattern: "x", File: path, Count: true, Chunks: 4,
	})
	require.NoError(t, err)
	assert.Equal(t, local.ExitMatch, code)
	assert.Equal(t, "3\n", out.String())
}

func TestRun_GlobalLineNumbers(t *testing.T) {
	t.Parallel()

	// 12 lines, "hit" on 1, 5, 9, 12. Run with several chunks to exercise
	// the per-chunk → global line-number translation.
	var sb strings.Builder

	for i := 1; i <= 12; i++ {
		if i == 1 || i == 5 || i == 9 || i == 12 {
			sb.WriteString("hit\n")
		} else {
			sb.WriteString("miss\n")
		}
	}

	path := writeTemp(t, "in.txt", sb.String())

	var out bytes.Buffer
	code, err := local.Run(t.Context(), &out, local.Options{
		Pattern: "hit", File: path, LineNo: true, Chunks: 4,
	})
	require.NoError(t, err)
	assert.Equal(t, local.ExitMatch, code)
	assert.Equal(t, "1:hit\n5:hit\n9:hit\n12:hit\n", out.String())
}

func TestRun_NoTrailingNewline(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "in.txt", "alpha\nbeta\ngamma") // no final '\n'

	var out bytes.Buffer
	code, err := local.Run(t.Context(), &out, local.Options{
		Pattern: "gamma", File: path, LineNo: true, Chunks: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, local.ExitMatch, code)
	assert.Equal(t, "3:gamma\n", out.String())
}

func TestRun_MissingFile(t *testing.T) {
	t.Parallel()

	_, err := local.Run(t.Context(), &bytes.Buffer{}, local.Options{
		Pattern: "x",
		File:    filepath.Join(t.TempDir(), "does-not-exist"),
	})
	require.Error(t, err)
}

func TestRun_InvalidRegexp(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "in.txt", "hello\n")

	_, err := local.Run(t.Context(), &bytes.Buffer{}, local.Options{
		Pattern: "[unclosed", File: path, Regexp: true,
	})
	require.Error(t, err)
}

func TestRun_ContextCancelled(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "in.txt", "hello\nworld\n")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := local.Run(ctx, &bytes.Buffer{}, local.Options{Pattern: "hello", File: path})
	require.Error(t, err)
}

// TestRun_AgreesWithSystemGrep cross-checks qgrep against /usr/bin/grep on a
// non-trivial input. Skipped when grep is unavailable (CI on minimal images).
func TestRun_AgreesWithSystemGrep(t *testing.T) {
	t.Parallel()

	grep, err := exec.LookPath("grep")
	if err != nil {
		t.Skip("system grep not available")
	}

	var sb strings.Builder

	for i := range 500 {
		switch i % 7 {
		case 0:
			sb.WriteString("error: boom\n")
		case 3:
			sb.WriteString("ERROR caps\n")
		default:
			sb.WriteString("ok line\n")
		}
	}

	path := writeTemp(t, "big.txt", sb.String())

	// System grep, case-insensitive, line numbers. With a single file argument
	// grep emits "lineno:text", no filename prefix — matches qgrep's format.
	cmd := exec.CommandContext(t.Context(), grep, "-in", "error", path)
	expected, err := cmd.Output()
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := local.Run(t.Context(), &out, local.Options{
		Pattern: "error", File: path, IgnoreCase: true, LineNo: true, Chunks: 5,
	})
	require.NoError(t, err)
	assert.Equal(t, local.ExitMatch, code)
	assert.Equal(t, string(expected), out.String())
}
