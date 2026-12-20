package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/health"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
	"github.com/Shikumi-labs/sl-hikae/internal/repository"
	"github.com/Shikumi-labs/sl-hikae/internal/runlock"
	"github.com/Shikumi-labs/sl-hikae/internal/source"
	"github.com/Shikumi-labs/sl-hikae/internal/staging"
	"github.com/Shikumi-labs/sl-hikae/internal/verification"
)

type Result struct {
	Sources map[string]error
}

func cleanInterruptedRestores(stateDir string) error {
	entries, err := os.ReadDir(stateDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return errors.New("cannot inspect Hikae state directory")
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "hikae-restore-") || strings.HasPrefix(name, "hikae-empty-cache-") || strings.HasPrefix(name, "verify-postgres-") || strings.HasPrefix(name, "verify-cache-") {
			if err := staging.RemoveAll(filepath.Join(stateDir, name)); err != nil {
				return errors.New("cannot remove interrupted restore data")
			}
		}
	}
	return nil
}

func Run(ctx context.Context, cfg config.Config, stateDir string, stdout, stderr io.Writer) (result Result, runErr error) {
	if err := cfg.RejectSharedScratchServers(); err != nil {
		return Result{}, err
	}
	release, err := runlock.Acquire(stateDir)
	if err != nil {
		return Result{}, err
	}
	defer release()
	cleanupErr := cleanInterruptedRestores(stateDir)
	if cleanupErr != nil {
		_, _ = fmt.Fprintf(stderr, "hikae: %s\n", cleanupErr)
	}
	if err := repository.RequireRecoveryConfirmed(stateDir); err != nil {
		return Result{}, err
	}
	statePath := filepath.Join(stateDir, "health.json")
	state, err := health.Load(statePath)
	if err != nil {
		return Result{}, err
	}
	runner, err := repository.OpenRunner(ctx, cfg, stateDir)
	if err != nil {
		failure := fmt.Errorf("cannot open backup repository: %w", err)
		results := Result{Sources: make(map[string]error, len(cfg.Sources))}
		for _, src := range cfg.Sources {
			stored := state.Sources[src.Name]
			stored.BackupErr = safeReason(failure.Error())
			state.Sources[src.Name] = stored
			results.Sources[src.Name] = failure
			if notifyErr := notify(ctx, cfg.Notify, health.Record{At: time.Now().UTC(), Source: src.Name, Result: "failing", Reason: stored.BackupErr}); notifyErr != nil {
				_, _ = fmt.Fprintf(stderr, "hikae: failure notification failed: %s\n", notifyErr)
			}
		}
		if saveErr := state.Save(statePath); saveErr != nil {
			return results, errors.Join(failure, saveErr)
		}
		return results, failure
	}
	previous := health.Evaluate(cfg, state, time.Now())
	results := source.CaptureFiles(ctx, cfg.Sources, runner, stdout, stderr)
	backupsSucceeded := true
	for _, src := range cfg.Sources {
		var captureErr error
		switch src.Type {
		case "file", "directory", "volume":
			captureErr = results[src.Name]
		case "sqlite":
			captureErr = source.CaptureSQLite(ctx, src, runner, stateDir)
		case "postgres":
			captureErr = source.CapturePostgres(ctx, src, runner, stateDir)
		default:
			captureErr = errors.New("unsupported source type")
		}
		stored := state.Sources[src.Name]
		if captureErr != nil {
			backupsSucceeded = false
			stored.BackupErr = safeReason(captureErr.Error())
			results[src.Name] = captureErr
			_, _ = fmt.Fprintf(stderr, "source %s: backup failed: %s\n", src.Name, stored.BackupErr)
		} else {
			stored.LastBackup = time.Now().UTC()
			stored.BackupErr = ""
			_, _ = fmt.Fprintf(stdout, "source %s: backup complete\n", src.Name)
		}
		state.Sources[src.Name] = stored
	}
	for _, src := range cfg.Sources {
		if results[src.Name] != nil {
			continue
		}
		stored := state.Sources[src.Name]
		if stored.VerifyErr == "" && !stored.LastVerify.IsZero() && time.Since(stored.LastVerify) < duration(cfg.Schedule.Verify) {
			continue
		}
		snapshot, checks, unverified, verifyErr := verifySource(ctx, src, runner, stateDir)
		record := health.Record{At: time.Now().UTC(), Source: src.Name, Snapshot: snapshot, Checks: checks}
		if verifyErr != nil && unverified {
			record.Result = "unverified"
			record.Reason = verifyErr.Error()
			stored.LastVerify = time.Time{}
			stored.VerifyErr = ""
			results[src.Name] = verifyErr
		} else if verifyErr != nil {
			record.Result = "failing"
			record.Reason = safeReason(verifyErr.Error())
			stored.VerifyErr = record.Reason
			results[src.Name] = verifyErr
			_, _ = fmt.Fprintf(stderr, "source %s: restore test failed: %s\n", src.Name, record.Reason)
		} else {
			record.Result = "healthy"
			stored.LastVerify = record.At
			stored.VerifyErr = ""
			_, _ = fmt.Fprintf(stdout, "source %s: restore test passed\n", src.Name)
		}
		state.History = append(state.History, record)
		state.Sources[src.Name] = stored
		if err := notify(ctx, cfg.Notify, record); err != nil {
			_, _ = fmt.Fprintf(stderr, "hikae: restore notification failed: %s\n", err)
		}
	}
	if err := state.Save(statePath); err != nil {
		return Result{Sources: results}, err
	}
	if len(state.History) > 0 {
		if _, err := runner.Run(ctx, "snapshot", "create", "--fail-fast", "--json", "--description=hikae-restore-history", statePath); err != nil {
			_, _ = fmt.Fprintf(stderr, "hikae: could not store restore history in repository: %s\n", err)
		}
	}
	current := health.Evaluate(cfg, state, time.Now())
	for _, item := range current.Sources {
		var old string
		for _, before := range previous.Sources {
			if before.Name == item.Name {
				old = before.Status
				break
			}
		}
		if item.Status != old && (item.Status == "failing" || item.Status == "stale" || (item.Status == "healthy" && (old == "failing" || old == "stale"))) {
			if err := notify(ctx, cfg.Notify, health.Record{At: time.Now().UTC(), Source: item.Name, Result: item.Status, Reason: item.Reason}); err != nil {
				_, _ = fmt.Fprintf(stderr, "hikae: status notification failed: %s\n", err)
			}
		}
	}
	if backupsSucceeded {
		if ping(ctx, cfg.Notify) != nil {
			_, _ = fmt.Fprintln(stderr, "hikae: ping notification failed")
		}
	}
	runErr = cleanupErr
	if len(results) > 0 {
		for _, err := range results {
			if err != nil {
				runErr = errors.Join(runErr, err)
			}
		}
	}
	return Result{Sources: results}, runErr
}

