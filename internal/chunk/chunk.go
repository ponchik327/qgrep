// Package chunk splits a file into byte ranges aligned to line boundaries.
//
// The coordinator uses it to plan distributable work units that workers can
// re-read from a shared filesystem without ever splitting a line across two
// chunks.
package chunk

import (
	"bytes"
	"errors"
	"fmt"
	"io"
)

// readWindow is the buffer size used when scanning for the next newline.
const readWindow = 64 * 1024

// Chunk is a half-open byte range [Start, End) in a file.
//
// End is either the offset one past a '\n' byte or equal to the file size
// (only for the final chunk of a file that does not end with '\n').
type Chunk struct {
	Index int
	Start int64
	End   int64
}

// Size returns the byte length of the chunk.
func (c Chunk) Size() int64 {
	return c.End - c.Start
}

// ErrInvalidCount is returned when the requested chunk count is non-positive.
var ErrInvalidCount = errors.New("chunk: count must be positive")

// Split divides a file of the given size into at most n line-aligned chunks.
//
// Each chunk ends at the byte after a '\n' (or at EOF for the final chunk).
// Lines are never split across chunks. When the file has fewer line breaks
// than n, fewer than n chunks are returned. For an empty file, Split returns
// a nil slice.
func Split(r io.ReaderAt, size int64, n int) ([]Chunk, error) {
	if n <= 0 {
		return nil, ErrInvalidCount
	}

	if size == 0 {
		return nil, nil
	}

	if n == 1 {
		return []Chunk{{Index: 0, Start: 0, End: size}}, nil
	}

	target := size / int64(n)
	if target == 0 {
		return []Chunk{{Index: 0, Start: 0, End: size}}, nil
	}

	boundaries, err := collectBoundaries(r, size, n, target)
	if err != nil {
		return nil, err
	}

	return buildChunks(boundaries, size), nil
}

// collectBoundaries walks the file at approximate split points and returns the
// end offsets of each non-final chunk (each one points past a '\n').
func collectBoundaries(r io.ReaderAt, size int64, n int, target int64) ([]int64, error) {
	boundaries := make([]int64, 0, n-1)

	for i := 1; i < n; i++ {
		pos := int64(i) * target
		if pos >= size {
			break
		}

		b, err := findNewline(r, pos, size)
		if err != nil {
			return nil, err
		}

		if b >= size {
			break
		}

		if len(boundaries) == 0 || b > boundaries[len(boundaries)-1] {
			boundaries = append(boundaries, b)
		}
	}

	return boundaries, nil
}

// buildChunks turns a sorted list of boundary offsets into Chunks.
func buildChunks(boundaries []int64, size int64) []Chunk {
	chunks := make([]Chunk, 0, len(boundaries)+1)

	var start int64

	for i, b := range boundaries {
		chunks = append(chunks, Chunk{Index: i, Start: start, End: b})
		start = b
	}

	chunks = append(chunks, Chunk{Index: len(chunks), Start: start, End: size})

	return chunks
}

// findNewline returns the offset one past the first '\n' found at or after
// pos. If none is found before EOF, it returns size.
func findNewline(r io.ReaderAt, pos, size int64) (int64, error) {
	buf := make([]byte, readWindow)

	for pos < size {
		toRead := int64(len(buf))
		if pos+toRead > size {
			toRead = size - pos
		}

		nRead, err := r.ReadAt(buf[:toRead], pos)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, fmt.Errorf("chunk: read at %d: %w", pos, err)
		}

		if idx := bytes.IndexByte(buf[:nRead], '\n'); idx >= 0 {
			return pos + int64(idx) + 1, nil
		}

		if nRead == 0 {
			break
		}

		pos += int64(nRead)
	}

	return size, nil
}
