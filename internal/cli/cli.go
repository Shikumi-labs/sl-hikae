package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/engine"
	"github.com/Shikumi-labs/sl-hikae/internal/health"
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
  restore   Restore a source into an empty directory (--to DIR)
  version   Print the Hikae version
`

// Run dispatches the command line and returns a process exit code.
func Run(args []string, stdout, stderr io.Writer, version string) int {
	if err := checkRuntimeUID(os.Getenv("HIKAE_REQUIRED_UID"), os.Geteuid()); err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae: %v\n", err)
		return 1
	}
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
	case "status":
		return status(args[1:], stdout, stderr)
	case "run":
		return runCommand(args[1:], stdout, stderr, false)
	case "daemon":
		return runCommand(args[1:], stdout, stderr, true)
	case "verify":
		return verifyCommand(args[1:], stdout, stderr)
	case "restore":
		return restoreCommand(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "hikae: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func checkRuntimeUID(required string, effectiveUID int) error {
	if required == "" {
		return nil
	}
	want, err := strconv.Atoi(required)
	if err != nil || want < 0 {
		return errors.New("HIKAE_REQUIRED_UID is invalid")
	}
	if effectiveUID != want {
		return fmt.Errorf("run this command as UID %d", want)
	}
	return nil
}

func verifyCommand(args []string, stdout, stderr io.Writer) int {
	configPath, stateDir := "hikae.yaml", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--config", "-c":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				_, _ = fmt.Fprintln(stderr, "hikae verify: --config requires a file path")
				return 2
			}
			i++
			configPath = args[i]
		case "--state-dir":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				_, _ = fmt.Fprintln(stderr, "hikae verify: --state-dir requires a directory")
				return 2
			}
			i++
			stateDir = args[i]
		default:
			_, _ = fmt.Fprintf(stderr, "hikae verify: unknown flag %q\n", args[i])
			return 2
		}
	}
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae verify: %v\n", err)
		return 1
	}
	if stateDir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "hikae verify: cannot find a private state directory")
			return 1
		}
		stateDir = filepath.Join(configDir, "hikae")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := engine.Verify(ctx, cfg, stateDir, stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae verify: %v\n", err)
		return 1
	}
	return 0
}

func runCommand(args []string, stdout, stderr io.Writer, daemon bool) int {
	configPath, stateDir := "hikae.yaml", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--config", "-c":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				_, _ = fmt.Fprintln(stderr, "hikae run: --config requires a file path")
				return 2
			}
			i++
			configPath = args[i]
		case "--state-dir":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				_, _ = fmt.Fprintln(stderr, "hikae run: --state-dir requires a directory")
				return 2
			}
			i++
			stateDir = args[i]
		default:
			_, _ = fmt.Fprintf(stderr, "hikae run: unknown flag %q\n", args[i])
			return 2
		}
	}
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae run: %v\n", err)
		return 1
	}
	if stateDir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "hikae run: cannot find a private state directory")
			return 1
		}
		stateDir = filepath.Join(configDir, "hikae")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	doRun := func() error {
		_, err := engine.Run(ctx, cfg, stateDir, stdout, stderr)
		return err
	}
	if !daemon {
		if err := doRun(); err != nil {
			_, _ = fmt.Fprintf(stderr, "hikae run: %v\n", err)
			return 1
		}
		return 0
	}
	if err := doRun(); err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae daemon: %v\n", err)
	}
	ticker := time.NewTicker(scheduleDuration(cfg.Schedule.Backup))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return 0
		case <-ticker.C:
			if err := doRun(); err != nil {
				_, _ = fmt.Fprintf(stderr, "hikae daemon: %v\n", err)
			}
		}
	}
}

func scheduleDuration(value string) time.Duration {
	switch value {
	case "daily":
		return 24 * time.Hour
	case "weekly":
		return 7 * 24 * time.Hour
	case "monthly":
		return 30 * 24 * time.Hour
	}
	if strings.HasSuffix(value, "d") {
		d, _ := time.ParseDuration(strings.TrimSuffix(value, "d") + "h")
		return d * 24
	}
	if strings.HasSuffix(value, "w") {
		d, _ := time.ParseDuration(strings.TrimSuffix(value, "w") + "h")
		return d * 7 * 24
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return time.Minute
	}
	return d
}

func status(args []string, stdout, stderr io.Writer) int {
	configPath := "hikae.yaml"
	stateDir := ""
	jsonOutput, history := false, false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--json":
			jsonOutput = true
		case args[i] == "--history":
			history = true
		case args[i] == "--config" || args[i] == "-c":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				_, _ = fmt.Fprintln(stderr, "hikae status: --config requires a file path")
				return 2
			}
			i++
			configPath = args[i]
		case args[i] == "--state-dir":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				_, _ = fmt.Fprintln(stderr, "hikae status: --state-dir requires a directory")
				return 2
			}
			i++
			stateDir = args[i]
		default:
			_, _ = fmt.Fprintf(stderr, "hikae status: unknown flag %q\n", args[i])
			return 2
		}
	}
	cfg, err := config.LoadFile(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae status: %v\n", err)
		return 1
	}
	if stateDir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "hikae status: cannot find a private state directory")
			return 1
		}
		stateDir = filepath.Join(configDir, "hikae")
	}
	state, err := health.Load(filepath.Join(stateDir, "health.json"))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hikae status: %v\n", err)
		return 1
	}
	if history {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(state.History); err != nil {
			_, _ = fmt.Fprintln(stderr, "hikae status: cannot encode history")
			return 1
		}
		return 0
	}
	report := health.Evaluate(cfg, state, time.Now())
	if jsonOutput {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(report); err != nil {
			_, _ = fmt.Fprintln(stderr, "hikae status: cannot encode status")
			return 1
		}
	} else {
		_, _ = fmt.Fprintf(stdout, "overall: %s\n", report.Status)
		for _, source := range report.Sources {
			if source.Reason == "" {
				_, _ = fmt.Fprintf(stdout, "%s: %s\n", source.Name, source.Status)
			} else {
				_, _ = fmt.Fprintf(stdout, "%s: %s (%s)\n", source.Name, source.Status, source.Reason)
			}
		}
	}
	if report.Status != "healthy" {
		return 1
	}
	return 0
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
