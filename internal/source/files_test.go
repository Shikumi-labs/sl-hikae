package source

import (
	"context"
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

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}
