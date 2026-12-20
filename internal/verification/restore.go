package verification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
	"github.com/Shikumi-labs/sl-hikae/internal/source"
	"github.com/Shikumi-labs/sl-hikae/internal/staging"
)

type snapshot struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	StartTime   string `json:"startTime"`
	Stats       struct {
		TotalSize   int64 `json:"totalSize"`
		FileCount   int64 `json:"fileCount"`
		CachedFiles int64 `json:"cachedFiles"`
	} `json:"stats"`
	RootEntry struct {
		Summary struct {
			Size     int64 `json:"size"`
			Files    int64 `json:"files"`
			Symlinks int64 `json:"symlinks"`
		} `json:"summ"`
	} `json:"rootEntry"`
}

type Result struct {
	Snapshot string   `json:"snapshot"`
	Checks   []string `json:"checks"`
}

// RestoreLatest restores a source to a fresh directory with an empty Kopia cache
// and verifies the restored bytes by source type. The result contains only safe
// proof data; callers decide how and where to persist it.
func RestoreLatest(ctx context.Context, runner *kopia.Runner, src config.Source, tempRoot string) (result Result, err error) {
	list, err := runner.Run(ctx, "snapshot", "list", "--json")
	if err != nil {
		return result, fmt.Errorf("cannot list snapshots for source %q: %w", src.Name, err)
	}
	var snapshots []snapshot
	if err := json.Unmarshal([]byte(list), &snapshots); err != nil {
		return result, errors.New("Kopia returned invalid snapshot metadata")
	}
	var latest *snapshot
	for i := range snapshots {
		if snapshots[i].Description != src.Name {
			continue
		}
		if latest == nil || snapshots[i].StartTime > latest.StartTime {
			latest = &snapshots[i]
		}
	}
	if latest == nil {
		return result, fmt.Errorf("no snapshot exists for source %q", src.Name)
	}
	result.Snapshot = latest.ID
	target, err := os.MkdirTemp(tempRoot, "hikae-restore-")
	if err != nil {
		return result, errors.New("cannot create temporary restore directory")
	}
	defer func() {
		if removeErr := staging.RemoveAll(target); removeErr != nil && err == nil {
			err = errors.New("cannot remove temporary restore directory")
		}
	}()
	cache, err := os.MkdirTemp(tempRoot, "hikae-empty-cache-")
	if err != nil {
		return result, errors.New("cannot create temporary empty Kopia cache")
	}
	defer func() { _ = os.RemoveAll(cache) }()
	oldCache := runner.CacheDir
	runner.CacheDir = cache
	defer func() { runner.CacheDir = oldCache }()
	restoreTarget := target
	if src.Type == "file" || src.Type == "sqlite" {
		name := filepath.Base(src.Path)
		if src.Type == "sqlite" {
			name = src.Name + ".sqlite"
		}
		restoreTarget = filepath.Join(target, name)
	}
	if _, err := runner.Run(ctx, "snapshot", "restore", latest.ID, restoreTarget); err != nil {
		return result, fmt.Errorf("restore of source %q failed: %w", src.Name, err)
	}
	result.Checks = append(result.Checks, "restore-from-empty-cache")
	switch src.Type {
	case "file", "directory", "volume":
		count, size, symlinks, err := treeStats(target)
		if err != nil {
			return result, fmt.Errorf("cannot inspect restored source %q: %w", src.Name, err)
		}
		wantFiles := latest.Stats.FileCount + latest.Stats.CachedFiles
		wantSize := latest.Stats.TotalSize
		wantSymlinks := latest.RootEntry.Summary.Symlinks
		if (src.Type == "directory" || src.Type == "volume") && latest.RootEntry.Summary.Files+wantSymlinks > 0 {
			wantFiles = latest.RootEntry.Summary.Files
			wantSize = latest.RootEntry.Summary.Size
		}
		if count != wantFiles || size != wantSize || symlinks != wantSymlinks {
			return result, fmt.Errorf("restored source %q differs from snapshot: got %d files/%d bytes/%d symlinks, want %d files/%d bytes/%d symlinks", src.Name, count, size, symlinks, wantFiles, wantSize, wantSymlinks)
		}
		result.Checks = append(result.Checks, "file-count-and-size")
	case "sqlite":
		entries, err := os.ReadDir(target)
		if err != nil {
			return result, errors.New("cannot inspect restored SQLite source")
		}
		checked := false
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sqlite") {
				continue
			}
			if err := source.CheckSQLiteIntegrity(ctx, filepath.Join(target, entry.Name())); err != nil {
				return result, fmt.Errorf("restored SQLite source %q failed integrity_check", src.Name)
			}
			checked = true
		}
		if !checked {
			return result, errors.New("restored SQLite snapshot contains no database")
		}
		result.Checks = append(result.Checks, "sqlite-integrity-check")
		if src.Verify != nil {
			if err := source.CheckSQLiteQueries(ctx, filepath.Join(target, src.Name+".sqlite"), src.Verify.Queries); err != nil {
				return result, err
			}
			for _, query := range src.Verify.Queries {
				result.Checks = append(result.Checks, "query:"+query.Name)
			}
		}
	default:
		return result, fmt.Errorf("restore verification does not support source type %q", src.Type)
	}
	return result, nil
}

func treeStats(root string) (int64, int64, int64, error) {
	var count, total, symlinks int64
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			symlinks++
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		count++
		total += info.Size()
		return nil
	})
	return count, total, symlinks, err
}
