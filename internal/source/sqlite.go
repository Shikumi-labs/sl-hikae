package source

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
	"github.com/Shikumi-labs/sl-hikae/internal/staging"
	"modernc.org/sqlite"
)

// CaptureSQLite makes an online copy, checks it, and uploads only the staged copy.
func CaptureSQLite(ctx context.Context, src config.Source, runner *kopia.Runner, stateDir string) (captureErr error) {
	if err := runHook(ctx, src.Before); err != nil {
		captureErr = errors.New("before hook failed")
	} else {
		captureErr = captureSQLite(ctx, src, runner, stateDir)
	}
	if err := runHook(ctx, src.After); err != nil {
		if captureErr == nil {
			captureErr = errors.New("after hook failed")
		} else {
			captureErr = fmt.Errorf("%v; after hook failed", captureErr)
		}
	}
	return captureErr
}

func captureSQLite(ctx context.Context, src config.Source, runner *kopia.Runner, stateDir string) (captureErr error) {
	if info, err := os.Stat(src.Path); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("SQLite source %q is unavailable", src.Path)
	}
	run, err := staging.NewNamed(stateDir, src.Name)
	if err != nil {
		return err
	}
	defer func() {
		if err := run.Close(); err != nil {
			if captureErr == nil {
				captureErr = err
			} else {
				captureErr = fmt.Errorf("%v; staged data cleanup failed", captureErr)
			}
		}
	}()
	copyPath := filepath.Join(run.Path, src.Name+".sqlite")
	if err := backupSQLite(ctx, src.Path, copyPath); err != nil {
		return fmt.Errorf("SQLite backup of %q failed: %w", src.Path, err)
	}
	if err := integrityCheck(ctx, copyPath); err != nil {
		return fmt.Errorf("SQLite copy of %q failed integrity_check: %w", src.Path, err)
	}
	if _, err := runner.Run(ctx, "snapshot", "create", "--fail-fast", "--json", "--description="+src.Name, copyPath); err != nil {
		return fmt.Errorf("SQLite snapshot for %q failed: %w", src.Name, err)
	}
	return nil
}

func backupSQLite(ctx context.Context, source, destination string) error {
	db, err := sql.Open("sqlite", source)
	if err != nil {
		return errors.New("cannot open SQLite source")
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return errors.New("cannot connect to SQLite source")
	}
	defer conn.Close()
	var backup *sqlite.Backup
	if err := conn.Raw(func(raw any) error {
		online, ok := raw.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("SQLite driver does not expose online backup")
		}
		backup, err = online.NewBackup(destination)
		return err
	}); err != nil {
		return errors.New("cannot start SQLite online backup")
	}
	finished := false
	defer func() {
		if !finished {
			_ = backup.Finish()
		}
	}()
	for {
		done, err := backup.Step(256)
		if err == nil && !done {
			break
		}
		if err == nil {
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !strings.Contains(strings.ToLower(err.Error()), "busy") && !strings.Contains(strings.ToLower(err.Error()), "locked") {
				return errors.New("SQLite online backup failed")
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if err := backup.Finish(); err != nil {
		finished = true
		return errors.New("SQLite online backup did not finish")
	}
	finished = true
	return nil
}

func integrityCheck(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return errors.New("cannot open staged SQLite copy")
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return errors.New("SQLite integrity_check could not run")
	}
	if result != "ok" {
		return errors.New("SQLite integrity_check reported corruption")
	}
	return nil
}

// CheckSQLiteIntegrity runs the same integrity check used before backup on a restored copy.
func CheckSQLiteIntegrity(ctx context.Context, path string) error {
	return integrityCheck(ctx, path)
}

// CheckSQLiteQueries runs configured minimum-row checks on a restored copy.
func CheckSQLiteQueries(ctx context.Context, path string, queries []config.Query) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return errors.New("cannot open restored SQLite copy")
	}
	defer db.Close()
	for _, query := range queries {
		rows, err := db.QueryContext(ctx, query.SQL)
		if err != nil {
			return fmt.Errorf("SQLite verification query %q failed", query.Name)
		}
		count := 0
		for rows.Next() {
			count++
		}
		rowsErr := rows.Err()
		closeErr := rows.Close()
		if rowsErr != nil || closeErr != nil {
			return fmt.Errorf("SQLite verification query %q failed", query.Name)
		}
		if count < query.MinRows {
			return fmt.Errorf("SQLite verification query %q returned %d rows; requires %d", query.Name, count, query.MinRows)
		}
	}
	return nil
}
