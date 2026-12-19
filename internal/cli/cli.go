package cli

import (
	"fmt"
	"io"
)

const usage = `Usage: hikae <command> [flags]

Commands:
  init      Create a Kopia repository and recovery kit
  check     Validate the configuration without changing anything
  run       Back up all sources and run due restore tests
  daemon    Run backups and restore tests on the configured schedule
  status    Show backup and restore health
  verify    Restore and verify the latest snapshots
  restore   Restore a source into an empty directory
  version   Print the Hikae version
`

// Run dispatches the command line and returns a process exit code.
func Run(args []string, stdout, stderr io.Writer, version string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, _ = io.WriteString(stdout, usage)
		return 0
	}

	if args[0] == "version" || args[0] == "--version" {
		_, _ = fmt.Fprintf(stdout, "hikae %s\n", version)
		return 0
	}

	switch args[0] {
	case "init", "check", "run", "daemon", "status", "verify", "restore":
		_, _ = fmt.Fprintf(stderr, "hikae %s: not implemented yet\n", args[0])
		return 2
	default:
		_, _ = fmt.Fprintf(stderr, "hikae: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}
