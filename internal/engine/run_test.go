package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/health"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
)

func TestRunBacksUpVerifiesAndStoresProof(t *testing.T) {
	dir := t.TempDir()
	var notifications bytes.Buffer
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = notifications.Write(body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhook.Close()
	t.Setenv("HIKAE_RUN_WEBHOOK", webhook.URL)
	stateDir := filepath.Join(dir, "state")
	t.Setenv("HIKAE_TEST_PASS", "test-repository-password")
	dataPath := filepath.Join(dir, "source.txt")
	if err := os.WriteFile(dataPath, []byte("backup content"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner, err := kopia.NewRunner(filepath.Join(stateDir, "kopia"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(context.Background(), "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "recovery-confirmed"), []byte("saved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Repository: config.Repository{S3: config.S3Config{Bucket: "local-test"}, PasswordEnv: "HIKAE_TEST_PASS"},
		Sources:    []config.Source{{Name: "file", Type: "file", Path: dataPath}},
		Schedule:   config.Schedule{Backup: "daily", Verify: "monthly"},
		Notify:     config.Notify{WebhookURLEnv: "HIKAE_RUN_WEBHOOK"},
	}
	var stdout, stderr bytes.Buffer
	result, err := Run(context.Background(), cfg, stateDir, &stdout, &stderr)
	if err != nil {
		t.Fatalf("run failed: %v; stderr=%s", err, stderr.String())
	}
	if result.Sources["file"] != nil {
		t.Fatalf("source failed: %v", result.Sources["file"])
	}
	if strings.Contains(notifications.String(), `"result":"stale"`) {
		t.Fatalf("first run reported a never-run source as stale: %s", notifications.String())
	}
	if strings.Count(notifications.String(), `"result":"healthy"`) != 1 {
		t.Fatalf("first successful run sent an extra recovery notification: %s", notifications.String())
	}
	state, err := health.Load(filepath.Join(stateDir, "health.json"))
	if err != nil {
		t.Fatal(err)
	}
	if state.Sources["file"].LastBackup.IsZero() || state.Sources["file"].LastVerify.IsZero() || len(state.History) != 1 || state.History[0].Result != "healthy" {
		encoded, _ := json.Marshal(state)
		t.Fatalf("backup and restore proof missing: %s", encoded)
	}
	proof, err := runner.Run(context.Background(), "snapshot", "list", "--json")
	if err != nil || !bytes.Contains([]byte(proof), []byte("hikae-restore-history")) {
		t.Fatalf("proof was not stored in Kopia: %v; %s", err, proof)
	}
	stdout.Reset()
	if err := Verify(context.Background(), cfg, stateDir, &stdout, &stderr); err != nil {
		t.Fatalf("on-demand verification failed: %v; stderr=%s", err, stderr.String())
	}
	state, err = health.Load(filepath.Join(stateDir, "health.json"))
	if err != nil || len(state.History) != 2 {
		t.Fatalf("on-demand verification proof was not persisted: %+v, %v", state.History, err)
	}
	missing := cfg
	missing.Sources = []config.Source{{Name: "source-unverified-name", Type: "file", Path: dataPath}}
	if err := Verify(context.Background(), missing, stateDir, &stdout, &stderr); err == nil {
		t.Fatal("missing snapshot unexpectedly passed verification")
	}
	state, err = health.Load(filepath.Join(stateDir, "health.json"))
	if err != nil {
		t.Fatal(err)
	}
	if state.Sources["source-unverified-name"].VerifyErr == "" {
		t.Fatalf("source name caused a failing restore to be classified as unverified: %+v", state.Sources["source-unverified-name"])
	}
}

func TestCleanInterruptedRestoresRemovesPlaintextAndCacheDirectories(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"hikae-restore-old", "hikae-empty-cache-old", "verify-postgres-old", "verify-cache-old", "keep-me"} {
		path := filepath.Join(dir, name)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "data"), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := cleanInterruptedRestores(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"hikae-restore-old", "hikae-empty-cache-old", "verify-postgres-old", "verify-cache-old"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("interrupted restore directory %s remains: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "keep-me")); err != nil {
		t.Fatal("unrelated state was removed")
	}
}

func TestRunCleansInterruptedRestoresAtStartup(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	leftover := filepath.Join(stateDir, "hikae-restore-interrupted")
	if err := os.MkdirAll(leftover, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leftover, "plaintext"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Sources: []config.Source{{Name: "files", Type: "directory", Path: dir}}}
	if _, err := Run(context.Background(), cfg, stateDir, io.Discard, io.Discard); err == nil {
		t.Fatal("Run succeeded without a confirmed recovery kit")
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("startup did not remove interrupted plaintext: %v", err)
	}
}

func TestVerifyKeepsUnverifiedPerSourceAndFailsOtherSource(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "recovery-confirmed"), []byte("saved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HIKAE_MIXED_PASS", "test-repository-password")
	runner, err := kopia.NewRunner(filepath.Join(stateDir, "kopia"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(context.Background(), "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Repository: config.Repository{S3: config.S3Config{Bucket: "local-test"}, PasswordEnv: "HIKAE_MIXED_PASS"},
		Sources: []config.Source{
			{Name: "postgres-without-scratch", Type: "postgres"},
			{Name: "missing-file-snapshot", Type: "file", Path: filepath.Join(dir, "missing")},
		},
	}
	if err := Verify(context.Background(), cfg, stateDir, io.Discard, io.Discard); err == nil {
		t.Fatal("mixed unverified and failed restore tests returned success")
	}
	state, err := health.Load(filepath.Join(stateDir, "health.json"))
	if err != nil {
		t.Fatal(err)
	}
	if state.History[0].Result != "unverified" || state.History[1].Result != "failing" || state.Sources["missing-file-snapshot"].VerifyErr == "" {
		t.Fatalf("restore outcomes leaked between sources: history=%+v states=%+v", state.History, state.Sources)
	}
}

func TestRunRecordsAndNotifiesWhenRepositoryCannotOpen(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "recovery-confirmed"), []byte("saved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var payload string
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		payload = string(data)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhook.Close()
	t.Setenv("HIKAE_FAIL_WEBHOOK", webhook.URL)
	t.Setenv("HIKAE_FAIL_PASSWORD", "test-repository-password")
	cfg := config.Config{
		Repository: config.Repository{S3: config.S3Config{Bucket: "unreachable", Region: "us-east-1", Endpoint: "http://127.0.0.1:1"}, PasswordEnv: "HIKAE_FAIL_PASSWORD"},
		Sources:    []config.Source{{Name: "uploads", Type: "directory", Path: filepath.Join(dir, "uploads")}},
		Schedule:   config.Schedule{Backup: "daily", Verify: "monthly"},
		Notify:     config.Notify{WebhookURLEnv: "HIKAE_FAIL_WEBHOOK"},
	}
	if _, err := Run(context.Background(), cfg, stateDir, io.Discard, io.Discard); err == nil {
		t.Fatal("unreachable repository returned success")
	}
	state, err := health.Load(filepath.Join(stateDir, "health.json"))
	if err != nil {
		t.Fatal(err)
	}
	if state.Sources["uploads"].BackupErr == "" || !strings.Contains(payload, `"source":"uploads"`) || !strings.Contains(payload, `"result":"failing"`) {
		t.Fatalf("repository failure was not recorded and notified: state=%+v payload=%s", state.Sources["uploads"], payload)
	}
}

func TestRunPingsWhenBackupSucceedsButPostgresRestoreIsUnverified(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "recovery-confirmed"), []byte("saved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HIKAE_POSTGRES_PASS", "test-repository-password")
	t.Setenv("HIKAE_POSTGRES_URL", "postgres://backup@source-db:5432/app")
	runner, err := kopia.NewRunner(filepath.Join(stateDir, "kopia"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(context.Background(), "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pg_dump", "pg_dumpall"} {
		script := "#!/bin/sh\nfor arg in \"$@\"; do case $arg in --file=*) printf 'dump' > \"${arg#--file=}\";; esac; done\n"
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	pingCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		pingCount++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	t.Setenv("HIKAE_POSTGRES_PING", server.URL)
	cfg := config.Config{
		Repository: config.Repository{S3: config.S3Config{Bucket: "local-test"}, PasswordEnv: "HIKAE_POSTGRES_PASS"},
		Sources:    []config.Source{{Name: "app", Type: "postgres", URLEnv: "HIKAE_POSTGRES_URL"}},
		Schedule:   config.Schedule{Backup: "daily", Verify: "monthly"},
		Notify:     config.Notify{PingURLEnv: "HIKAE_POSTGRES_PING"},
	}
	_, err = Run(context.Background(), cfg, stateDir, io.Discard, io.Discard)
	if err == nil {
		t.Fatal("run passed with an unverified Postgres restore")
	}
	state, err := health.Load(filepath.Join(stateDir, "health.json"))
	if err != nil {
		t.Fatal(err)
	}
	if pingCount != 1 || state.Sources["app"].BackupErr != "" || len(state.History) != 1 || state.History[0].Result != "unverified" {
		t.Fatalf("successful backup did not ping independently of restore verification: ping=%d state=%+v history=%+v", pingCount, state.Sources["app"], state.History)
	}
}

func TestWebhookAndPingCallsDoNotExposeSecrets(t *testing.T) {
	var webhook, pingCount int
	var payload string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "webhook") {
			webhook++
			data, _ := io.ReadAll(r.Body)
			payload = string(data)
		} else {
			pingCount++
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	t.Setenv("HIKAE_WEBHOOK_TEST", server.URL+"/webhook")
	t.Setenv("HIKAE_PING_TEST", server.URL+"/ping")
	if err := notify(context.Background(), config.Notify{WebhookURLEnv: "HIKAE_WEBHOOK_TEST"}, health.Record{Source: "db", Result: "failing", Reason: "connection refused"}); err != nil {
		t.Fatal(err)
	}
	if err := ping(context.Background(), config.Notify{PingURLEnv: "HIKAE_PING_TEST"}); err != nil {
		t.Fatal(err)
	}
	if webhook != 1 || pingCount != 1 || strings.Contains(payload, "HIKAE_WEBHOOK_TEST") {
		t.Fatalf("unexpected webhook/ping calls: %d %d %s", webhook, pingCount, payload)
	}
}

func localRepository(t *testing.T) (dir, stateDir string) {
	t.Helper()
	dir = t.TempDir()
	stateDir = filepath.Join(dir, "state")
	t.Setenv("HIKAE_LOCAL_PASS", "test-repository-password")
	runner, err := kopia.NewRunner(filepath.Join(stateDir, "kopia"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(context.Background(), "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "recovery-confirmed"), []byte("saved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, stateDir
}

func localConfig(sources ...config.Source) config.Config {
	return config.Config{
		Repository: config.Repository{S3: config.S3Config{Bucket: "local-test"}, PasswordEnv: "HIKAE_LOCAL_PASS"},
		Sources:    sources,
		Schedule:   config.Schedule{Backup: "daily", Verify: "monthly"},
	}
}

func TestRunVerifiesAndCleansUpReadOnlyDirectories(t *testing.T) {
	dir, stateDir := localRepository(t)
	data := filepath.Join(dir, "data")
	readOnly := filepath.Join(data, "read-only")
	if err := os.MkdirAll(readOnly, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(readOnly, "file"), []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{readOnly, data} {
		if err := os.Chmod(path, 0o500); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.Chmod(data, 0o700); _ = os.Chmod(readOnly, 0o700) })
	cfg := localConfig(config.Source{Name: "data", Type: "directory", Path: data})
	for range 2 {
		if _, err := Run(context.Background(), cfg, stateDir, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		if err := Verify(context.Background(), cfg, stateDir, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		left, err := filepath.Glob(filepath.Join(stateDir, "hikae-*"))
		if err != nil || len(left) != 0 {
			t.Fatalf("restored plaintext remains: %v %v", left, err)
		}
	}
}

func TestRunBacksUpWhenScratchURLIsUnavailable(t *testing.T) {
	dir, stateDir := localRepository(t)
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HIKAE_LOCAL_SOURCE", "postgres://backup@source-db:5432/app")
	binDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pg_dump", "pg_dumpall"} {
		script := "#!/bin/sh\nfor arg in \"$@\"; do case $arg in --file=*) printf 'dump' > \"${arg#--file=}\";; esac; done\n"
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := localConfig(
		config.Source{Name: "file", Type: "file", Path: path},
		config.Source{Name: "app", Type: "postgres", URLEnv: "HIKAE_LOCAL_SOURCE", Verify: &config.Verify{ScratchURLEnv: "HIKAE_LOCAL_UNSET_SCRATCH"}},
	)
	if _, err := Run(context.Background(), cfg, stateDir, io.Discard, io.Discard); err == nil {
		t.Fatal("run passed with an untested source")
	}
	state, err := health.Load(filepath.Join(stateDir, "health.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file", "app"} {
		if state.Sources[name].LastBackup.IsZero() || state.Sources[name].VerifyErr != "" {
			t.Fatalf("source %s: %+v", name, state.Sources[name])
		}
	}
	if !state.Sources["app"].LastVerify.IsZero() || state.History[len(state.History)-1].Result != "unverified" {
		t.Fatalf("source without a scratch URL is not unverified: %+v", state.History)
	}
	if err := cfg.ValidateScratchServers(); err == nil {
		t.Fatal("check accepted an unset scratch variable")
	}
	t.Setenv("HIKAE_LOCAL_UNSET_SCRATCH", "postgres://restore@source-db/postgres")
	if _, err := Run(context.Background(), cfg, stateDir, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "must differ") {
		t.Fatalf("scratch URL naming the source server was not rejected: %v", err)
	}
}
