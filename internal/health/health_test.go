package health

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
)

func TestFirstRunIsUnverifiedNotStale(t *testing.T) {
	now := time.Now()
	cfg := config.Config{Sources: []config.Source{{Name: "new"}}, Schedule: config.Schedule{Backup: "daily", Verify: "monthly"}}
	report := Evaluate(cfg, State{Sources: map[string]SourceState{}}, now)
	if report.Status != "unverified" || report.Sources[0].Status != "unverified" {
		t.Fatalf("source without history should be unverified: %+v", report)
	}
}

func TestStatusPriorityAndStaleAfterSuccessfulBackup(t *testing.T) {
	now := time.Now()
	cfg := config.Config{Sources: []config.Source{{Name: "healthy"}, {Name: "stale"}, {Name: "failing"}}, Schedule: config.Schedule{Backup: "daily", Verify: "monthly"}}
	state := State{Sources: map[string]SourceState{
		"healthy": {LastBackup: now, LastVerify: now},
		"stale":   {LastBackup: now.Add(-49 * time.Hour), LastVerify: now},
		"failing": {LastBackup: now, LastVerify: now, BackupErr: "source unavailable"},
	}}
	report := Evaluate(cfg, state, now)
	if report.Status != "failing" || report.Sources[1].Status != "stale" {
		t.Fatalf("health priority or stale evaluation is wrong: %+v", report)
	}
}

func TestStateSaveUsesPrivatePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "health.json")
	state := State{Sources: map[string]SourceState{"source": {LastBackup: time.Now()}}}
	if err := state.Save(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("health file permissions = %v, %v", info, err)
	}
	loaded, err := Load(path)
	if err != nil || loaded.Sources["source"].LastBackup.IsZero() {
		t.Fatalf("health state did not round-trip: %+v, %v", loaded, err)
	}
}
