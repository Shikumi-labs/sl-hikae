package health

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
)

type Record struct {
	At       time.Time `json:"at"`
	Source   string    `json:"source"`
	Snapshot string    `json:"snapshot,omitempty"`
	Checks   []string  `json:"checks,omitempty"`
	Result   string    `json:"result"`
	Reason   string    `json:"reason,omitempty"`
}

type SourceState struct {
	LastBackup time.Time `json:"last_backup,omitempty"`
	BackupErr  string    `json:"backup_error,omitempty"`
	LastVerify time.Time `json:"last_verify,omitempty"`
	VerifyErr  string    `json:"verify_error,omitempty"`
}

type State struct {
	Sources map[string]SourceState `json:"sources"`
	History []Record               `json:"history"`
}

type SourceStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type Report struct {
	Status  string         `json:"status"`
	Sources []SourceStatus `json:"sources"`
}

func Load(path string) (State, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return State{Sources: map[string]SourceState{}, History: []Record{}}, nil
	}
	if err != nil {
		return State{}, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return State{}, errors.New("health state is invalid")
	}
	if state.Sources == nil {
		state.Sources = map[string]SourceState{}
	}
	if state.History == nil {
		state.History = []Record{}
	}
	return state, nil
}

func (state State) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.New("cannot create private health state directory")
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return errors.New("cannot encode health state")
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".health-*")
	if err != nil {
		return errors.New("cannot write health state")
	}
	name := temp.Name()
	defer os.Remove(name)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return errors.New("cannot secure health state")
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return errors.New("cannot write health state")
	}
	if err := temp.Close(); err != nil {
		return errors.New("cannot close health state")
	}
	if err := os.Rename(name, path); err != nil {
		return errors.New("cannot save health state")
	}
	return nil
}

func Evaluate(cfg config.Config, state State, now time.Time) Report {
	report := Report{Status: "healthy", Sources: make([]SourceStatus, 0, len(cfg.Sources))}
	backupInterval, _ := interval(cfg.Schedule.Backup)
	verifyInterval, _ := interval(cfg.Schedule.Verify)
	for _, source := range cfg.Sources {
		stored := state.Sources[source.Name]
		item := SourceStatus{Name: source.Name, Status: "healthy"}
		switch {
		case stored.BackupErr != "":
			item.Status, item.Reason = "failing", stored.BackupErr
		case stored.VerifyErr != "":
			item.Status, item.Reason = "failing", stored.VerifyErr
		case stored.LastBackup.IsZero():
			item.Status, item.Reason = "unverified", "no successful backup yet"
		case now.Sub(stored.LastBackup) > 2*backupInterval:
			item.Status, item.Reason = "stale", "backup is overdue"
		case stored.LastVerify.IsZero():
			item.Status, item.Reason = "unverified", "no successful restore test yet"
		case now.Sub(stored.LastVerify) > 2*verifyInterval:
			item.Status, item.Reason = "stale", "restore test is overdue"
		}
		report.Sources = append(report.Sources, item)
		if rank(item.Status) > rank(report.Status) {
			report.Status = item.Status
		}
	}
	return report
}

func rank(status string) int {
	for rank, value := range []string{"healthy", "unverified", "stale", "failing"} {
		if status == value {
			return rank
		}
	}
	return 0
}

func interval(value string) (time.Duration, error) {
	switch value {
	case "daily":
		return 24 * time.Hour, nil
	case "weekly":
		return 7 * 24 * time.Hour, nil
	case "monthly":
		return 30 * 24 * time.Hour, nil
	default:
		if len(value) > 1 && value[len(value)-1] == 'd' {
			d, err := time.ParseDuration(value[:len(value)-1] + "h")
			return d * 24, err
		}
		if len(value) > 1 && value[len(value)-1] == 'w' {
			d, err := time.ParseDuration(value[:len(value)-1] + "h")
			return d * 7 * 24, err
		}
		return time.ParseDuration(value)
	}
}
