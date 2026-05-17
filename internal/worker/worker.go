// Package worker implements qgrep's `serve` mode: a gRPC server that scans
// one chunk of a file per incoming Search RPC.
//
// One goroutine handles each request (gRPC's default). Workers assume the
// target file is reachable on a shared filesystem and re-open it per
// request — chunk content is never sent over the wire.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"

	"google.golang.org/grpc"

	"github.com/ponchik327/qgrep/internal/chunk"
	"github.com/ponchik327/qgrep/internal/matcher"
	"github.com/ponchik327/qgrep/internal/pb"
	"github.com/ponchik327/qgrep/internal/scanner"
)

// Server is the gRPC handler for the Qgrep service.
type Server struct {
	pb.UnimplementedQgrepServer

	log *slog.Logger
}

// NewServer returns a worker server. A nil logger is replaced with a
// no-op logger.
func NewServer(log *slog.Logger) *Server {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	return &Server{log: log}
}

// Search opens the requested file, scans the chunk, and returns the matches.
func (s *Server) Search(_ context.Context, req *pb.SearchRequest) (*pb.SearchResponse, error) {
	s.log.Debug(
		"search request",
		slog.Int("chunk", int(req.GetChunkIndex())),
		slog.String("file", req.GetFile()),
		slog.Int64("start", req.GetStart()),
		slog.Int64("end", req.GetEnd()),
	)

	m, err := matcher.New(req.GetPattern(), matcher.Options{
		IgnoreCase: req.GetIgnoreCase(),
		Invert:     req.GetInvert(),
		Regexp:     req.GetRegexp(),
	})
	if err != nil {
		return nil, fmt.Errorf("worker: matcher: %w", err)
	}

	file, err := os.Open(req.GetFile())
	if err != nil {
		return nil, fmt.Errorf("worker: open %q: %w", req.GetFile(), err)
	}

	defer func() { _ = file.Close() }()

	res, err := scanner.Scan(file, chunk.Chunk{
		Index: int(req.GetChunkIndex()),
		Start: req.GetStart(),
		End:   req.GetEnd(),
	}, m)
	if err != nil {
		return nil, fmt.Errorf("worker: scan: %w", err)
	}

	return toProto(res), nil
}

// toProto converts an internal scanner.Result into its wire form.
func toProto(r scanner.Result) *pb.SearchResponse {
	out := &pb.SearchResponse{
		TotalLines: int32(r.TotalLines), //nolint:gosec // line counts comfortably fit in int32
		Matches:    make([]*pb.MatchedLine, 0, len(r.Matches)),
	}

	for _, m := range r.Matches {
		out.Matches = append(out.Matches, &pb.MatchedLine{
			LineInChunk: int32(m.LineInChunk), //nolint:gosec // see above
			Text:        m.Line,
		})
	}

	return out
}

// Serve starts a gRPC server on addr and blocks until ctx is cancelled or the
// server fails. On ctx cancellation it calls GracefulStop so in-flight
// requests finish before the process exits.
func Serve(ctx context.Context, addr string, log *slog.Logger) error {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("worker: listen %q: %w", addr, err)
	}

	srv := grpc.NewServer()
	pb.RegisterQgrepServer(srv, NewServer(log))

	log.Info("worker listening", slog.String("addr", lis.Addr().String()))

	errCh := make(chan error, 1)

	go func() {
		if serveErr := srv.Serve(lis); serveErr != nil && !errors.Is(serveErr, grpc.ErrServerStopped) {
			errCh <- fmt.Errorf("worker: serve: %w", serveErr)

			return
		}

		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		log.Info("worker shutting down")
		srv.GracefulStop()

		return <-errCh
	case err := <-errCh:
		return err
	}
}
