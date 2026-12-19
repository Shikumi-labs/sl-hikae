package source

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
)

func TestSQLiteOnlineBackupDuringWALWritesIsConsistent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	source := filepath.Join(dir, "live.sqlite")
	db, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE events(id INTEGER PRIMARY KEY, value TEXT NOT NULL);`); err != nil {
		t.Fatal(err)
	}
	var writers sync.WaitGroup
	writers.Add(1)
	go func() {
		defer writers.Done()
		for i := 0; i < 500; i++ {
			if _, err := db.Exec(`INSERT INTO events(value) VALUES(?)`, fmt.Sprintf("event-%d", i)); err != nil {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	time.Sleep(5 * time.Millisecond)
	copyPath := filepath.Join(dir, "copy.sqlite")
	if err := backupSQLite(ctx, source, copyPath); err != nil {
		t.Fatalf("online copy failed during writes: %v", err)
	}
	writers.Wait()
	if err := integrityCheck(ctx, copyPath); err != nil {
		t.Fatal(err)
	}
	copyDB, err := sql.Open("sqlite", copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	var count int
	if err := copyDB.QueryRow(`SELECT count(*) FROM events`).Scan(&count); err != nil || count < 1 || count > 500 {
		t.Fatalf("backup did not contain a consistent committed prefix: count=%d err=%v", count, err)
	}
}

func TestIntegrityCheckRejectsNonDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.sqlite")
	if err := os.WriteFile(path, []byte("not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := integrityCheck(context.Background(), path); err == nil {
		t.Fatal("integrity check accepted a non-database")
	}
}

func TestCaptureSQLiteUploadsPrivateCopyAndCleansIt(t *testing.T) {
	dir := t.TempDir()
	database := filepath.Join(dir, "live.sqlite")
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE test_data(value TEXT); INSERT INTO test_data VALUES('ok')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "snapshot-path")
	binary := writeScript(t, dir, "kopia", "if [ \"$1\" = snapshot ] && [ -f \"$6\" ]; then echo \"$6\" > "+marker+"; exit 0; fi\nexit 1")
	runner := &kopia.Runner{Binary: binary}
	stateDir := filepath.Join(dir, "state")
	if err := CaptureSQLite(context.Background(), config.Source{Name: "sqlite-db", Type: "sqlite", Path: database}, runner, stateDir); err != nil {
		t.Fatal(err)
	}
	staged, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(staged), filepath.Join(stateDir, "staging", "sqlite-db")) || filepath.Clean(strings.TrimSpace(string(staged))) == database {
		t.Fatalf("snapshot used the live database instead of its staged copy: %q", staged)
	}
	entries, err := os.ReadDir(filepath.Join(stateDir, "staging"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("staged plaintext was not removed: entries=%v err=%v", entries, err)
	}
}
