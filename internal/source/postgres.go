package source

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
	"github.com/Shikumi-labs/sl-hikae/internal/staging"
)

// CapturePostgres creates an uncompressed custom-format database dump and a globals dump.
func CapturePostgres(ctx context.Context, src config.Source, runner *kopia.Runner, stateDir string) (captureErr error) {
	defer func() {
		if err := runHook(ctx, src.After); err != nil {
			if captureErr == nil {
				captureErr = errors.New("after hook failed")
			} else {
				captureErr = fmt.Errorf("%v; after hook failed", captureErr)
			}
		}
	}()
	if err := runHook(ctx, src.Before); err != nil {
		return errors.New("before hook failed")
	}
	connectionURL, err := sourceURL(src.URLFile, src.URLEnv)
	if err != nil {
		return err
	}
	connectionEnv, err := postgresEnvironment(connectionURL)
	if err != nil {
		return err
	}
	run, err := staging.NewNamed(stateDir, src.Name)
	if err != nil {
		return err
	}
	defer func() {
		if err := run.Close(); err != nil {
			if captureErr == nil {
				captureErr = err
			} else {
				captureErr = fmt.Errorf("%v; staged data cleanup failed", captureErr)
			}
		}
	}()
	dumpPath := filepath.Join(run.Path, src.Name+".dump")
	globalsPath := filepath.Join(run.Path, src.Name+".globals.sql")
	if err := runDatabaseCommand(ctx, "pg_dump", connectionEnv, "--format=custom", "--compress=0", "--no-password", "--file="+dumpPath); err != nil {
		return fmt.Errorf("pg_dump failed for source %q", src.Name)
	}
	if err := runDatabaseCommand(ctx, "pg_dumpall", connectionEnv, "--globals-only", "--no-password", "--file="+globalsPath); err != nil {
		return fmt.Errorf("pg_dumpall failed for source %q", src.Name)
	}
	if _, err := runner.Run(ctx, "snapshot", "create", "--fail-fast", "--json", "--description="+src.Name, run.Path); err != nil {
		return fmt.Errorf("Postgres snapshot failed for source %q: %w", src.Name, err)
	}
	return nil
}

func sourceURL(file, env string) (string, error) {
	if file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return "", errors.New("cannot read Postgres URL file")
		}
		value := strings.TrimSpace(string(data))
		if value == "" {
			return "", errors.New("Postgres URL file is empty")
		}
		return value, nil
	}
	if env != "" {
		value, ok := os.LookupEnv(env)
		if !ok || value == "" {
			return "", errors.New("Postgres URL environment variable is empty or unset")
		}
		return value, nil
	}
	return "", errors.New("Postgres URL reference is missing")
}

func postgresEnvironment(raw string) ([]string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.Hostname() == "" || parsed.User == nil {
		return nil, errors.New("Postgres URL is invalid")
	}
	database := strings.TrimPrefix(parsed.EscapedPath(), "/")
	if database == "" || parsed.Fragment != "" {
		return nil, errors.New("Postgres URL must include a database name")
	}
	database, err = url.PathUnescape(database)
	if err != nil || database == "" {
		return nil, errors.New("Postgres URL database name is invalid")
	}
	values := url.Values{}
	for key, value := range parsed.Query() {
		switch key {
		case "sslmode", "application_name", "connect_timeout", "target_session_attrs":
			values[key] = value
		default:
			return nil, fmt.Errorf("Postgres URL option %q is not supported", key)
		}
	}
	env := []string{"PGHOST=" + parsed.Hostname(), "PGDATABASE=" + database, "PGUSER=" + parsed.User.Username()}
	if port := parsed.Port(); port != "" {
		env = append(env, "PGPORT="+port)
	}
	if password, ok := parsed.User.Password(); ok {
		env = append(env, "PGPASSWORD="+password)
	}
	for key, entries := range values {
		if len(entries) > 0 {
			name := map[string]string{"sslmode": "PGSSLMODE", "application_name": "PGAPPNAME", "connect_timeout": "PGCONNECT_TIMEOUT", "target_session_attrs": "PGTARGETSESSIONATTRS"}[key]
			env = append(env, name+"="+entries[0])
		}
	}
	return env, nil
}

func runDatabaseCommand(ctx context.Context, executable string, env []string, args ...string) error {
	path, err := exec.LookPath(executable)
	if err != nil {
		return errors.New("Postgres client tools are not installed")
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = mergeEnvironment(os.Environ(), env)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		return errors.New("Postgres client command failed")
	}
	return nil
}

func mergeEnvironment(base, extra []string) []string {
	values := make(map[string]string, len(base)+len(extra))
	for _, entry := range base {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			if strings.HasPrefix(key, "PG") {
				continue
			}
			values[key] = value
		}
	}
	for _, entry := range extra {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[key] = value
		}
	}
	merged := make([]string, 0, len(values))
	for key, value := range values {
		merged = append(merged, key+"="+value)
	}
	return merged
}
