package source

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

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

// VerifyPostgres restores the latest dump into a disposable database on the
// configured scratch server. Global role dumps are retained in Kopia but never
// loaded into the scratch server.
func VerifyPostgres(ctx context.Context, src config.Source, runner *kopia.Runner, stateDir string) error {
	_, err := VerifyPostgresWithProof(ctx, src, runner, stateDir)
	return err
}

type PostgresProof struct {
	Snapshot string
	Checks   []string
}

// VerifyPostgresWithProof reports only the restore steps that completed.
func VerifyPostgresWithProof(ctx context.Context, src config.Source, runner *kopia.Runner, stateDir string) (PostgresProof, error) {
	proof := PostgresProof{Checks: []string{}}
	err := verifyPostgres(ctx, src, runner, stateDir, &proof)
	return proof, err
}

func verifyPostgres(ctx context.Context, src config.Source, runner *kopia.Runner, stateDir string, proof *PostgresProof) (verifyErr error) {
	if src.Verify == nil {
		return errors.New("Postgres source has no scratch server configuration")
	}
	sourceURLValue, err := sourceURL(src.URLFile, src.URLEnv)
	if err != nil {
		return err
	}
	scratchURL, err := sourceURL(src.Verify.ScratchURLFile, src.Verify.ScratchURLEnv)
	if err != nil {
		return errors.New("scratch Postgres URL is unavailable")
	}
	if samePostgresServer(sourceURLValue, scratchURL) {
		return errors.New("scratch Postgres server must differ from the source server")
	}
	scratchEnv, err := postgresEnvironment(scratchURL)
	if err != nil {
		return errors.New("scratch Postgres URL is invalid")
	}
	list, err := runner.Run(ctx, "snapshot", "list", "--json")
	if err != nil {
		return fmt.Errorf("cannot list Postgres snapshots: %w", err)
	}
	var snapshots []struct {
		ID          string `json:"id"`
		Description string `json:"description"`
		StartTime   string `json:"startTime"`
	}
	if err := json.Unmarshal([]byte(list), &snapshots); err != nil {
		return errors.New("Kopia returned invalid Postgres snapshot metadata")
	}
	var snapshotID, startTime string
	for _, snapshot := range snapshots {
		if snapshot.Description == src.Name && snapshot.StartTime > startTime {
			snapshotID, startTime = snapshot.ID, snapshot.StartTime
		}
	}
	if snapshotID == "" {
		return fmt.Errorf("no Postgres snapshot exists for source %q", src.Name)
	}
	proof.Snapshot = snapshotID
	root, err := os.MkdirTemp(stateDir, "verify-postgres-")
	if err != nil {
		return errors.New("cannot create private Postgres restore directory")
	}
	if err := os.Chmod(root, 0o700); err != nil {
		_ = os.RemoveAll(root)
		return errors.New("cannot secure Postgres restore directory")
	}
	defer func() {
		if err := os.RemoveAll(root); err != nil && verifyErr == nil {
			verifyErr = errors.New("cannot remove temporary Postgres restore directory")
		}
	}()
	cache, err := os.MkdirTemp(stateDir, "verify-cache-")
	if err != nil {
		return errors.New("cannot create empty Kopia cache")
	}
	defer func() { _ = os.RemoveAll(cache) }()
	oldCache := runner.CacheDir
	runner.CacheDir = cache
	defer func() { runner.CacheDir = oldCache }()
	if _, err := runner.Run(ctx, "snapshot", "restore", snapshotID, root); err != nil {
		return fmt.Errorf("Postgres snapshot restore failed for source %q: %w", src.Name, err)
	}
	proof.Checks = append(proof.Checks, "restore-from-empty-cache")
	dumpPath := filepath.Join(root, src.Name+".dump")
	if info, err := os.Stat(dumpPath); err != nil || !info.Mode().IsRegular() {
		return errors.New("restored Postgres snapshot does not contain its database dump")
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return errors.New("cannot name temporary Postgres database")
	}
	database := "hikae_verify_" + hex.EncodeToString(random[:])
	if err := runDatabaseCommand(ctx, "createdb", scratchEnv, "--no-password", database); err != nil {
		return errors.New("cannot create temporary Postgres database on scratch server")
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := runDatabaseCommand(cleanupCtx, "dropdb", scratchEnv, "--no-password", "--if-exists", database); err != nil && verifyErr == nil {
			verifyErr = errors.New("cannot remove temporary Postgres database")
		}
	}()
	restoreEnv := replacePGDatabase(scratchEnv, database)
	if err := runDatabaseCommand(ctx, "pg_restore", restoreEnv, "--no-password", "--exit-on-error", "--no-owner", "--no-privileges", "--dbname="+database, dumpPath); err != nil {
		return errors.New("Postgres restore failed on scratch server")
	}
	proof.Checks = append(proof.Checks, "pg-restore")
	for _, query := range src.Verify.Queries {
		output, err := runDatabaseOutputCommand(ctx, "psql", restoreEnv, "--no-password", "--tuples-only", "--no-align", "--command="+query.SQL)
		if err != nil {
			return fmt.Errorf("Postgres verification query %q failed", query.Name)
		}
		rows := 0
		for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
			if strings.TrimSpace(line) != "" {
				rows++
			}
		}
		if rows < query.MinRows {
			return fmt.Errorf("Postgres verification query %q returned %d rows; requires %d", query.Name, rows, query.MinRows)
		}
		proof.Checks = append(proof.Checks, "query:"+query.Name)
	}
	return nil
}

// LatestPostgresSnapshot returns the latest snapshot identifier for a source.
func LatestPostgresSnapshot(ctx context.Context, runner *kopia.Runner, name string) (string, error) {
	output, err := runner.Run(ctx, "snapshot", "list", "--json")
	if err != nil {
		return "", err
	}
	var snapshots []struct {
		ID          string `json:"id"`
		Description string `json:"description"`
		StartTime   string `json:"startTime"`
	}
	if err := json.Unmarshal([]byte(output), &snapshots); err != nil {
		return "", errors.New("Kopia returned invalid Postgres snapshot metadata")
	}
	var id, start string
	for _, item := range snapshots {
		if item.Description == name && item.StartTime > start {
			id, start = item.ID, item.StartTime
		}
	}
	if id == "" {
		return "", errors.New("Postgres snapshot was not found")
	}
	return id, nil
}

func samePostgresServer(source, scratch string) bool {
	a, errA := url.Parse(source)
	b, errB := url.Parse(scratch)
	if errA != nil || errB != nil {
		return true
	}
	port := func(value string) string {
		if value == "" {
			return "5432"
		}
		return value
	}
	return strings.EqualFold(a.Hostname(), b.Hostname()) && port(a.Port()) == port(b.Port())
}

func replacePGDatabase(environment []string, database string) []string {
	result := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		if strings.HasPrefix(entry, "PGDATABASE=") {
			continue
		}
		result = append(result, entry)
	}
	return append(result, "PGDATABASE="+database)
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

func runDatabaseOutputCommand(ctx context.Context, executable string, env []string, args ...string) (string, error) {
	path, err := exec.LookPath(executable)
	if err != nil {
		return "", errors.New("Postgres client tools are not installed")
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = mergeEnvironment(os.Environ(), env)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return "", errors.New("Postgres client command failed")
	}
	return output.String(), nil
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
