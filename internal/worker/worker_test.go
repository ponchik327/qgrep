package worker_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/ponchik327/qgrep/internal/pb"
	"github.com/ponchik327/qgrep/internal/transport"
	"github.com/ponchik327/qgrep/internal/worker"
)

// writeTemp drops content into a temp file and returns its path.
func writeTemp(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "in.txt")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

// startServer spins up worker.Serve on a random localhost port and returns
// the listening address. It cleans itself up via t.Cleanup.
func startServer(t *testing.T) string {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	addr := lis.Addr().String()
	require.NoError(t, lis.Close())

	ctx, cancel := context.WithCancel(t.Context())

	done := make(chan struct{})

	go func() {
		defer close(done)

		err := worker.Serve(ctx, addr, nil)
		assert.NoError(t, err)
	}()

	// Wait until the listener is actually up so the dial in the test does not
	// race with server startup.
	require.Eventually(t, func() bool {
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr != nil {
			return false
		}

		_ = conn.Close()

		return true
	}, 2*time.Second, 10*time.Millisecond)

	t.Cleanup(func() {
		cancel()
		<-done
	})

	return addr
}

func TestServer_SearchDirect(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "alpha\nbeta\ngamma\nbeta delta\n")

	srv := worker.NewServer(nil)

	resp, err := srv.Search(t.Context(), &pb.SearchRequest{
		File:    path,
		Start:   0,
		End:     int64(len("alpha\nbeta\ngamma\nbeta delta\n")),
		Pattern: "beta",
	})
	require.NoError(t, err)
	require.Len(t, resp.GetMatches(), 2)
	assert.Equal(t, "beta", resp.GetMatches()[0].GetText())
	assert.Equal(t, "beta delta", resp.GetMatches()[1].GetText())
	assert.Equal(t, int32(4), resp.GetTotalLines())
}

func TestServer_MissingFile(t *testing.T) {
	t.Parallel()

	srv := worker.NewServer(nil)

	_, err := srv.Search(t.Context(), &pb.SearchRequest{
		File:    filepath.Join(t.TempDir(), "nope"),
		Pattern: "x",
	})
	require.Error(t, err)
}

func TestServer_InvalidRegexp(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "hello\n")

	srv := worker.NewServer(nil)

	_, err := srv.Search(t.Context(), &pb.SearchRequest{
		File: path, Pattern: "[unclosed", Regexp: true,
	})
	require.Error(t, err)
}

func TestServe_RoundTripWithGRPCClient(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "alpha\nbeta\nBETA\ngamma\n")
	addr := startServer(t)

	cli, err := transport.Dial(addr)
	require.NoError(t, err)

	defer func() { _ = cli.Close() }()

	resp, err := cli.Search(t.Context(), &transport.SearchRequest{
		File:       path,
		Start:      0,
		End:        int64(len("alpha\nbeta\nBETA\ngamma\n")),
		Pattern:    "beta",
		IgnoreCase: true,
	})
	require.NoError(t, err)
	assert.Equal(t, 4, resp.TotalLines)

	got := make([]string, 0, len(resp.Matches))
	for _, m := range resp.Matches {
		got = append(got, m.Text)
	}

	assert.Equal(t, []string{"beta", "BETA"}, got)
}

func TestServe_GracefulStopOnContextCancel(t *testing.T) {
	t.Parallel()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	addr := lis.Addr().String()
	require.NoError(t, lis.Close())

	ctx, cancel := context.WithCancel(t.Context())

	var (
		wg       sync.WaitGroup
		serveErr error
	)

	wg.Add(1)

	go func() {
		defer wg.Done()

		serveErr = worker.Serve(ctx, addr, nil)
	}()

	// Give the server a moment to bind, then cancel and verify Serve returns.
	require.Eventually(t, func() bool {
		conn, dialErr := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if dialErr != nil {
			return false
		}

		_ = conn.Close()

		return true
	}, time.Second, 10*time.Millisecond)

	cancel()
	wg.Wait()
	require.NoError(t, serveErr)
}

// TestServe_GRPCDialWithRawClient round-trips against a raw pb client to
// confirm the proto wire shape (not just the typed transport.Client wrapper).
func TestServe_GRPCDialWithRawClient(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "one\ntwo\nthree\n")
	addr := startServer(t)

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)

	defer func() { _ = conn.Close() }()

	cli := pb.NewQgrepClient(conn)

	resp, err := cli.Search(t.Context(), &pb.SearchRequest{
		File: path, Start: 0, End: int64(len("one\ntwo\nthree\n")), Pattern: "two",
	})
	require.NoError(t, err)
	require.Len(t, resp.GetMatches(), 1)
	assert.Equal(t, "two", resp.GetMatches()[0].GetText())
	assert.Equal(t, int32(2), resp.GetMatches()[0].GetLineInChunk())
}
