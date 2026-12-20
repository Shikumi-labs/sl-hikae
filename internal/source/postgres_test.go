package source

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
)

func TestVerifyPostgresUsesDisposableDBAndNeverLoadsGlobals(t *testing.T) {
	dir := t.TempDir()
	sourceURL := filepath.Join(dir, "source.url")
	scratchURL := filepath.Join(dir, "scratch.url")
	if err := os.WriteFile(sourceURL, []byte("postgres://source:pw@source-db:5432/app"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scratchURL, []byte("postgres://scratch:other@restore-db:5432/postgres"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "capture")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"app.dump": "dump bytes", "app.globals.sql": "ALTER ROLE source"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runner, err := kopia.NewRunner(filepath.Join(dir, "kopia-state"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(context.Background(), "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(context.Background(), "snapshot", "create", "--json", "--description=app", root); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "database-commands")
	for _, name := range []string{"createdb", "dropdb", "pg_restore", "psql"} {
		body := fmt.Sprintf("printf '%%s\\n' '%s %%s' \"$*\" >> %q\n", name, logPath)
		if name == "psql" {
			body += "printf '1\\n'\n"
		}
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	src := config.Source{Name: "app", Type: "postgres", URLFile: sourceURL, Verify: &config.Verify{
		ScratchURLFile: scratchURL,
		Queries:        []config.Query{{Name: "tasks", SQL: "select 1", MinRows: 1}},
	}}
	proof, err := VerifyPostgresWithProof(context.Background(), src, runner, dir)
	if err != nil {
		t.Fatalf("verify run failed: %v", err)
	}
	if proof.Snapshot == "" || strings.Join(proof.Checks, ",") != "restore-from-empty-cache,pg-restore,query:tasks" {
		t.Fatalf("incomplete Postgres restore proof: %+v", proof)
	}
	if err := VerifyPostgres(context.Background(), src, runner, dir); err != nil {
		t.Fatalf("second verify run failed: %v", err)
	}
	commands, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(commands)
	if strings.Contains(text, "globals.sql") || strings.Count(text, "createdb ") != 2 || strings.Count(text, "dropdb ") != 2 {
		t.Fatalf("scratch restore did not isolate and clean both databases: %s", text)
	}
	if strings.Count(text, "--no-owner") != 2 || strings.Count(text, "--no-privileges") != 2 {
		t.Fatalf("pg_restore did not ignore source ownership and grants: %s", text)
	}
}

func TestSamePostgresServerIncludesDefaultPort(t *testing.T) {
	if !samePostgresServer("postgres://a:p@db/app", "postgres://b:q@db:5432/postgres") {
		t.Fatal("same server with implicit and explicit default port was not rejected")
	}
	if samePostgresServer("postgres://a:p@db:5433/app", "postgres://b:q@db:5432/postgres") {
		t.Fatal("different server ports were treated as the same server")
	}
}

func TestVerifyPostgresWithRealPostgresServers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell wrappers are Unix-only")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("Docker is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if _, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}").Output(); err != nil {
		t.Skip("Docker daemon is unavailable")
	}
	var suffixBytes [6]byte
	if _, err := rand.Read(suffixBytes[:]); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(suffixBytes[:])
	sourceContainer, scratchContainer := "hikae-source-"+suffix, "hikae-scratch-"+suffix
	sourcePassword, scratchPassword := "src-"+suffix, "scratch-"+suffix
	for _, name := range []string{sourceContainer, scratchContainer} {
		container := name
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", container).Run() })
	}
	startPostgres := func(name, user, password, database string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "docker", "run", "-d", "--name", name, "-e", "POSTGRES_USER="+user, "-e", "POSTGRES_PASSWORD="+password, "-e", "POSTGRES_DB="+database, "postgres:17-alpine")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("start temporary Postgres: %v (%s)", err, safeDockerOutput(output))
		}
		deadline := time.Now().Add(90 * time.Second)
		for time.Now().Before(deadline) {
			if exec.CommandContext(ctx, "docker", "exec", name, "pg_isready", "-U", user, "-d", database).Run() == nil {
				return
			}
			time.Sleep(time.Second)
		}
		t.Fatal("temporary Postgres did not become ready")
	}
	startPostgres(sourceContainer, "source", sourcePassword, "app")
	startPostgres(scratchContainer, "restore", scratchPassword, "postgres")
	sql := "CREATE ROLE absent_owner NOLOGIN; CREATE ROLE absent_reader NOLOGIN; CREATE TABLE tasks (id integer); ALTER TABLE tasks OWNER TO absent_owner; GRANT SELECT ON tasks TO absent_reader; INSERT INTO tasks VALUES (1), (2);"
	if output, err := exec.CommandContext(ctx, "docker", "exec", "-e", "PGPASSWORD="+sourcePassword, sourceContainer, "psql", "-U", "source", "-d", "app", "-v", "ON_ERROR_STOP=1", "-c", sql).CombinedOutput(); err != nil {
		t.Fatalf("prepare Postgres source: %v (%s)", err, safeDockerOutput(output))
	}
	dir := t.TempDir()
	fixtureDir := filepath.Join(dir, "capture")
	if err := os.Mkdir(fixtureDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dump, err := exec.CommandContext(ctx, "docker", "exec", "-e", "PGPASSWORD="+sourcePassword, sourceContainer, "pg_dump", "-U", "source", "-d", "app", "--format=custom", "--compress=0", "--no-password").Output()
	if err != nil {
		t.Fatal("create real Postgres custom dump")
	}
	if err := os.WriteFile(filepath.Join(fixtureDir, "app.dump"), dump, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixtureDir, "app.globals.sql"), []byte("-- globals are retained but not restored in this test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner, err := kopia.NewRunner(filepath.Join(dir, "kopia-state"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, "snapshot", "create", "--json", "--description=app", fixtureDir); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeWrapper := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/bash\nset -eu\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pgEnv := "-e PGUSER=$PGUSER -e PGPASSWORD=$PGPASSWORD -e PGDATABASE=$PGDATABASE"
	writeWrapper("createdb", "exec docker exec "+pgEnv+" "+scratchContainer+" createdb \"$@\"")
	writeWrapper("dropdb", "exec docker exec "+pgEnv+" "+scratchContainer+" dropdb \"$@\"")
	writeWrapper("psql", "exec docker exec "+pgEnv+" "+scratchContainer+" psql \"$@\"")
	writeWrapper("pg_restore", "dump=\"\"; for arg in \"$@\"; do dump=\"$arg\"; done; docker cp \"$dump\" "+scratchContainer+":/tmp/hikae-restore.dump >/dev/null; args=(); for arg in \"$@\"; do if [ \"$arg\" = \"$dump\" ]; then args+=(/tmp/hikae-restore.dump); else args+=(\"$arg\"); fi; done; exec docker exec "+pgEnv+" "+scratchContainer+" pg_restore \"${args[@]}\"")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HIKAE_REAL_SOURCE_URL", "postgres://source:"+sourcePassword+"@"+sourceContainer+":5432/app")
	t.Setenv("HIKAE_REAL_SCRATCH_URL", "postgres://restore:"+scratchPassword+"@"+scratchContainer+":5432/postgres")
	src := config.Source{Name: "app", Type: "postgres", URLEnv: "HIKAE_REAL_SOURCE_URL", Verify: &config.Verify{ScratchURLEnv: "HIKAE_REAL_SCRATCH_URL", Queries: []config.Query{{Name: "tasks", SQL: "SELECT id FROM tasks", MinRows: 2}}}}
	for run := 0; run < 2; run++ {
		if err := VerifyPostgres(ctx, src, runner, dir); err != nil {
			t.Fatalf("real Postgres restore run %d failed: %v", run+1, err)
		}
	}
	query := exec.CommandContext(ctx, "docker", "exec", "-e", "PGPASSWORD="+scratchPassword, scratchContainer, "psql", "-U", "restore", "-d", "postgres", "-At", "-c", "SELECT count(*) FROM pg_database WHERE datname LIKE 'hikae_verify_%'")
	leftover, err := query.Output()
	if err != nil || strings.TrimSpace(string(leftover)) != "0" {
		t.Fatalf("temporary Postgres databases remain: %q, %v", leftover, err)
	}
	roles := exec.CommandContext(ctx, "docker", "exec", "-e", "PGPASSWORD="+scratchPassword, scratchContainer, "psql", "-U", "restore", "-d", "postgres", "-At", "-c", "SELECT rolname FROM pg_roles WHERE rolname IN ('absent_owner', 'absent_reader', 'source')")
	if output, err := roles.Output(); err != nil || len(strings.TrimSpace(string(output))) != 0 {
		t.Fatalf("source roles leaked into scratch server: %s", safeDockerOutput(output))
	}
	if output, err := exec.CommandContext(ctx, "docker", "exec", "-e", "PGPASSWORD="+sourcePassword, sourceContainer, "psql", "-U", "source", "-d", "app", "-At", "-c", "SELECT count(*) FROM tasks").Output(); err != nil || strings.TrimSpace(string(output)) != "2" {
		t.Fatalf("source role/password changed or source data missing: %v", err)
	}
}

func safeDockerOutput(output []byte) string {
	text := string(output)
	for _, fragment := range strings.Fields(text) {
		if strings.Contains(fragment, "password") || strings.Contains(fragment, "PGPASSWORD") {
			text = strings.ReplaceAll(text, fragment, "[redacted]")
		}
	}
	return strings.TrimSpace(text)
}

func TestVerifyPostgresPassesDatabaseAndDropsAfterCancellation(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "capture")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app.dump"), []byte("dump"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner, err := kopia.NewRunner(filepath.Join(dir, "kopia-state"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(context.Background(), "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(context.Background(), "snapshot", "create", "--json", "--description=app", root); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	marker, dropped := filepath.Join(dir, "restore-started"), filepath.Join(dir, "dropped")
	write := func(name, script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write("createdb", "exit 0")
	write("dropdb", "echo dropped >> \"$HIKAE_DROP_LOG\"")
	write("pg_restore", "found=0; for arg in \"$@\"; do case $arg in --dbname=*) found=1;; esac; done; [ $found -eq 1 ] || exit 9; touch \"$HIKAE_RESTORE_MARKER\"; sleep 10")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HIKAE_DROP_LOG", dropped)
	t.Setenv("HIKAE_RESTORE_MARKER", marker)
	t.Setenv("HIKAE_CANCEL_SOURCE", "postgres://source@source.invalid:5432/app")
	t.Setenv("HIKAE_CANCEL_SCRATCH", "postgres://scratch@scratch.invalid:5432/postgres")
	src := config.Source{Name: "app", Type: "postgres", URLEnv: "HIKAE_CANCEL_SOURCE", Verify: &config.Verify{ScratchURLEnv: "HIKAE_CANCEL_SCRATCH"}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- VerifyPostgres(ctx, src, runner, dir) }()
	// Reaching pg_restore includes two Kopia subprocess starts and a snapshot
	// extraction. Allow slow, CPU-constrained checkers to finish that setup.
	deadline := time.After(30 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			cancel()
			break
		}
		select {
		case <-deadline:
			cancel()
			t.Fatal("pg_restore wrapper did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := <-done; err == nil {
		t.Fatal("canceled restore unexpectedly succeeded")
	}
	if data, err := os.ReadFile(dropped); err != nil || !strings.Contains(string(data), "dropped") {
		t.Fatalf("temporary database was not dropped after cancellation: %s %v", data, err)
	}
}
func TestPostgresEnvironmentKeepsCredentialsOutOfArgs(t *testing.T) {
	secret := "a-password-that-must-not-be-logged"
	env, err := postgresEnvironment("postgresql://backup:" + url.QueryEscape(secret) + "@db.internal:5433/agentdb?sslmode=require&application_name=hikae")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "PGPASSWORD="+secret) || !strings.Contains(joined, "PGHOST=db.internal") || !strings.Contains(joined, "PGPORT=5433") || !strings.Contains(joined, "PGDATABASE=agentdb") {
		t.Fatalf("connection URL fields were not mapped to libpq environment: %q", joined)
	}
	if !strings.Contains(joined, "PGAPPNAME=hikae") || !strings.Contains(joined, "PGSSLMODE=require") {
		t.Fatalf("safe connection options were not mapped: %q", joined)
	}
}

func TestPostgresDumpFailureRunsAfterHookAndDoesNotSnapshot(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "calls")
	argMarker := filepath.Join(dir, "args")
	writeScript(t, binDir, "pg_dump", "echo dump >> "+marker+"\nprintf '%s\\n' \"$@\" >> "+argMarker+"\ntest \"$PGPASSWORD\" = pg-secret-test-value || exit 3\nexit 2")
	writeScript(t, binDir, "pg_dumpall", "echo globals >> "+marker+"\nexit 0")
	kopiaMarker := filepath.Join(dir, "kopia-called")
	kopiaBinary := writeScript(t, dir, "kopia", "echo called >> "+kopiaMarker+"\nexit 0")
	after := writeScript(t, dir, "after", "echo after >> "+marker)
	urlEnv := "HIKAE_TEST_POSTGRES_URL"
	secret := "pg-secret-test-value"
	t.Setenv(urlEnv, "postgres://backup:"+secret+"@127.0.0.1:1/db")
	oldPath := os.Getenv("PATH")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+oldPath)
	err := CapturePostgres(context.Background(), config.Source{Name: "db", Type: "postgres", URLEnv: urlEnv, After: []string{after}}, &kopia.Runner{Binary: kopiaBinary}, filepath.Join(dir, "state"))
	if err == nil || !strings.Contains(err.Error(), "pg_dump failed") || strings.Contains(err.Error(), secret) {
		t.Fatalf("Postgres dump failure was not safely reported: %v", err)
	}
	calls, readErr := os.ReadFile(marker)
	if readErr != nil || string(calls) != "dump\nafter\n" {
		t.Fatalf("expected failed dump then post hook, got %q (%v)", calls, readErr)
	}
	if _, err := os.Stat(kopiaMarker); !os.IsNotExist(err) {
		t.Fatal("Kopia ran after a failed pg_dump")
	}
	args, err := os.ReadFile(argMarker)
	if err != nil || strings.Contains(string(args), secret) {
		t.Fatalf("database password was placed in process arguments: %q (%v)", args, err)
	}
	stage, err := os.ReadDir(filepath.Join(dir, "state", "staging"))
	if err != nil || len(stage) != 0 {
		t.Fatalf("staged dump was not cleaned up: %v (%v)", stage, err)
	}
}
