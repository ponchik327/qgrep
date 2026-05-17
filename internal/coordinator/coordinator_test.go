package coordinator_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/ponchik327/qgrep/internal/coordinator"
	"github.com/ponchik327/qgrep/internal/transport"
	"github.com/ponchik327/qgrep/internal/transport/mocks"
)

func writeTemp(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "in.txt")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

func TestNew_NoWorkers(t *testing.T) {
	t.Parallel()

	_, err := coordinator.New(nil, nil)
	require.ErrorIs(t, err, coordinator.ErrNoWorkers)
}

func TestRun_SingleChunkSingleWorker(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "alpha\nbeta\ngamma\n")
	cli := mocks.NewClient(t)

	// One chunk → one Search call. The mock returns a hit on line 2.
	cli.EXPECT().
		Search(mock.Anything, mock.MatchedBy(func(req *transport.SearchRequest) bool {
			return req.Pattern == "beta" && req.ChunkIndex == 0
		})).
		Return(&transport.SearchResponse{
			Matches:    []transport.MatchedLine{{LineInChunk: 2, Text: "beta"}},
			TotalLines: 3,
		}, nil).
		Once()

	co, err := coordinator.New([]transport.Client{cli}, nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "beta", File: path, Chunks: 1, LineNo: true,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)
	assert.Equal(t, "2:beta\n", out.String())
}

func TestRun_RoundRobinAcrossWorkers(t *testing.T) {
	t.Parallel()

	// 4 chunks worth of content; with --chunks=4 we get 4 distinct chunks.
	path := writeTemp(
		t,
		"a1\na2\na3\na4\na5\n"+
			"b1\nb2\nb3\nb4\nb5\n"+
			"c1\nc2\nc3\nc4\nc5\n"+
			"d1\nd2\nd3\nd4\nd5\n",
	)

	const numWorkers = 2

	clients := make([]transport.Client, numWorkers)
	calls := make([]atomic.Int32, numWorkers)

	for i := range numWorkers {
		cli := mocks.NewClient(t)
		cli.EXPECT().
			Search(mock.Anything, mock.Anything).
			RunAndReturn(func(_ context.Context, req *transport.SearchRequest) (*transport.SearchResponse, error) {
				calls[i].Add(1)
				// Assert that this client only receives chunks where chunkIndex % numWorkers == i.
				assert.Equal(t, i, req.ChunkIndex%numWorkers, "chunk %d went to wrong worker %d", req.ChunkIndex, i)
				// Each chunk reports 5 lines, one match on its first line.
				return &transport.SearchResponse{
					Matches:    []transport.MatchedLine{{LineInChunk: 1, Text: "hit"}},
					TotalLines: 5,
				}, nil
			})

		clients[i] = cli
	}

	co, err := coordinator.New(clients, nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "hit", File: path, Chunks: 4, LineNo: true,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)

	// Global line numbers: chunk 0 starts at 1, chunk 1 at 6, chunk 2 at 11, chunk 3 at 16.
	assert.Equal(t, "1:hit\n6:hit\n11:hit\n16:hit\n", out.String())

	// Round-robin distributed 4 chunks across 2 workers evenly.
	assert.Equal(t, int32(2), calls[0].Load())
	assert.Equal(t, int32(2), calls[1].Load())
}

func TestRun_Count(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "x\ny\nx\nz\nx\n")
	cli := mocks.NewClient(t)
	cli.EXPECT().
		Search(mock.Anything, mock.Anything).
		Return(&transport.SearchResponse{
			Matches: []transport.MatchedLine{
				{LineInChunk: 1, Text: "x"},
				{LineInChunk: 3, Text: "x"},
				{LineInChunk: 5, Text: "x"},
			},
			TotalLines: 5,
		}, nil).
		Once()

	co, err := coordinator.New([]transport.Client{cli}, nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "x", File: path, Chunks: 1, Count: true,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)
	assert.Equal(t, "3\n", out.String())
}

func TestRun_NoMatchExitsOne(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "alpha\nbeta\n")
	cli := mocks.NewClient(t)
	cli.EXPECT().
		Search(mock.Anything, mock.Anything).
		Return(&transport.SearchResponse{TotalLines: 2}, nil).
		Once()

	co, err := coordinator.New([]transport.Client{cli}, nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "absent", File: path, Chunks: 1,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitNoMatch, code)
	assert.Empty(t, out.String())
}

func TestRun_WorkerErrorPropagates(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "alpha\nbeta\n")
	cli := mocks.NewClient(t)

	wantErr := errors.New("boom")
	cli.EXPECT().
		Search(mock.Anything, mock.Anything).
		Return(nil, wantErr).
		Once()

	co, err := coordinator.New([]transport.Client{cli}, nil)
	require.NoError(t, err)

	_, err = co.Run(t.Context(), &bytes.Buffer{}, coordinator.Options{
		Pattern: "x", File: path, Chunks: 1,
	})
	require.Error(t, err)
	require.ErrorIs(t, err, wantErr)
}

func TestRun_MissingFile(t *testing.T) {
	t.Parallel()

	cli := mocks.NewClient(t)
	// No Search call expected — coordinator must fail before dispatch.

	co, err := coordinator.New([]transport.Client{cli}, nil)
	require.NoError(t, err)

	_, err = co.Run(t.Context(), &bytes.Buffer{}, coordinator.Options{
		Pattern: "x",
		File:    filepath.Join(t.TempDir(), "nope"),
		Chunks:  1,
	})
	require.Error(t, err)
}
