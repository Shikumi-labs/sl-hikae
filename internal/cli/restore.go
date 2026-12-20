package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Shikumi-labs/sl-hikae/internal/app"
	"github.com/Shikumi-labs/sl-hikae/internal/config"
)

func restoreCommand(args []string, stdout, stderr io.Writer) int {
	configPath, stateDir, target, snapshotID, passwordFile := "hikae.yaml", "", "", "", ""
	sourceName := ""
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--config" || args[i] == "-c":
			if i+1 >= len(args) {
				return usageError(stderr, "hikae restore: --config requires a file path")
			}
			i++
			configPath = args[i]
		case strings.HasPrefix(args[i], "--config="):
			configPath = strings.TrimPrefix(args[i], "--config=")
		case args[i] == "--state-dir":
			if i+1 >= len(args) {
				return usageError(stderr, "hikae restore: --state-dir requires a directory")
			}
			i++
			stateDir = args[i]
		case args[i] == "--to":
			if i+1 >= len(args) {
				return usageError(stderr, "hikae restore: --to requires an empty directory")
			}
			i++
			target = args[i]
		case strings.HasPrefix(args[i], "--to="):
			target = strings.TrimPrefix(args[i], "--to=")
		case args[i] == "--snapshot":
			if i+1 >= len(args) {
				return usageError(stderr, "hikae restore: --snapshot requires an ID")
			}
			i++
			snapshotID = args[i]
		case args[i] == "--password-file":
			if i+1 >= len(args) {
				return usageError(stderr, "hikae restore: --password-file requires a path")
			}
			i++
			passwordFile = args[i]
		case strings.HasPrefix(args[i], "-"):
			return usageError(stderr, fmt.Sprintf("hikae restore: unknown flag %q", args[i]))
		default:
			if sourceName != "" {
				return usageError(stderr, "hikae restore: exactly one source name is required")
			}
			sourceName = args[i]
		}
	}
	if sourceName == "" || target == "" {
		return usageError(stderr, "Usage: hikae restore <source> --to <empty-directory> [--snapshot ID] [--password-file FILE]")
	}
	if stateDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "hikae restore: cannot find state directory")
			return 1
		}
		stateDir = filepath.Join(base, "hikae")
	}
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae restore: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Restore(ctx, cfg, stateDir, sourceName, target, snapshotID, passwordFile); err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae restore: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "restored source %s to %s\n", sourceName, target)
	return 0
}

func usageError(stderr io.Writer, message string) int {
	_, _ = fmt.Fprintln(stderr, message)
	return 2
}
