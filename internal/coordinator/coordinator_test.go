package coordinator_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/ponchik327/qgrep/internal/coordinator"
	"github.com/ponchik327/qgrep/internal/transport"
	"github.com/ponchik327/qgrep/internal/transport/mocks"
)

// goodResp is the canonical "correct" response used across quorum tests.
var goodResp = &transport.SearchResponse{
	Matches:    []transport.MatchedLine{{LineInChunk: 1, Text: "hit"}},
	TotalLines: 3,
}

// badResp diverges from goodResp by the matched text.
var badResp = &transport.SearchResponse{
	Matches:    []transport.MatchedLine{{LineInChunk: 1, Text: "WRONG"}},
	TotalLines: 3,
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "in.txt")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

// poolOf builds a real RoundRobinPool over the given clients.
func poolOf(clients ...transport.Client) *coordinator.RoundRobinPool {
	return coordinator.NewRoundRobinPool(clients)
}

// alwaysReturns makes a mock that returns the given response for every Search call.
func alwaysReturns(t *testing.T, resp *transport.SearchResponse) *mocks.Client {
	t.Helper()

	cli := mocks.NewClient(t)
	cli.EXPECT().Search(mock.Anything, mock.Anything).Return(resp, nil).Maybe()

	return cli
}

func TestNew_NoWorkers(t *testing.T) {
	t.Parallel()

	_, err := coordinator.New(nil, nil)
	require.ErrorIs(t, err, coordinator.ErrNoWorkers)

	_, err = coordinator.New(coordinator.NewRoundRobinPool(nil), nil)
	require.ErrorIs(t, err, coordinator.ErrNoWorkers)
}

func TestRun_SingleReplicaSingleChunk(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "alpha\nbeta\ngamma\n")
	cli := mocks.NewClient(t)
	cli.EXPECT().
		Search(mock.Anything, mock.MatchedBy(func(req *transport.SearchRequest) bool {
			return req.Pattern == "beta" && req.ChunkIndex == 0
		})).
		Return(&transport.SearchResponse{
			Matches:    []transport.MatchedLine{{LineInChunk: 2, Text: "beta"}},
			TotalLines: 3,
		}, nil).
		Once()

	co, err := coordinator.New(poolOf(cli), nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "beta", File: path, Chunks: 1, LineNo: true,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)
	assert.Equal(t, "2:beta\n", out.String())
}

func TestRun_QuorumAllReplicasAgree(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "x\nhit\n")

	clients := make([]transport.Client, 3)
	for i := range 3 {
		clients[i] = alwaysReturns(t, goodResp)
	}

	co, err := coordinator.New(poolOf(clients...), nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "hit", File: path, Chunks: 1, Replicas: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)
	assert.Equal(t, "hit\n", out.String())
}

func TestRun_QuorumOneReplicaDiverges(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "x\nhit\n")

	// 2 good + 1 bad replicas: quorum 2 still met by the good pair.
	clients := []transport.Client{
		alwaysReturns(t, goodResp),
		alwaysReturns(t, goodResp),
		alwaysReturns(t, badResp),
	}

	co, err := coordinator.New(poolOf(clients...), nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "hit", File: path, Chunks: 1, Replicas: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)
	assert.Equal(t, "hit\n", out.String())
}

func TestRun_QuorumWorkerFailsThenReplacementSucceeds(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "x\nhit\n")

	// 3 replicas requested, 4-worker pool. First-launched worker errors out,
	// coordinator must recruit the 4th and still hit quorum=2 with the rest.
	failing := mocks.NewClient(t)
	failing.EXPECT().Search(mock.Anything, mock.Anything).
		Return(nil, errors.New("net broken")).Once()

	clients := []transport.Client{
		failing,
		alwaysReturns(t, goodResp),
		alwaysReturns(t, goodResp),
		alwaysReturns(t, goodResp),
	}

	co, err := coordinator.New(poolOf(clients...), nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "hit", File: path, Chunks: 1, Replicas: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)
	assert.Equal(t, "hit\n", out.String())
}

func TestRun_QuorumTimeoutWorkerRecruitsReplacement(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "x\nhit\n")

	// One worker returns a context.DeadlineExceeded error — same shape as a
	// timed-out RPC. Coordinator should recruit the spare and still reach
	// quorum of 2.
	stuck := mocks.NewClient(t)
	stuck.EXPECT().Search(mock.Anything, mock.Anything).
		Return(nil, context.DeadlineExceeded).Once()

	clients := []transport.Client{
		stuck,
		alwaysReturns(t, goodResp),
		alwaysReturns(t, goodResp),
		alwaysReturns(t, goodResp),
	}

	co, err := coordinator.New(poolOf(clients...), nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "hit", File: path, Chunks: 1, Replicas: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)
	assert.Equal(t, "hit\n", out.String())
}

