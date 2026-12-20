package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/repository"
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
	case "check":
		return check(args[1:], stdout, stderr)
	case "init":
		return initRepository(args[1:], os.Stdin, stdout, stderr)
	case "run", "daemon", "status", "verify", "restore":
		_, _ = fmt.Fprintf(stderr, "hikae %s: not implemented yet\n", args[0])
		return 2
	default:
		_, _ = fmt.Fprintf(stderr, "hikae: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func initRepository(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	configPath := "hikae.yaml"
	stateDir := ""
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--config" || args[i] == "-c":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				_, _ = fmt.Fprintln(stderr, "hikae init: --config requires a file path")
				return 2
			}
			i++
			configPath = args[i]
		case strings.HasPrefix(args[i], "--config="):
			configPath = strings.TrimPrefix(args[i], "--config=")
			if configPath == "" {
				_, _ = fmt.Fprintln(stderr, "hikae init: --config requires a file path")
				return 2
			}
		case args[i] == "--state-dir":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				_, _ = fmt.Fprintln(stderr, "hikae init: --state-dir requires a directory")
				return 2
			}
			i++
			stateDir = args[i]
		default:
			_, _ = fmt.Fprintf(stderr, "hikae init: unknown flag %q\n", args[i])
			return 2
		}
	}
	if stateDir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "hikae init: cannot find a private state directory")
			return 1
		}
		stateDir = filepath.Join(configDir, "hikae")
	}
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae init: %v\n", err)
		return 1
	}
	if err := repository.Initialize(context.Background(), cfg, stateDir, stdin, stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae init: %v\n", err)
		return 1
	}
	return 0
}

func check(args []string, stdout, stderr io.Writer) int {
	configPath := "hikae.yaml"
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--config" || args[i] == "-c":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				_, _ = fmt.Fprintln(stderr, "hikae check: --config requires a file path")
				return 2
			}
			i++
			configPath = args[i]
		case strings.HasPrefix(args[i], "--config="):
			configPath = strings.TrimPrefix(args[i], "--config=")
			if configPath == "" {
				_, _ = fmt.Fprintln(stderr, "hikae check: --config requires a file path")
				return 2
			}
		default:
			_, _ = fmt.Fprintf(stderr, "hikae check: unknown flag %q\n", args[i])
			return 2
		}
	}

	cfg, err := config.LoadFile(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae check: %v\n", err)
		return 1
	}
	if err := cfg.ValidateScratchServers(); err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae check: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "configuration valid: %d source(s)\n", len(cfg.Sources))
	return 0
}
