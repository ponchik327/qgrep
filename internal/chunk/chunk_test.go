package chunk_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ponchik327/qgrep/internal/chunk"
)

// readChunk returns the bytes of c read from data via ReadAt.
func readChunk(t *testing.T, data []byte, c chunk.Chunk) []byte {
	t.Helper()

	out := make([]byte, c.Size())
	_, err := bytes.NewReader(data).ReadAt(out, c.Start)
	require.NoError(t, err)

	return out
}

func TestSplit_InvalidCount(t *testing.T) {
	t.Parallel()

	r := strings.NewReader("hello\n")

	_, err := chunk.Split(r, int64(r.Len()), 0)
	require.Error(t, err)
	require.ErrorIs(t, err, chunk.ErrInvalidCount)

	_, err = chunk.Split(r, int64(r.Len()), -3)
	require.Error(t, err)
	require.ErrorIs(t, err, chunk.ErrInvalidCount)
}

func TestSplit_EmptyFile(t *testing.T) {
	t.Parallel()

	chunks, err := chunk.Split(bytes.NewReader(nil), 0, 4)
	require.NoError(t, err)
	assert.Empty(t, chunks)
}

func TestSplit_SingleChunkRequested(t *testing.T) {
	t.Parallel()

	data := []byte("a\nb\nc\n")
	chunks, err := chunk.Split(bytes.NewReader(data), int64(len(data)), 1)
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	assert.Equal(t, int64(0), chunks[0].Start)
	assert.Equal(t, int64(len(data)), chunks[0].End)
}

func TestSplit_LineBoundariesNeverCrossed(t *testing.T) {
	t.Parallel()

	lines := []string{
		"first line of moderate length",
		"second line a bit longer than the first",
		"third short",
		"fourth line — final one with a unicode dash",
		"fifth and last line",
	}
	data := []byte(strings.Join(lines, "\n") + "\n")

	chunks, err := chunk.Split(bytes.NewReader(data), int64(len(data)), 3)
	require.NoError(t, err)
	require.NotEmpty(t, chunks)

	// Every chunk except possibly the last ends right after a '\n'.
	for i, c := range chunks[:len(chunks)-1] {
		assert.Equalf(t, byte('\n'), data[c.End-1],
			"chunk %d does not end on newline (End=%d)", i, c.End)
	}

	// Concatenating all chunks must reproduce the original file.
	var rebuilt bytes.Buffer

	for _, c := range chunks {
		rebuilt.Write(readChunk(t, data, c))
	}

	assert.Equal(t, data, rebuilt.Bytes())
}

func TestSplit_NoTrailingNewline(t *testing.T) {
	t.Parallel()

	data := []byte("one\ntwo\nthree")
	chunks, err := chunk.Split(bytes.NewReader(data), int64(len(data)), 2)
	require.NoError(t, err)
	require.NotEmpty(t, chunks)

	last := chunks[len(chunks)-1]
	assert.Equal(t, int64(len(data)), last.End)

	var rebuilt bytes.Buffer

	for _, c := range chunks {
		rebuilt.Write(readChunk(t, data, c))
	}

	assert.Equal(t, data, rebuilt.Bytes())
}

func TestSplit_NoNewlinesAtAll(t *testing.T) {
	t.Parallel()

	data := []byte("a single line without a newline anywhere")
	chunks, err := chunk.Split(bytes.NewReader(data), int64(len(data)), 5)
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	assert.Equal(t, int64(0), chunks[0].Start)
	assert.Equal(t, int64(len(data)), chunks[0].End)
}

func TestSplit_FewerLinesThanChunks(t *testing.T) {
	t.Parallel()

	data := []byte("only\ntwo\n")
	chunks, err := chunk.Split(bytes.NewReader(data), int64(len(data)), 10)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(chunks), 2)

	var rebuilt bytes.Buffer

	for _, c := range chunks {
		rebuilt.Write(readChunk(t, data, c))
	}

	assert.Equal(t, data, rebuilt.Bytes())
}

func TestSplit_FileSmallerThanChunkCount(t *testing.T) {
	t.Parallel()

	data := []byte("hi\n")
	chunks, err := chunk.Split(bytes.NewReader(data), int64(len(data)), 8)
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	assert.Equal(t, data, readChunk(t, data, chunks[0]))
}

func TestSplit_ChunksAreContiguousAndIndexed(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer

	for i := range 200 {
		// Variable-length lines.
		b.WriteString(strings.Repeat("x", i%17+1))
		b.WriteByte('\n')
	}

	data := b.Bytes()

	chunks, err := chunk.Split(bytes.NewReader(data), int64(len(data)), 7)
	require.NoError(t, err)
	require.NotEmpty(t, chunks)

	var prevEnd int64

	for i, c := range chunks {
		assert.Equalf(t, i, c.Index, "chunk index mismatch at %d", i)
		assert.Equalf(t, prevEnd, c.Start, "gap between chunk %d and previous", i)
		assert.Greaterf(t, c.End, c.Start, "chunk %d is empty", i)
		prevEnd = c.End
	}

	assert.Equal(t, int64(len(data)), prevEnd)
}
