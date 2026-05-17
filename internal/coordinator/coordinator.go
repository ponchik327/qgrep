// Package coordinator implements qgrep's `search` mode.
//
// It plans the chunk layout locally, fans out one RPC per chunk to a
// transport.Client (round-robin across workers), collects responses, and
// emits the aggregated grep output. Quorum/replication will be added in a
// later step; for now each chunk goes to exactly one worker.
package coordinator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"sync"

	"github.com/ponchik327/qgrep/internal/chunk"
	"github.com/ponchik327/qgrep/internal/scanner"
	"github.com/ponchik327/qgrep/internal/transport"
)

// ExitMatch and ExitNoMatch mirror grep's exit codes.
const (
	ExitMatch   = 0
	ExitNoMatch = 1
)

// ErrNoWorkers is returned when New is called with no clients.
var ErrNoWorkers = errors.New("coordinator: no workers configured")

// Options configure a single distributed search.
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

// Coordinator drives the distributed search across a fixed worker pool.
type Coordinator struct {
	clients []transport.Client
	log     *slog.Logger
}

// New returns a coordinator that fans work out across clients. A nil logger
// is replaced with a no-op logger.
func New(clients []transport.Client, log *slog.Logger) (*Coordinator, error) {
	if len(clients) == 0 {
		return nil, ErrNoWorkers
	}

	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	return &Coordinator{clients: clients, log: log}, nil
}

// Run performs the search and writes results to out. The return code follows
// grep's convention: 0 on at least one match, 1 on none.
func (co *Coordinator) Run(ctx context.Context, out io.Writer, opts Options) (int, error) {
	chunks, err := planChunks(opts)
	if err != nil {
		return ExitNoMatch, err
	}

	results, err := co.dispatch(ctx, chunks, opts)
	if err != nil {
		return ExitNoMatch, err
	}

	matchCount, err := scanner.Emit(out, results, scanner.EmitOptions{
		Count:  opts.Count,
		LineNo: opts.LineNo,
	})
	if err != nil {
		return ExitNoMatch, fmt.Errorf("coordinator: emit: %w", err)
	}

	if matchCount == 0 {
		return ExitNoMatch, nil
	}

	return ExitMatch, nil
}

// planChunks opens the file just long enough to size it and split into chunks.
func planChunks(opts Options) ([]chunk.Chunk, error) {
	file, err := os.Open(opts.File)
	if err != nil {
		return nil, fmt.Errorf("coordinator: open %q: %w", opts.File, err)
	}

	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("coordinator: stat %q: %w", opts.File, err)
	}

	count := opts.Chunks
	if count <= 0 {
		count = runtime.NumCPU()
	}

	chunks, err := chunk.Split(file, info.Size(), count)
	if err != nil {
		return nil, fmt.Errorf("coordinator: split %q: %w", opts.File, err)
	}

	return chunks, nil
}

// dispatch sends one RPC per chunk in parallel and returns results ordered by
// chunk index. The first error from any chunk cancels the rest.
func (co *Coordinator) dispatch(ctx context.Context, chunks []chunk.Chunk, opts Options) ([]scanner.Result, error) {
	results := make([]scanner.Result, len(chunks))

	dispCtx, cancel := context.WithCancel(ctx)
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

			if dispCtx.Err() != nil {
				return
			}

			cli := co.clients[c.Index%len(co.clients)]

			co.log.Debug(
				"dispatching chunk",
				slog.Int("chunk", c.Index),
				slog.Int("worker", c.Index%len(co.clients)),
			)

			resp, err := cli.Search(dispCtx, buildRequest(c, opts))
			if err != nil {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("coordinator: chunk %d: %w", c.Index, err)

					cancel()
				})

				return
			}

			results[c.Index] = fromTransport(resp)
		}(c)
	}

	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("coordinator: %w", err)
	}

	return results, nil
}

// buildRequest builds the wire request for one chunk.
func buildRequest(c chunk.Chunk, opts Options) *transport.SearchRequest {
	return &transport.SearchRequest{
		File:       opts.File,
		Start:      c.Start,
		End:        c.End,
		ChunkIndex: c.Index,
		Pattern:    opts.Pattern,
		IgnoreCase: opts.IgnoreCase,
		Invert:     opts.Invert,
		Regexp:     opts.Regexp,
	}
}

// fromTransport converts a wire response into a scanner.Result so the same
// aggregation code path serves both `local` and `search`.
func fromTransport(resp *transport.SearchResponse) scanner.Result {
	matches := make([]scanner.Match, 0, len(resp.Matches))
	for _, m := range resp.Matches {
		matches = append(matches, scanner.Match{
			LineInChunk: m.LineInChunk,
			Line:        m.Text,
		})
	}

	return scanner.Result{Matches: matches, TotalLines: resp.TotalLines}
}
