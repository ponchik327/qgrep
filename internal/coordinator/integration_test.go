package coordinator_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ponchik327/qgrep/internal/coordinator"
	"github.com/ponchik327/qgrep/internal/transport"
	"github.com/ponchik327/qgrep/internal/worker"
)

// startInProcessWorker spins up worker.Serve on a random localhost port and
// returns the listening address. Cleanup is registered via t.Cleanup.
func startInProcessWorker(t *testing.T) string {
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

	// Wait until the listener is actually accepting connections so the dial
	// in the test does not race with server startup.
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

// startCluster brings up n in-process workers and returns transport.Client
// instances for each. Closing of the clients is registered via t.Cleanup.
func startCluster(t *testing.T, n int) []transport.Client {
	t.Helper()

	clients := make([]transport.Client, 0, n)

	for range n {
		addr := startInProcessWorker(t)

		cli, err := transport.Dial(addr)
		require.NoError(t, err)

		t.Cleanup(func() { _ = cli.Close() })

		clients = append(clients, cli)
	}

	return clients
}

// makeCorpus writes a deterministic multi-line file useful for cross-checking
// against grep. Returns the file path.
func makeCorpus(t *testing.T, lines int) string {
	t.Helper()

	var sb strings.Builder

	for i := 1; i <= lines; i++ {
		switch i % 11 {
		case 0:
			fmt.Fprintf(&sb, "error: failure number %d\n", i)
		case 3:
			fmt.Fprintf(&sb, "ERROR caps on line %d\n", i)
		case 7:
			fmt.Fprintf(&sb, "warn: degraded at %d\n", i)
		default:
			fmt.Fprintf(&sb, "ok %d steady\n", i)
		}
	}

	path := filepath.Join(t.TempDir(), "corpus.txt")
	require.NoError(t, os.WriteFile(path, []byte(sb.String()), 0o600))

	return path
}

// grepOutput runs system grep with the given flags and returns its stdout. It
// asserts grep exited 0 (matches found) or 1 (no matches). Returns ("", "") to
// signal the caller to skip when grep is missing.
func grepOutput(t *testing.T, args ...string) (string, bool) {
	t.Helper()

	bin, err := exec.LookPath("grep")
	if err != nil {
		return "", false
	}

	cmd := exec.CommandContext(t.Context(), bin, args...)

	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() > 1 {
			require.NoError(t, err)
		}
	}

	return string(out), true
}

func TestIntegration_QuorumAgreesWithGrep(t *testing.T) {
	t.Parallel()

	const (
		workers  = 3
		replicas = 3
		chunks   = 4
		lines    = 2000
	)

	path := makeCorpus(t, lines)
	clients := startCluster(t, workers)

	co, err := coordinator.New(coordinator.NewRoundRobinPool(clients), nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "error", File: path, Chunks: chunks, Replicas: replicas,
		IgnoreCase: true, LineNo: true,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)

	expected, ok := grepOutput(t, "-in", "error", path)
	if !ok {
		t.Skip("system grep unavailable")
	}

	assert.Equal(t, expected, out.String())
}

func TestIntegration_SingleReplicaRoundRobinAgreesWithGrep(t *testing.T) {
	t.Parallel()

	const (
		workers = 4
		chunks  = 8
		lines   = 1500
	)

	path := makeCorpus(t, lines)
	clients := startCluster(t, workers)

	co, err := coordinator.New(coordinator.NewRoundRobinPool(clients), nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "degraded", File: path, Chunks: chunks, Replicas: 1, LineNo: true,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)

	expected, ok := grepOutput(t, "-n", "degraded", path)
	if !ok {
		t.Skip("system grep unavailable")
	}

	assert.Equal(t, expected, out.String())
}

func TestIntegration_InvertCountAndRegexp(t *testing.T) {
	t.Parallel()

	path := makeCorpus(t, 500)
	clients := startCluster(t, 2)

	co, err := coordinator.New(coordinator.NewRoundRobinPool(clients), nil)
	require.NoError(t, err)

	// -v -c against a regexp: count of lines NOT matching "^error".
	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "^error", File: path, Chunks: 3, Replicas: 1,
		Regexp: true, Invert: true, Count: true,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)

	expected, ok := grepOutput(t, "-cvE", "^error", path)
	if !ok {
		t.Skip("system grep unavailable")
	}

	assert.Equal(t, expected, out.String())
}

func TestIntegration_QuorumSurvivesOneDeadWorker(t *testing.T) {
	t.Parallel()

	const (
		workers  = 4 // one spare
		replicas = 3
	)

	path := makeCorpus(t, 800)

	// Bring up 4 real workers, then kill one before running the search by
	// closing its connection-less client and pointing it at a closed port.
	clients := startCluster(t, workers-1)

	// Add a 4th client dialled at a dead port. transport.Dial does not actually
	// connect (lazy), but Search will fail. The coordinator must reach quorum
	// from the remaining three.
	dead, err := transport.Dial("127.0.0.1:1") // port 1 is reserved → connection refused
	require.NoError(t, err)

	t.Cleanup(func() { _ = dead.Close() })

	pool := coordinator.NewRoundRobinPool(append(clients, dead))

	co, err := coordinator.New(pool, nil)
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := co.Run(t.Context(), &out, coordinator.Options{
		Pattern: "warn", File: path, Chunks: 2, Replicas: replicas, LineNo: true,
	})
	require.NoError(t, err)
	assert.Equal(t, coordinator.ExitMatch, code)

	expected, ok := grepOutput(t, "-n", "warn", path)
	if !ok {
		t.Skip("system grep unavailable")
	}

	assert.Equal(t, expected, out.String())
}
