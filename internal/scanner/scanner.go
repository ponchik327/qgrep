// Package scanner reads one chunk of a file, iterates its lines, and reports
// which ones match a Matcher.
//
// The same scanner powers both the in-process `local` mode and the network
// `serve` mode, so a worker and a local run see exactly the same matches for
// the same chunk.
package scanner

import (
	"errors"
	"fmt"
	"io"

	"github.com/ponchik327/qgrep/internal/chunk"
	"github.com/ponchik327/qgrep/internal/matcher"
)

// EmitOptions select grep's output-formatting flags.
type EmitOptions struct {
	Count  bool // -c: print only the total match count
	LineNo bool // -n: prefix each line with its 1-based global line number
}

// Emit writes results to out in grep's format. It assigns global line numbers
// by prefix-summing TotalLines across the supplied chunks (which must be in
// chunk-index order). Returns the total number of matches.
func Emit(out io.Writer, results []Result, opts EmitOptions) (int, error) {
	var (
		matchCount int
		globalBase int
	)

	for _, res := range results {
		for _, mt := range res.Matches {
			matchCount++

			if opts.Count {
				continue
			}

			if err := writeLine(out, mt.Line, globalBase+mt.LineInChunk, opts.LineNo); err != nil {
				return matchCount, err
			}
		}

		globalBase += res.TotalLines
	}

	if opts.Count {
		if _, err := fmt.Fprintf(out, "%d\n", matchCount); err != nil {
			return matchCount, fmt.Errorf("scanner: write count: %w", err)
		}
	}

	return matchCount, nil
}

// writeLine emits one match in grep's "[lineno:]text" format.
func writeLine(out io.Writer, line string, lineNo int, withLineNo bool) error {
	var err error
	if withLineNo {
		_, err = fmt.Fprintf(out, "%d:%s\n", lineNo, line)
	} else {
		_, err = fmt.Fprintf(out, "%s\n", line)
	}

	if err != nil {
		return fmt.Errorf("scanner: write line: %w", err)
	}

	return nil
}

// Match is one line that matched the predicate, tagged with its 1-based
// offset inside the chunk. The coordinator converts this into a global line
// number via a prefix sum over earlier chunks.
type Match struct {
	LineInChunk int
	Line        string
}

// Result is the full output of scanning one chunk: every matched line plus
// the total number of newline-terminated lines (needed for global numbering).
type Result struct {
	Matches    []Match
	TotalLines int
}

// Scan reads c from r once, walks its lines, and returns the matches.
func Scan(r io.ReaderAt, c chunk.Chunk, m matcher.Matcher) (Result, error) {
	buf := make([]byte, c.Size())

	_, err := r.ReadAt(buf, c.Start)
	if err != nil && !errors.Is(err, io.EOF) {
		return Result{}, fmt.Errorf("scanner: read chunk %d: %w", c.Index, err)
	}

	var (
		matches []Match
		lineNo  int
		start   int
	)

	for i, b := range buf {
		if b != '\n' {
			continue
		}

		lineNo++

		line := buf[start:i]
		if m.Match(line) {
			matches = append(matches, Match{LineInChunk: lineNo, Line: string(line)})
		}

		start = i + 1
	}

	// Tail line without a trailing '\n' (only legal in the file's final chunk).
	if start < len(buf) {
		lineNo++

		line := buf[start:]
		if m.Match(line) {
			matches = append(matches, Match{LineInChunk: lineNo, Line: string(line)})
		}
	}

	return Result{Matches: matches, TotalLines: lineNo}, nil
}
