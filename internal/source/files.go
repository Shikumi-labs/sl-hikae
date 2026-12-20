package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
)

// CaptureFiles runs hooks and snapshots file and directory sources one at a time.
// It returns one result per source so a failure does not prevent other sources running.
func CaptureFiles(ctx context.Context, sources []config.Source, runner *kopia.Runner, stdout, stderr io.Writer) map[string]error {
	results := make(map[string]error)
	for _, src := range sources {
		if src.Type != "file" && src.Type != "directory" && src.Type != "volume" {
			continue
		}
		if src.Type == "volume" {
			src.Exclude = volumeExcludes(src, sources)
		}
		err := captureFile(ctx, src, runner)
		results[src.Name] = err
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "source %s: %v\n", src.Name, err)
		} else {
			_, _ = fmt.Fprintf(stdout, "source %s: backup complete\n", src.Name)
		}
	}
	return results
}

// volumeExcludes returns root-anchored Kopia patterns for SQLite databases
// represented by their own source, including SQLite's adjacent WAL files.
func volumeExcludes(volume config.Source, sources []config.Source) []string {
	patterns := append([]string(nil), volume.Exclude...)
	root := filepath.Clean(volume.Path)
	for _, source := range sources {
		if source.Type != "sqlite" {
			continue
		}
		rel, err := filepath.Rel(root, filepath.Clean(source.Path))
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		anchored := "/" + filepath.ToSlash(rel)
		patterns = append(patterns, anchored, anchored+"-wal", anchored+"-shm")
	}
	return patterns
}

func captureFile(ctx context.Context, src config.Source, runner *kopia.Runner) (captureErr error) {
	defer func() {
		if err := runHook(ctx, src.After); err != nil {
			if captureErr == nil {
				captureErr = errors.New("after hook failed")
			} else {
				captureErr = fmt.Errorf("%v; after hook failed", captureErr)
			}
		}
	}()
	if err := runHook(ctx, src.Before); err != nil {
		return errors.New("before hook failed")
	}

	info, err := os.Stat(src.Path)
	if err != nil {
		return fmt.Errorf("cannot read %q: %w", src.Path, err)
	}
	if src.Type == "file" && !info.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", src.Path)
	}
	if (src.Type == "directory" || src.Type == "volume") && !info.IsDir() {
		return fmt.Errorf("%q is not a directory", src.Path)
	}
	if err := setExcludes(ctx, src, runner); err != nil {
		return err
	}
	args := []string{"snapshot", "create", "--fail-fast", "--json", "--description=" + src.Name, src.Path}
	if _, err := runner.Run(ctx, args...); err != nil {
		return fmt.Errorf("snapshot of %q failed: %w", src.Path, err)
	}
	return nil
}

func setExcludes(ctx context.Context, src config.Source, runner *kopia.Runner) error {
	if _, err := runner.Run(ctx, "policy", "set", "--clear-ignore", src.Path); err != nil {
		return fmt.Errorf("cannot clear excludes for %q: %w", src.Path, err)
	}
	if len(src.Exclude) == 0 {
		return nil
	}
	args := []string{"policy", "set"}
	for _, pattern := range src.Exclude {
		if strings.TrimSpace(pattern) == "" || strings.HasPrefix(pattern, "-") {
			return errors.New("source exclude pattern is invalid")
		}
		args = append(args, "--add-ignore="+pattern)
	}
	args = append(args, src.Path)
	if _, err := runner.Run(ctx, args...); err != nil {
		return fmt.Errorf("cannot configure excludes for %q: %w", src.Path, err)
	}
	return nil
}

func runHook(ctx context.Context, command []string) error {
	if len(command) == 0 {
		return nil
	}
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Env = os.Environ()
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return errors.New("hook command failed")
	}
	return nil
}
