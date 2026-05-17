// Command qgrep is a distributed grep with quorum-based replication.
//
// It exposes three subcommands:
//
//	qgrep serve  --listen <addr>
//	qgrep search <pattern> <file> --workers <addr1,addr2,...> [flags]
//	qgrep local  <pattern> <file> [flags]
//
// Run `qgrep <subcommand> -h` for per-subcommand flags.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ponchik327/qgrep/internal/coordinator"
	"github.com/ponchik327/qgrep/internal/local"
	"github.com/ponchik327/qgrep/internal/transport"
	"github.com/ponchik327/qgrep/internal/worker"
)

// exitUsage is the conventional shell exit code for CLI usage errors.
const exitUsage = 2

// minArgs is the minimum number of os.Args entries (program name + subcommand).
const minArgs = 2

// defaultReplicas is the default per-chunk replication factor (quorum = 2).
const defaultReplicas = 3

const usage = `qgrep — distributed grep with quorum

usage:
  qgrep serve  --listen <addr>
  qgrep search <pattern> <file> --workers <addr1,addr2,...> [flags]
  qgrep local  <pattern> <file> [flags]

run 'qgrep <subcommand> -h' for subcommand flags.
`

func main() {
	os.Exit(run())
}

// run dispatches the subcommand and returns the exit code. Splitting this from
// main() keeps deferred cleanup (signal handlers, file closes) reachable.
func run() int {
	if len(os.Args) < minArgs {
		fmt.Fprint(os.Stderr, usage)

		return exitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch os.Args[1] {
	case "serve":
		return runServe(ctx, os.Args[2:])
	case "search":
		return runSearch(ctx, os.Args[2:])
	case "local":
		return runLocal(ctx, os.Args[2:])
	case "-h", "--help", "help":
		fmt.Fprint(os.Stdout, usage)

		return 0
	default:
		fmt.Fprintf(os.Stderr, "qgrep: unknown subcommand %q\n\n%s", os.Args[1], usage)

		return exitUsage
	}
}

// runSearch parses the `search` subcommand flags, dials each worker, and
// dispatches the search to a coordinator.
func runSearch(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)

	var (
		workers    = fs.String("workers", "", "comma-separated list of worker addresses")
		chunks     = fs.Int("chunks", 0, "number of chunks (0 = NumCPU)")
		replicas   = fs.Int("replicas", defaultReplicas, "replicas per chunk (quorum = N/2+1)")
		ignoreCase = fs.Bool("i", false, "ignore case")
		invert     = fs.Bool("v", false, "select non-matching lines")
		regexp     = fs.Bool("E", false, "interpret pattern as regexp")
		count      = fs.Bool("c", false, "print only the match count")
		lineNo     = fs.Bool("n", false, "prefix each match with its line number")
	)

	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: qgrep search <pattern> <file> --workers <addr1,addr2,...> [flags]\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	const wantPositional = 2
	if fs.NArg() != wantPositional || *workers == "" {
		fs.Usage()

		return exitUsage
	}

	addrs := strings.Split(*workers, ",")

	clients, closeAll, err := dialWorkers(addrs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "qgrep: %v\n", err)

		return 1
	}

	defer closeAll()

	co, err := coordinator.New(coordinator.NewRoundRobinPool(clients), newLogger())
	if err != nil {
		fmt.Fprintf(os.Stderr, "qgrep: %v\n", err)

		return 1
	}

	code, err := co.Run(ctx, os.Stdout, coordinator.Options{
		Pattern:    fs.Arg(0),
		File:       fs.Arg(1),
		Chunks:     *chunks,
		Replicas:   *replicas,
		IgnoreCase: *ignoreCase,
		Invert:     *invert,
		Regexp:     *regexp,
		Count:      *count,
		LineNo:     *lineNo,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return exitUsage
		}

		fmt.Fprintf(os.Stderr, "qgrep: %v\n", err)

		return 1
	}

	return code
}

// dialWorkers opens a gRPC client per address and returns a cleanup func.
func dialWorkers(addrs []string) ([]transport.Client, func(), error) {
	clients := make([]transport.Client, 0, len(addrs))
	closers := make([]*transport.GRPCClient, 0, len(addrs))

	for _, addr := range addrs {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			continue
		}

		cli, err := transport.Dial(addr)
		if err != nil {
			for _, c := range closers {
				_ = c.Close()
			}

			return nil, nil, fmt.Errorf("dial %q: %w", addr, err)
		}

		clients = append(clients, cli)
		closers = append(closers, cli)
	}

	closeAll := func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}

	return clients, closeAll, nil
}

// runServe parses the `serve` subcommand flags and runs the worker server.
func runServe(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:7070", "address to listen on")

	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: qgrep serve --listen <addr>\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	log := newLogger()
	if err := worker.Serve(ctx, *listen, log); err != nil {
		fmt.Fprintf(os.Stderr, "qgrep: %v\n", err)

		return 1
	}

	return 0
}

// newLogger returns a stderr slog logger. QGREP_DEBUG=1 raises the level to
// Debug so per-chunk activity is visible during demos.
func newLogger() *slog.Logger {
	level := slog.LevelInfo
	if os.Getenv("QGREP_DEBUG") == "1" {
		level = slog.LevelDebug
	}

	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

// runLocal parses the `local` subcommand flags and dispatches to local.Run.
func runLocal(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("local", flag.ContinueOnError)

	var (
		ignoreCase = fs.Bool("i", false, "ignore case")
		invert     = fs.Bool("v", false, "select non-matching lines")
		regexp     = fs.Bool("E", false, "interpret pattern as regexp")
		count      = fs.Bool("c", false, "print only the match count")
		lineNo     = fs.Bool("n", false, "prefix each match with its line number")
		chunks     = fs.Int("chunks", 0, "number of chunks (0 = NumCPU)")
	)

	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: qgrep local <pattern> <file> [flags]\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	const wantPositional = 2
	if fs.NArg() != wantPositional {
		fs.Usage()

		return exitUsage
	}

	code, err := local.Run(ctx, os.Stdout, local.Options{
		Pattern:    fs.Arg(0),
		File:       fs.Arg(1),
		Chunks:     *chunks,
		IgnoreCase: *ignoreCase,
		Invert:     *invert,
		Regexp:     *regexp,
		Count:      *count,
		LineNo:     *lineNo,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return exitUsage
		}

		fmt.Fprintf(os.Stderr, "qgrep: %v\n", err)

		return exitUsage
	}

	return code
}
