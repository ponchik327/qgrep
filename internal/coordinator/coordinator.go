// Package coordinator implements qgrep's `search` mode.
//
// It plans the chunk layout locally, fans each chunk out to N replicas drawn
// from a WorkerPool, applies an N/2+1 quorum over the replies, retries from
// other workers on failure, and emits the aggregated grep output.
package coordinator

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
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

// ErrNoWorkers is returned when the pool is empty.
var ErrNoWorkers = errors.New("coordinator: no workers configured")

// ErrQuorumFailed is wrapped when a chunk cannot reach quorum (either because
// the pool is too small or because replicas diverge).
var ErrQuorumFailed = errors.New("coordinator: quorum failed")

// Options configure a single distributed search.
type Options struct {
	Pattern    string
	File       string
	Chunks     int // 0 → runtime.NumCPU()
	Replicas   int // 0 → 1 (no replication); quorum threshold = Replicas/2+1
	IgnoreCase bool
	Invert     bool
	Regexp     bool
	Count      bool
	LineNo     bool
}

// Coordinator drives the distributed search across a worker pool.
type Coordinator struct {
	pool WorkerPool
	log  *slog.Logger
}

// New returns a coordinator backed by pool. A nil logger is replaced with a
// no-op logger.
func New(pool WorkerPool, log *slog.Logger) (*Coordinator, error) {
	if pool == nil || pool.Total() == 0 {
		return nil, ErrNoWorkers
	}

	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	return &Coordinator{pool: pool, log: log}, nil
}

// Run performs the search and writes results to out. Return code follows
// grep's convention: 0 on at least one match, 1 on none.
func (co *Coordinator) Run(ctx context.Context, out io.Writer, opts Options) (int, error) {
	chunks, err := planChunks(opts)
	if err != nil {
		return ExitNoMatch, err
	}

	replicas := opts.Replicas
	if replicas <= 0 {
		replicas = 1
	}

	results, err := co.dispatch(ctx, chunks, opts, replicas)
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

// dispatch runs every chunk through the quorum collector in parallel. The
// first failing chunk cancels the rest.
func (co *Coordinator) dispatch(
	ctx context.Context, chunks []chunk.Chunk, opts Options, replicas int,
) ([]scanner.Result, error) {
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

			res, err := co.runChunkWithQuorum(dispCtx, c, opts, replicas)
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
		return nil, fmt.Errorf("coordinator: %w", err)
	}

	return results, nil
}

// reply carries one worker's response for a single chunk through the runner.
type reply struct {
	workerID int
	resp     *transport.SearchResponse
	err      error
}

// runChunkWithQuorum collects replies for one chunk until quorum is reached
// or the pool is exhausted. Quorum is Replicas/2+1 identical responses by
// canonical hash.
func (co *Coordinator) runChunkWithQuorum(
	parent context.Context, c chunk.Chunk, opts Options, replicas int,
) (scanner.Result, error) {
	const quorumDivisor = 2

	threshold := replicas/quorumDivisor + 1

	// rpcWG tracks every Search goroutine. We wait on it before returning so
	// no RPC outlives this function: that keeps mock expectations satisfied
	// in tests and avoids leaking goroutines in production. Defers run LIFO,
	// so the order below is intentional — cancel runs first (unblocking the
	// in-flight RPCs), then rpcWG.Wait() drains them.
	var rpcWG sync.WaitGroup

	defer rpcWG.Wait()

	chunkCtx, cancel := context.WithCancel(parent)
	defer cancel()

	tried := make(map[int]bool, co.pool.Total())
	repliesCh := make(chan reply, co.pool.Total())

	inFlight := co.launchInitial(chunkCtx, &rpcWG, repliesCh, c, opts, replicas, tried)
	if inFlight < threshold {
		return scanner.Result{}, fmt.Errorf(
			"%w for chunk %d: only %d workers available, need %d",
			ErrQuorumFailed, c.Index, inFlight, threshold,
		)
	}

	counts := make(map[[sha256.Size]byte]int)

	for inFlight > 0 {
		select {
		case <-parent.Done():
			return scanner.Result{}, fmt.Errorf("coordinator: chunk %d: %w", c.Index, parent.Err())
		case r := <-repliesCh:
			inFlight--

			if r.err != nil {
				co.log.Warn(
					"worker error",
					slog.Int("chunk", c.Index),
					slog.Int("worker", r.workerID),
					slog.Any("err", r.err),
				)

				if co.tryRecruit(chunkCtx, &rpcWG, repliesCh, c, opts, tried) {
					inFlight++
				}

				continue
			}

			h := hashResponse(r.resp)
			counts[h]++

			co.log.Debug(
				"worker replied",
				slog.Int("chunk", c.Index),
				slog.Int("worker", r.workerID),
				slog.Int("count", counts[h]),
			)

			if counts[h] >= threshold {
				co.log.Debug(
					"quorum reached",
					slog.Int("chunk", c.Index),
					slog.Int("threshold", threshold),
				)

				return fromTransport(r.resp), nil
			}
		}
	}

	return scanner.Result{}, fmt.Errorf("%w for chunk %d", ErrQuorumFailed, c.Index)
}

