package coordinator

import (
	"sync/atomic"

	"github.com/ponchik327/qgrep/internal/transport"
)

// Worker pairs a stable id with its transport client. The id lets the chunk
// runner remember which workers it has already tried for the current chunk.
type Worker struct {
	ID     int
	Client transport.Client
}

// WorkerPool decides which worker to send a given chunk to.
//
// The chunk runner calls Get repeatedly during quorum collection: once for
// each initial replica, then again for each failed worker that needs a
// replacement. The `tried` map carries the ids the runner has already used
// for this chunk so the pool can hand out a fresh one.
type WorkerPool interface {
	// Total reports the number of workers the pool can ever hand out.
	Total() int
	// Get returns a worker whose id is not in tried, plus true. If no such
	// worker exists, ok is false.
	Get(tried map[int]bool) (Worker, bool)
}

// RoundRobinPool serves workers in round-robin order, starting from a moving
// cursor so concurrent chunks do not all hit the same worker first.
type RoundRobinPool struct {
	workers []Worker
	cursor  atomic.Int64
}

// NewRoundRobinPool wraps a list of clients into a pool. Worker ids match the
// position of each client in the input slice.
func NewRoundRobinPool(clients []transport.Client) *RoundRobinPool {
	workers := make([]Worker, len(clients))
	for i, c := range clients {
		workers[i] = Worker{ID: i, Client: c}
	}

	return &RoundRobinPool{workers: workers}
}

// Total reports the size of the pool.
func (p *RoundRobinPool) Total() int {
	return len(p.workers)
}

// Get returns the next worker not in tried, advancing the round-robin cursor.
func (p *RoundRobinPool) Get(tried map[int]bool) (Worker, bool) {
	n := len(p.workers)
	if n == 0 {
		return Worker{}, false
	}

	start := int(p.cursor.Add(1) - 1)

	for i := range n {
		w := p.workers[(start+i)%n]
		if !tried[w.ID] {
			return w, true
		}
	}

	return Worker{}, false
}