func TestRun_QuorumAllReplicasDiverge_Fails(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "x\nhit\n")

	// Three workers, three distinct answers → quorum impossible.
	respA := &transport.SearchResponse{
		Matches: []transport.MatchedLine{{LineInChunk: 1, Text: "A"}}, TotalLines: 2,
	}
	respB := &transport.SearchResponse{
		Matches: []transport.MatchedLine{{LineInChunk: 1, Text: "B"}}, TotalLines: 2,
	}
	respC := &transport.SearchResponse{
		Matches: []transport.MatchedLine{{LineInChunk: 1, Text: "C"}}, TotalLines: 2,
	}

	clients := []transport.Client{
		alwaysReturns(t, respA),
		alwaysReturns(t, respB),
		alwaysReturns(t, respC),
	}

	co, err := coordinator.New(poolOf(clients...), nil)
	require.NoError(t, err)

	_, err = co.Run(t.Context(), &bytes.Buffer{}, coordinator.Options{
		Pattern: "hit", File: path, Chunks: 1, Replicas: 3,
	})
	require.ErrorIs(t, err, coordinator.ErrQuorumFailed)
	assert.Contains(t, err.Error(), "chunk 0")
}

func TestRun_QuorumAllWorkersFail(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "x\nhit\n")

	clients := make([]transport.Client, 3)

	for i := range 3 {
		cli := mocks.NewClient(t)
		cli.EXPECT().Search(mock.Anything, mock.Anything).
			Return(nil, errors.New("down")).Maybe()

		clients[i] = cli
	}

	co, err := coordinator.New(poolOf(clients...), nil)
	require.NoError(t, err)

	_, err = co.Run(t.Context(), &bytes.Buffer{}, coordinator.Options{
		Pattern: "hit", File: path, Chunks: 1, Replicas: 3,
	})
	require.ErrorIs(t, err, coordinator.ErrQuorumFailed)
	assert.Contains(t, err.Error(), "chunk 0")
}

func TestRun_PoolSmallerThanThreshold_FailsImmediately(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "x\nhit\n")

	// Replicas=3 → threshold=2, but only 1 worker. Cannot ever reach quorum.
	cli := mocks.NewClient(t)
	// Search may or may not be invoked depending on early-fail timing; allow zero calls.
	cli.EXPECT().Search(mock.Anything, mock.Anything).Return(goodResp, nil).Maybe()

	co, err := coordinator.New(poolOf(cli), nil)
	require.NoError(t, err)

	_, err = co.Run(t.Context(), &bytes.Buffer{}, coordinator.Options{
		Pattern: "hit", File: path, Chunks: 1, Replicas: 3,
	})
	require.ErrorIs(t, err, coordinator.ErrQuorumFailed)
}

func TestRun_QuorumCancelsLosingReplicas(t *testing.T) {
	t.Parallel()

	path := writeTemp(t, "x\nhit\n")

	// Two fast good replies should reach quorum; the third never gets a
	// reply chance. We verify the slow one is started but its result is
	// never used (count == 1 is OK, we only assert quorum reached fast).
	var slowStarted atomic.Int32

	slow := mocks.NewClient(t)
	slow.EXPECT().Search(mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, _ *transport.SearchRequest) (*transport.SearchResponse, error) {
			slowStarted.Add(1)

			select {
			case <-time.After(2 * time.Second):
				return goodResp, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}).Maybe()

	clients := []transport.Client{
		alwaysReturns(t, goodResp),
		alwaysReturns(t, goodResp),
		slow,
	}

	co, err := coordinator.New(poolOf(clients...), nil)
	require.NoError(t, err)

	start := time.Now()

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "hit", File: path, Chunks: 1, Replicas: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)
	// The slow worker should never be allowed to delay the result: total
	// time should be far below its 2s sleep.
	assert.Less(t, time.Since(start), time.Second, "quorum did not cancel slow replica")
}

func TestRun_RoundRobinAcrossWorkers_NoQuorum(t *testing.T) {
	t.Parallel()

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
			RunAndReturn(func(_ context.Context, _ *transport.SearchRequest) (*transport.SearchResponse, error) {
				calls[i].Add(1)

				return &transport.SearchResponse{
					Matches:    []transport.MatchedLine{{LineInChunk: 1, Text: "hit"}},
					TotalLines: 5,
				}, nil
			})

		clients[i] = cli
	}

	co, err := coordinator.New(poolOf(clients...), nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "hit", File: path, Chunks: 4, LineNo: true, Replicas: 1,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)
	assert.Equal(t, "1:hit\n6:hit\n11:hit\n16:hit\n", out.String())
	// All 4 chunks went out, single replica each.
	assert.Equal(t, int32(4), calls[0].Load()+calls[1].Load())
}

func TestRun_MissingFile(t *testing.T) {
	t.Parallel()

	cli := alwaysReturns(t, goodResp)

	co, err := coordinator.New(poolOf(cli), nil)
	require.NoError(t, err)

	_, err = co.Run(t.Context(), &bytes.Buffer{}, coordinator.Options{
		Pattern: "x",
		File:    filepath.Join(t.TempDir(), "nope"),
		Chunks:  1,
	})
	require.Error(t, err)
}
