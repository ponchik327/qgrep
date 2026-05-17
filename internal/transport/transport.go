// Package transport defines the network boundary between the coordinator and
// workers.
//
// The Client interface is deliberately expressed in native Go types so the
// coordinator can stay agnostic of the wire format. A gRPC adapter (built on
// the generated code in internal/pb) is the production implementation; a
// mockery-generated mock backs the unit tests.
package transport

import "context"

// SearchRequest describes one unit of work: scan [Start, End) of File for
// Pattern with the given grep flags.
type SearchRequest struct {
	File       string
	Start      int64
	End        int64
	ChunkIndex int
	Pattern    string
	IgnoreCase bool // -i
	Invert     bool // -v
	Regexp     bool // -E
}

// MatchedLine is one matched line within a chunk.
type MatchedLine struct {
	// LineInChunk is the 1-based line offset inside the chunk. The
	// coordinator turns it into a global line number via prefix-sum over
	// earlier chunks' TotalLines.
	LineInChunk int
	Text        string
}

// SearchResponse is the worker's reply for one chunk.
type SearchResponse struct {
	Matches    []MatchedLine
	TotalLines int
}

// Client talks to a single worker over the network.
//
// Implementations must be safe for concurrent use: the coordinator fans out
// many requests over each connection in parallel.
type Client interface {
	Search(ctx context.Context, req *SearchRequest) (*SearchResponse, error)
}