// Verify performs an on-demand restore test for every configured source.
func Verify(ctx context.Context, cfg config.Config, stateDir string, stdout, stderr io.Writer) error {
	if err := cfg.ValidateScratchServers(); err != nil {
		return err
	}
	release, err := runlock.Acquire(stateDir)
	if err != nil {
		return err
	}
	defer release()
	cleanupErr := cleanInterruptedRestores(stateDir)
	if cleanupErr != nil {
		_, _ = fmt.Fprintf(stderr, "hikae: %s\n", cleanupErr)
	}
	if err := repository.RequireRecoveryConfirmed(stateDir); err != nil {
		return err
	}
	runner, err := repository.OpenRunner(ctx, cfg, stateDir)
	if err != nil {
		return fmt.Errorf("cannot open backup repository: %w", err)
	}
	statePath := filepath.Join(stateDir, "health.json")
	state, err := health.Load(statePath)
	if err != nil {
		return err
	}
	anyUnverified := false
	anyFailed := false
	for _, src := range cfg.Sources {
		record := health.Record{At: time.Now().UTC(), Source: src.Name}
		var unverified bool
		var verifyErr error
		record.Snapshot, record.Checks, unverified, verifyErr = verifySource(ctx, src, runner, stateDir)
		stored := state.Sources[src.Name]
		if verifyErr != nil {
			record.Result = "failing"
			record.Reason = safeReason(verifyErr.Error())
			if unverified {
				record.Result = "unverified"
				stored.LastVerify = time.Time{}
				stored.VerifyErr = ""
				anyUnverified = true
			} else {
				anyFailed = true
				stored.VerifyErr = record.Reason
			}
			_, _ = fmt.Fprintf(stderr, "source %s: restore test failed: %s\n", src.Name, record.Reason)
		} else {
			record.Result = "healthy"
			stored.LastVerify = record.At
			stored.VerifyErr = ""
			_, _ = fmt.Fprintf(stdout, "source %s: restore test passed\n", src.Name)
		}
		state.Sources[src.Name] = stored
		state.History = append(state.History, record)
		if err := notify(ctx, cfg.Notify, record); err != nil {
			_, _ = fmt.Fprintf(stderr, "hikae: restore notification failed: %s\n", err)
		}
	}
	if err := state.Save(statePath); err != nil {
		return err
	}
	if len(state.History) > 0 {
		if _, err := runner.Run(ctx, "snapshot", "create", "--fail-fast", "--json", "--description=hikae-restore-history", statePath); err != nil {
			_, _ = fmt.Fprintf(stderr, "hikae: could not store restore history in repository: %s\n", err)
		}
	}
	if anyFailed {
		return errors.New("one or more restore tests failed")
	}
	if anyUnverified {
		return errors.New("one or more restore tests could not run")
	}
	return cleanupErr
}

