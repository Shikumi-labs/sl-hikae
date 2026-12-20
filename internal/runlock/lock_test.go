package runlock

import (
	"errors"
	"testing"
)

func TestAcquireRejectsConcurrentRunAndReleases(t *testing.T) {
	dir := t.TempDir()
	release, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(dir); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second run lock error = %v", err)
	}
	release()
	second, err := Acquire(dir)
	if err != nil {
		t.Fatalf("lock was not released: %v", err)
	}
	second()
}