// launchInitial picks up to `replicas` workers and dispatches them. Returns
// the number actually launched (capped by pool size).
func (co *Coordinator) launchInitial(
	ctx context.Context,
	wg *sync.WaitGroup,
	repliesCh chan<- reply,
	c chunk.Chunk,
	opts Options,
	replicas int,
	tried map[int]bool,
) int {
	launched := 0

	for range replicas {
		w, ok := co.pool.Get(tried)
		if !ok {
			break
		}

		tried[w.ID] = true

		co.launch(ctx, wg, repliesCh, w, c, opts)

		launched++
	}

	return launched
}

// tryRecruit picks one untried worker (if any) and dispatches to it.
// Returns true when a request was launched.
func (co *Coordinator) tryRecruit(
	ctx context.Context,
	wg *sync.WaitGroup,
	repliesCh chan<- reply,
	c chunk.Chunk,
	opts Options,
	tried map[int]bool,
) bool {
	w, ok := co.pool.Get(tried)
	if !ok {
		return false
	}

	tried[w.ID] = true

	co.launch(ctx, wg, repliesCh, w, c, opts)

	return true
}

// launch fires one Search RPC in its own goroutine. The reply is sent on
// repliesCh or dropped if ctx is already cancelled (quorum reached). The
// goroutine is tracked in wg so callers can wait for it.
func (co *Coordinator) launch(
	ctx context.Context, wg *sync.WaitGroup, repliesCh chan<- reply, w Worker, c chunk.Chunk, opts Options,
) {
	wg.Add(1)

	go func() {
		defer wg.Done()

		resp, err := w.Client.Search(ctx, buildRequest(c, opts))

		select {
		case repliesCh <- reply{workerID: w.ID, resp: resp, err: err}:
		case <-ctx.Done():
		}
	}()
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

// hashResponse returns a deterministic fingerprint of a SearchResponse so the
// coordinator can compare replicas for byte-identical agreement.
func hashResponse(r *transport.SearchResponse) [sha256.Size]byte {
	h := sha256.New()

	var buf [8]byte

	binary.BigEndian.PutUint64(buf[:], uint64(r.TotalLines)) //nolint:gosec // line count is non-negative
	_, _ = h.Write(buf[:])

	binary.BigEndian.PutUint64(buf[:], uint64(len(r.Matches)))
	_, _ = h.Write(buf[:])

	for _, m := range r.Matches {
		binary.BigEndian.PutUint64(buf[:], uint64(m.LineInChunk)) //nolint:gosec // line number is non-negative
		_, _ = h.Write(buf[:])
		_, _ = h.Write([]byte(m.Text))
		_, _ = h.Write([]byte{0}) // separator prevents text/line ambiguity
	}

	var out [sha256.Size]byte

	copy(out[:], h.Sum(nil))

	return out
}
