package transport

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/ponchik327/qgrep/internal/pb"
)

// GRPCClient is the production transport.Client backed by gRPC over plain TCP.
//
// It is safe for concurrent use: a single grpc.ClientConn multiplexes streams
// across goroutines.
type GRPCClient struct {
	conn *grpc.ClientConn
	cli  pb.QgrepClient
	addr string
}

// Dial opens a gRPC connection to addr. The connection is established lazily
// by the underlying gRPC library; Dial itself does not block.
func Dial(addr string) (*GRPCClient, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("transport: dial %q: %w", addr, err)
	}

	return &GRPCClient{conn: conn, cli: pb.NewQgrepClient(conn), addr: addr}, nil
}

// Addr returns the address this client was dialled with (useful for logs).
func (c *GRPCClient) Addr() string {
	return c.addr
}

// Close releases the underlying connection.
func (c *GRPCClient) Close() error {
	if err := c.conn.Close(); err != nil {
		return fmt.Errorf("transport: close %q: %w", c.addr, err)
	}

	return nil
}

// Search sends a SearchRequest to the worker and decodes the response.
func (c *GRPCClient) Search(ctx context.Context, req *SearchRequest) (*SearchResponse, error) {
	pbReq := &pb.SearchRequest{
		File:       req.File,
		Start:      req.Start,
		End:        req.End,
		ChunkIndex: int32(req.ChunkIndex), //nolint:gosec // chunk index fits in int32
		Pattern:    req.Pattern,
		IgnoreCase: req.IgnoreCase,
		Invert:     req.Invert,
		Regexp:     req.Regexp,
	}

	pbResp, err := c.cli.Search(ctx, pbReq)
	if err != nil {
		return nil, fmt.Errorf("transport: search %q chunk %d: %w", c.addr, req.ChunkIndex, err)
	}

	matches := make([]MatchedLine, 0, len(pbResp.GetMatches()))
	for _, m := range pbResp.GetMatches() {
		matches = append(matches, MatchedLine{
			LineInChunk: int(m.GetLineInChunk()),
			Text:        m.GetText(),
		})
	}

	return &SearchResponse{
		Matches:    matches,
		TotalLines: int(pbResp.GetTotalLines()),
	}, nil
}
