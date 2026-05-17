// Package local implements qgrep's single-process mode.
//
// It uses the same chunker and matcher as the distributed path, but runs the
// per-chunk work in goroutines inside one process instead of dispatching it
// over the network. The output is identical to standard grep so it can be
// diffed in tests and benchmarks.
package local

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"

	"github.com/ponchik327/qgrep/internal/chunk"
	"github.com/ponchik327/qgrep/internal/matcher"
	"github.com/ponchik327/qgrep/internal/scanner"
)

// ExitMatch is grep's "at least one line matched" exit code.
const ExitMatch = 0

// ExitNoMatch is grep's "ran successfully but matched nothing" exit code.
const ExitNoMatch = 1

// Options configure a single local run.
type Options struct {
	Pattern    string
	File       string
	Chunks     int // 0 → runtime.NumCPU()
	IgnoreCase bool
	Invert     bool
	Regexp     bool
	Count      bool
	LineNo     bool
}

// Run performs the search and writes results to out. It returns the exit code
// that qgrep should propagate to the OS (0 for matches, 1 for none).
func Run(ctx context.Context, out io.Writer, opts Options) (int, error) {
	m, err := matcher.New(opts.Pattern, matcher.Options{
		IgnoreCase: opts.IgnoreCase,
		Invert:     opts.Invert,
		Regexp:     opts.Regexp,
	})
	if err != nil {
		return ExitNoMatch, fmt.Errorf("local: build matcher: %w", err)
	}

	file, size, err := openFile(opts.File)
	if err != nil {
		return ExitNoMatch, err
	}

	defer func() { _ = file.Close() }()

	chunkCount := opts.Chunks
	if chunkCount <= 0 {
		chunkCount = runtime.NumCPU()
	}

	chunks, err := chunk.Split(file, size, chunkCount)
	if err != nil {
		return ExitNoMatch, fmt.Errorf("local: split file: %w", err)
	}

	results, err := scanAll(ctx, file, chunks, m)
	if err != nil {
		return ExitNoMatch, err
	}

	return emit(out, results, opts)
}

// openFile opens the path read-only and returns it along with its size.
func openFile(path string) (*os.File, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, fmt.Errorf("local: open %q: %w", path, err)
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()

		return nil, 0, fmt.Errorf("local: stat %q: %w", path, err)
	}

	return file, info.Size(), nil
}

// scanAll runs scanner.Scan in parallel for each chunk and returns the
// results in chunk-index order. It cancels in-flight work as soon as one
// chunk fails or ctx is cancelled.
func scanAll(ctx context.Context, r io.ReaderAt, chunks []chunk.Chunk, m matcher.Matcher) ([]scanner.Result, error) {
	results := make([]scanner.Result, len(chunks))

	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)

	for _, c := range chunks {
		wg.Add(1)

		go func(c chunk.Chunk) {
			defer wg.Done()

			if scanCtx.Err() != nil {
				return
			}

			res, err := scanner.Scan(r, c, m)
			if err != nil {
				errOnce.Do(func() {
					firstErr = err

					cancel()
				})

				return
			}

			results[c.Index] = res
		}(c)
	}

	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("local: %w", err)
	}

	return results, nil
}

// emit writes the results to out in grep's format and returns the exit code.
func emit(out io.Writer, results []scanner.Result, opts Options) (int, error) {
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

			global := globalBase + mt.LineInChunk
			if err := writeLine(out, mt.Line, global, opts.LineNo); err != nil {
				return ExitNoMatch, err
			}
		}

		globalBase += res.TotalLines
	}

	if opts.Count {
		if _, err := fmt.Fprintf(out, "%d\n", matchCount); err != nil {
			return ExitNoMatch, fmt.Errorf("local: write count: %w", err)
		}
	}

	if matchCount == 0 {
		return ExitNoMatch, nil
	}

	return ExitMatch, nil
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
		return fmt.Errorf("local: write line: %w", err)
	}

	return nil
}
