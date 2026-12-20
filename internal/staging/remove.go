package staging

import (
	"io/fs"
	"os"
	"path/filepath"
)

// RemoveAll removes a tree of restored data. A restore keeps the source's
// permissions, so read-only directories are made writable first; symlinks are
// never followed.
func RemoveAll(path string) error {
	_ = filepath.WalkDir(path, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr == nil && entry.IsDir() {
			_ = os.Chmod(current, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}
