package staging

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewRemovesAbandonedDataAndCloseRemovesCurrentRun(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	stagingDir := filepath.Join(root, "staging")
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagingDir, "abandoned.sqlite"), []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	run, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	runPath := run.Path
	info, err := os.Stat(runPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("run directory is not private: mode=%v", info.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(stagingDir, "abandoned.sqlite")); !os.IsNotExist(err) {
		t.Fatal("abandoned plaintext was not removed")
	}
	if err := run.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(runPath); !os.IsNotExist(err) {
		t.Fatal("current staged plaintext was not removed")
	}
}
