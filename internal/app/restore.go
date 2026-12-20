package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/repository"
	"github.com/Shikumi-labs/sl-hikae/internal/runlock"
	"github.com/Shikumi-labs/sl-hikae/internal/staging"
)

type listedSnapshot struct {
	ID          string    `json:"id"`
	Description string    `json:"description"`
	Incomplete  string    `json:"incomplete"`
	StartTime   time.Time `json:"startTime"`
}

func Restore(ctx context.Context, cfg config.Config, stateDir, sourceName, target, snapshotID, passwordFile string) error {
	if strings.TrimSpace(sourceName) == "" || target == "" {
		return errors.New("restore requires a source name and --to directory")
	}
	var selected *config.Source
	for i := range cfg.Sources {
		if cfg.Sources[i].Name == sourceName {
			selected = &cfg.Sources[i]
			break
		}
	}
	if selected == nil {
		return errors.New("configured source was not found")
	}
	absolute, err := filepath.Abs(target)
	if err != nil {
		return errors.New("restore target path is invalid")
	}
	if selected.Path != "" {
		sourcePath, sourceErr := filepath.Abs(selected.Path)
		if sourceErr == nil && filepath.Clean(sourcePath) == filepath.Clean(absolute) {
			return errors.New("restore target cannot be the source path")
		}
	}
	if err := ensureEmptyTarget(absolute); err != nil {
		return err
	}
	lock, err := runlock.Acquire(stateDir)
	if err != nil {
		return err
	}
	defer lock()
	if err := cleanRestoreStaging(stateDir); err != nil {
		return err
	}
	password, err := repository.RecoveryPassword(cfg, stateDir, passwordFile)
	if err != nil {
		return err
	}
	runner, err := repository.Connect(ctx, cfg, stateDir, password)
	if err != nil {
		return err
	}
	output, err := runner.Run(ctx, "snapshot", "list", "--json", "--all")
	if err != nil {
		return errors.New("cannot list repository snapshots")
	}
	var snapshots []listedSnapshot
	if err := json.Unmarshal([]byte(output), &snapshots); err != nil {
		return errors.New("Kopia returned invalid snapshot metadata")
	}
	var candidates []listedSnapshot
	for _, snapshot := range snapshots {
		if snapshot.Description == sourceName && snapshot.Incomplete == "" {
			candidates = append(candidates, snapshot)
		}
	}
	if snapshotID != "" {
		for _, snapshot := range candidates {
			if snapshot.ID == snapshotID {
				picked := snapshot
				candidates = []listedSnapshot{picked}
				break
			}
		}
		if len(candidates) != 1 || candidates[0].ID != snapshotID {
			return errors.New("requested snapshot was not found for this source")
		}
	} else {
		if len(candidates) == 0 {
			return errors.New("no snapshot exists for this source")
		}
		sort.Slice(candidates, func(i, j int) bool { return candidates[i].StartTime.After(candidates[j].StartTime) })
	}
	_, targetErr := os.Lstat(absolute)
	targetExists := targetErr == nil
	stageRoot, err := os.MkdirTemp(stateDir, "hikae-restore-")
	if err != nil {
		return errors.New("cannot create temporary restore location")
	}
	defer func() { _ = staging.RemoveAll(stageRoot) }()
	stagePath := filepath.Join(stageRoot, "restored")
	_, err = runner.Run(ctx, "snapshot", "restore", "--no-overwrite-files", "--no-overwrite-directories", "--no-overwrite-symlinks", candidates[0].ID, stagePath)
	if err != nil {
		return fmt.Errorf("restore of source %q failed: %w", sourceName, err)
	}
	if targetExists {
		if info, statErr := os.Lstat(stagePath); statErr == nil && info.Mode().IsRegular() {
			name := filepath.Base(selected.Path)
			if name == "." || name == string(filepath.Separator) || name == "" {
				name = sourceName
			}
			if err := installWithoutOverwrite(stagePath, filepath.Join(absolute, name)); err != nil {
				return errors.New("cannot install restored file")
			}
		} else {
			if err := installDirectoryContents(stagePath, absolute); err != nil {
				return errors.New("cannot install restored data without overwriting files")
			}
		}
		return nil
	}
	if info, statErr := os.Lstat(stagePath); statErr == nil && info.Mode().IsRegular() {
		wrapped := stagePath + "-directory"
		if err := os.Mkdir(wrapped, 0o700); err != nil {
			return errors.New("cannot create restore directory")
		}
		name := filepath.Base(selected.Path)
		if name == "." || name == string(filepath.Separator) || name == "" {
			name = sourceName
		}
		if err := os.Rename(stagePath, filepath.Join(wrapped, name)); err != nil {
			return errors.New("cannot stage restored file")
		}
		stagePath = wrapped
	}
	if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
		return errors.New("cannot create restore parent directory")
	}
	if err := os.Mkdir(absolute, 0o700); err != nil {
		return errors.New("restore target appeared during restore")
	}
	if err := installDirectoryContents(stagePath, absolute); err != nil {
		return errors.New("cannot install restored data without overwriting files")
	}
	return nil
}

func cleanRestoreStaging(stateDir string) error {
	entries, err := os.ReadDir(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("cannot inspect Hikae restore state")
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "hikae-restore-") {
			if err := staging.RemoveAll(filepath.Join(stateDir, entry.Name())); err != nil {
				return errors.New("cannot remove interrupted restore data")
			}
		}
	}
	return nil
}

func installDirectoryContents(source, target string) error {
	// Entries are moved out of the staged directory, which may be read-only.
	// The caller has already recorded the mode to give the target.
	if err := os.Chmod(source, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := installWithoutOverwrite(filepath.Join(source, entry.Name()), filepath.Join(target, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func installWithoutOverwrite(source, target string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		link, err := os.Readlink(source)
		if err != nil {
			return err
		}
		if err := os.Symlink(link, target); err != nil {
			return err
		}
		return os.Remove(source)
	case info.IsDir():
		if err := os.Mkdir(target, 0o700); err != nil {
			return err
		}
		if err := installDirectoryContents(source, target); err != nil {
			return err
		}
		if err := os.Chmod(target, info.Mode().Perm()); err != nil {
			return err
		}
		if err := os.Chtimes(target, info.ModTime(), info.ModTime()); err != nil {
			return err
		}
		return os.Remove(source)
	case info.Mode().IsRegular():
		if err := os.Link(source, target); err == nil {
			return os.Remove(source)
		}
		input, err := os.Open(source)
		if err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			_ = input.Close()
			return err
		}
		_, copyErr := io.Copy(output, input)
		inputErr, outputErr := input.Close(), output.Close()
		if copyErr != nil || inputErr != nil || outputErr != nil {
			_ = os.Remove(target)
			return errors.New("cannot copy restored file")
		}
		if err := os.Chmod(target, info.Mode().Perm()); err != nil {
			return err
		}
		if err := os.Chtimes(target, info.ModTime(), info.ModTime()); err != nil {
			return err
		}
		return os.Remove(source)
	default:
		return errors.New("unsupported restored file type")
	}
}

func ensureEmptyTarget(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("cannot inspect restore target")
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("restore target must be a directory")
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return errors.New("cannot inspect restore target")
	}
	if len(entries) != 0 {
		return errors.New("restore target is not empty")
	}
	return nil
}
