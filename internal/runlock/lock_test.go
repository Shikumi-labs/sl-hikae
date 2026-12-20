package runlock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStateOwnerCheckRefusesRootForServiceOwnedState(t *testing.T) {
	if err := requireStateOwner(0, 70); err == nil {
		t.Fatal("root was allowed to write a service-owned state directory")
	}
	if err := requireStateOwner(70, 70); err != nil {
		t.Fatalf("state owner was refused: %v", err)
	}
}

func TestAcquireRejectsConcurrentRunAndReleases(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "first-temp"))
	release, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "second-temp"))
	if _, err := Acquire(dir); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second run lock error = %v", err)
	}
	release()
	second, err := Acquire(dir)
	if err != nil {
		t.Fatalf("lock was not released: %v", err)
	}
	second()
	if _, err := os.Stat(filepath.Join(dir, "run.lock")); err != nil {
		t.Fatalf("stable lock was not stored beside the state: %v", err)
	}
}