func verifySource(ctx context.Context, src config.Source, runner *kopia.Runner, stateDir string) (snapshot string, checks []string, unverified bool, err error) {
	if src.Type == "postgres" {
		if src.Verify == nil || (src.Verify.ScratchURLFile == "" && src.Verify.ScratchURLEnv == "") {
			return "", []string{}, true, errors.New("Postgres restore test is unverified: no scratch server is configured")
		}
		if !src.ScratchAvailable() {
			return "", []string{}, true, errors.New("Postgres restore test is unverified: the scratch server URL is unavailable")
		}
		proof, verifyErr := source.VerifyPostgresWithProof(ctx, src, runner, stateDir)
		return proof.Snapshot, proof.Checks, false, verifyErr
	}
	proof, verifyErr := verification.RestoreLatest(ctx, runner, src, stateDir)
	return proof.Snapshot, proof.Checks, false, verifyErr
}

func allBackupsSucceeded(results map[string]error) bool {
	for _, err := range results {
		if err != nil {
			return false
		}
	}
	return true
}

func duration(value string) time.Duration {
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
	d, _ := time.ParseDuration(value)
	return d
}

func safeReason(reason string) string {
	return strings.ReplaceAll(strings.TrimSpace(reason), "\n", " ")
}

func notify(ctx context.Context, cfg config.Notify, record health.Record) error {
	endpoint, err := resolve(cfg.WebhookURLFile, cfg.WebhookURLEnv)
	if err != nil || endpoint == "" {
		return err
	}
	payload, _ := json.Marshal(record)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(payload)))
	if err != nil {
		return errors.New("invalid webhook URL")
	}
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("webhook request failed")
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("webhook returned an unsuccessful status")
	}
	return nil
}

func ping(ctx context.Context, cfg config.Notify) error {
	endpoint, err := resolve(cfg.PingURLFile, cfg.PingURLEnv)
	if err != nil || endpoint == "" {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return errors.New("invalid ping URL")
	}
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return errors.New("ping request failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("ping returned an unsuccessful status")
	}
	return nil
}

func resolve(file, env string) (string, error) {
	if file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return "", errors.New("cannot read notification URL")
		}
		return strings.TrimSpace(string(data)), nil
	}
	if env != "" {
		value, ok := os.LookupEnv(env)
		if !ok {
			return "", errors.New("notification URL environment variable is unset")
		}
		return value, nil
	}
	return "", nil
}
