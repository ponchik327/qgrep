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
	"fmt"
	"os"
)

// exitUsage is the conventional shell exit code for CLI usage errors.
const exitUsage = 2

// minArgs is the minimum number of os.Args entries (program name + subcommand).
const minArgs = 2

const usage = `qgrep — distributed grep with quorum

usage:
  qgrep serve  --listen <addr>
  qgrep search <pattern> <file> --workers <addr1,addr2,...> [flags]
  qgrep local  <pattern> <file> [flags]

run 'qgrep <subcommand> -h' for subcommand flags.
`

func main() {
	if len(os.Args) < minArgs {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitUsage)
	}

	switch os.Args[1] {
	case "serve":
		fmt.Fprintln(os.Stderr, "qgrep: 'serve' not implemented yet")
		os.Exit(1)
	case "search":
		fmt.Fprintln(os.Stderr, "qgrep: 'search' not implemented yet")
		os.Exit(1)
	case "local":
		fmt.Fprintln(os.Stderr, "qgrep: 'local' not implemented yet")
		os.Exit(1)
	case "-h", "--help", "help":
		fmt.Fprint(os.Stdout, usage)
	default:
		fmt.Fprintf(os.Stderr, "qgrep: unknown subcommand %q\n\n%s", os.Args[1], usage)
		os.Exit(exitUsage)
	}
}
