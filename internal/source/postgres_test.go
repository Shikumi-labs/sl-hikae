package source

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
)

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
