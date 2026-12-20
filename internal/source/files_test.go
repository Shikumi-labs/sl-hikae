package source

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
)

func TestAfterHookRunsWhenSnapshotFails(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "hooks")
	before := writeScript(t, dir, "before", "echo before >> "+marker)
	after := writeScript(t, dir, "after", "echo after >> "+marker)
	path := filepath.Join(dir, "source.txt")
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := writeScript(t, dir, "kopia", "if [ \"$1\" = policy ]; then exit 0; fi\nexit 1")
	runner := &kopia.Runner{Binary: binary, ConfigFile: filepath.Join(dir, "config"), CacheDir: filepath.Join(dir, "cache"), LogDir: filepath.Join(dir, "logs")}
	results := CaptureFiles(context.Background(), []config.Source{{Name: "source", Type: "file", Path: path, Before: []string{before}, After: []string{after}}}, runner, io.Discard, io.Discard)
	if results["source"] == nil || !strings.Contains(results["source"].Error(), "snapshot") {
		t.Fatalf("snapshot failure was not reported: %v", results["source"])
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "before\nafter\n" {
		t.Fatalf("post hook did not follow failed capture: %q, %v", data, err)
	}
}

func TestUnreadableSourceFailsWithoutSnapshot(t *testing.T) {
	dir := t.TempDir()
	binary := writeScript(t, dir, "kopia", "echo called >> "+filepath.Join(dir, "called")+"\nexit 0")
	runner := &kopia.Runner{Binary: binary}
	path := filepath.Join(dir, "missing")
	results := CaptureFiles(context.Background(), []config.Source{{Name: "missing", Type: "directory", Path: path}}, runner, io.Discard, io.Discard)
	if results["missing"] == nil || !strings.Contains(results["missing"].Error(), path) {
		t.Fatalf("missing source path was not reported: %v", results["missing"])
	}
	if _, err := os.Stat(filepath.Join(dir, "called")); !os.IsNotExist(err) {
		t.Fatal("Kopia ran for a missing source")
	}
}

func TestVolumeExcludesSQLiteDatabaseAndWalFiles(t *testing.T) {
	dir := t.TempDir()
	volume := filepath.Join(dir, "volume")
	if err := os.MkdirAll(filepath.Join(volume, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(volume, "tasks.db")
	for _, path := range []string{database, database + "-wal", database + "-shm", filepath.Join(volume, "nested", "tasks.db")} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	argsFile := filepath.Join(dir, "args")
	binary := writeScript(t, dir, "kopia", "printf '%s\\n' \"$@\" >> "+argsFile+"\nexit 0")
	runner := &kopia.Runner{Binary: binary}
	sources := []config.Source{
		{Name: "volume", Type: "volume", Path: volume},
		{Name: "sqlite", Type: "sqlite", Path: database},
	}
	results := CaptureFiles(context.Background(), sources, runner, io.Discard, io.Discard)
	if results["volume"] != nil {
		t.Fatalf("volume capture failed: %v", results["volume"])
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{"--add-ignore=/tasks.db", "--add-ignore=/tasks.db-wal", "--add-ignore=/tasks.db-shm"} {
		if !strings.Contains(string(args), pattern) {
			t.Errorf("volume policy did not include root-anchored %q: %s", pattern, args)
		}
	}
	if strings.Contains(string(args), "--add-ignore=/nested/tasks.db") {
		t.Fatal("volume policy unexpectedly excludes same-named files in subdirectories")
	}
}

func TestExcludeRemovalClearsPreviouslyConfiguredPolicy(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "source")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "data"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(dir, "args")
	runner := &kopia.Runner{Binary: writeScript(t, dir, "kopia", "printf '%s\\n' \"$@\" >> "+argsPath)}
	source := config.Source{Name: "source", Type: "directory", Path: root, Exclude: []string{"*.tmp"}}
	if err := captureFile(context.Background(), source, runner); err != nil {
		t.Fatal(err)
	}
	source.Exclude = nil
	if err := captureFile(context.Background(), source, runner); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(args), "--clear-ignore") != 2 || strings.Count(string(args), "--add-ignore=*.tmp") != 1 {
		t.Fatalf("updated policy did not remove the old exclude: %s", args)
	}
}

func TestRealKopiaVolumeExclusionIsAnchoredToVolumeRoot(t *testing.T) {
	dir := t.TempDir()
	volume := filepath.Join(dir, "volume")
	if err := os.MkdirAll(filepath.Join(volume, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(volume, "tasks.db")
	for path, content := range map[string]string{
		database: "excluded-db", database + "-wal": "excluded-wal", database + "-shm": "excluded-shm",
		filepath.Join(volume, "nested", "tasks.db"): "keep-nested",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runner, err := kopia.NewRunner(filepath.Join(dir, "state"), "test-repository-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(context.Background(), "repository", "create", "filesystem", "--path="+filepath.Join(dir, "repository")); err != nil {
		t.Fatalf("create local Kopia repository: %v", err)
	}
	sources := []config.Source{{Name: "volume", Type: "volume", Path: volume}, {Name: "sqlite", Type: "sqlite", Path: database}}
	if err := setExcludes(context.Background(), config.Source{Name: "volume", Type: "volume", Path: volume, Exclude: volumeExcludes(sources[0], sources)}, runner); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(context.Background(), "snapshot", "create", "--fail-fast", "--json", "--description=volume", volume); err != nil {
		t.Fatalf("create volume snapshot: %v", err)
	}
	list, err := runner.Run(context.Background(), "snapshot", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var snapshots []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(list), &snapshots); err != nil || len(snapshots) != 1 {
		t.Fatalf("unexpected Kopia snapshot list: %v; %s", err, list)
	}
	restored := filepath.Join(dir, "restored")
	if _, err := runner.Run(context.Background(), "snapshot", "restore", snapshots[0].ID, restored); err != nil {
		t.Fatalf("restore volume snapshot: %v; snapshot list: %s", err, list)
	}
	for _, name := range []string{"tasks.db", "tasks.db-wal", "tasks.db-shm"} {
		if _, err := os.Stat(filepath.Join(restored, name)); !os.IsNotExist(err) {
			t.Errorf("SQLite file %s was restored: %v", name, err)
		}
	}
	nested, err := os.ReadFile(filepath.Join(restored, "nested", "tasks.db"))
	if err != nil || string(nested) != "keep-nested" {
		t.Fatalf("same-named nested database was not restored: %q, %v", nested, err)
	}
}

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}
