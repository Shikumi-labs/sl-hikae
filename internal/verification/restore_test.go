package verification

import (
	"context"
	"crypto/rand"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
	"github.com/Shikumi-labs/sl-hikae/internal/source"
	_ "modernc.org/sqlite"
)

func TestRestoreLatestUsesEmptyCacheAndChecksFiles(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	root := filepath.Join(dir, "source")
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nested", "data"), []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner, err := kopia.NewRunner(filepath.Join(dir, "state"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, "snapshot", "create", "--json", "--description=source", root); err != nil {
		t.Fatal(err)
	}
	result, err := RestoreLatest(ctx, runner, config.Source{Name: "source", Type: "directory", Path: root}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if result.Snapshot == "" || len(result.Checks) != 2 || result.Checks[0] != "restore-from-empty-cache" {
		t.Fatalf("incomplete restore proof: %+v", result)
	}
}

func TestRestoreLatestCountsCachedFilesAndSymlinks(t *testing.T) {
	for _, kind := range []string{"file", "directory", "volume"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			path := filepath.Join(dir, "source")
			if kind == "file" {
				if err := os.WriteFile(path, []byte("unchanged"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(path, "data"), []byte("unchanged"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("data", filepath.Join(path, "link")); err != nil {
					t.Fatal(err)
				}
			}
			runner, err := kopia.NewRunner(filepath.Join(dir, "state"), "test-repository-password")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := runner.Run(ctx, "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
				t.Fatal(err)
			}
			src := config.Source{Name: "source", Type: kind, Path: path}
			for range 2 {
				if err := source.CaptureFiles(ctx, []config.Source{src}, runner, io.Discard, io.Discard)[src.Name]; err != nil {
					t.Fatal(err)
				}
			}
			if _, err := RestoreLatest(ctx, runner, src, dir); err != nil {
				t.Fatalf("unchanged source did not restore and verify: %v", err)
			}
		})
	}
}

func TestRestoreLatestChecksSQLiteIntegrity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	database := filepath.Join(dir, "live.sqlite")
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE tasks (id INTEGER PRIMARY KEY); INSERT INTO tasks VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	runner, err := kopia.NewRunner(filepath.Join(dir, "state", "kopia"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatal(err)
	}
	src := config.Source{Name: "tasks", Type: "sqlite", Path: database, Verify: &config.Verify{Queries: []config.Query{{Name: "tasks-present", SQL: "SELECT id FROM tasks", MinRows: 1}}}}
	if err := source.CaptureSQLite(ctx, src, runner, filepath.Join(dir, "state")); err != nil {
		t.Fatal(err)
	}
	result, err := RestoreLatest(ctx, runner, src, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Checks) != 3 || result.Checks[1] != "sqlite-integrity-check" || result.Checks[2] != "query:tasks-present" {
		t.Fatalf("SQLite proof missing check: %+v", result)
	}
}

func TestRestoreLatestFailsSQLiteQueryWhenTableIsEmpty(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	database := filepath.Join(dir, "empty.sqlite")
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE tasks (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	runner, err := kopia.NewRunner(filepath.Join(dir, "state", "kopia"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatal(err)
	}
	src := config.Source{Name: "empty", Type: "sqlite", Path: database, Verify: &config.Verify{Queries: []config.Query{{Name: "tasks-present", SQL: "SELECT id FROM tasks", MinRows: 1}}}}
	if err := source.CaptureSQLite(ctx, src, runner, filepath.Join(dir, "state")); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreLatest(ctx, runner, src, dir); err == nil || !strings.Contains(err.Error(), "tasks-present") {
		t.Fatalf("empty restored table passed its query check: %v", err)
	}
}

func TestRestoreLatestFailsWhenRepositoryObjectIsRemoved(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	root := filepath.Join(dir, "source")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 1<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "large-data"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	repositoryPath := filepath.Join(dir, "repository")
	runner, err := kopia.NewRunner(filepath.Join(dir, "state"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, "repository", "create", "filesystem", "--path="+repositoryPath); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, "snapshot", "create", "--json", "--description=source", root); err != nil {
		t.Fatal(err)
	}
	var candidate string
	err = filepath.WalkDir(repositoryPath, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() > 1<<19 && candidate == "" {
			candidate = path
		}
		return nil
	})
	if err != nil || candidate == "" {
		t.Fatalf("Kopia data object was not found: %v", err)
	}
	if err := os.Remove(candidate); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreLatest(ctx, runner, config.Source{Name: "source", Type: "directory", Path: root}, dir); err == nil {
		t.Fatal("restore passed after a repository object was removed")
	}
}
