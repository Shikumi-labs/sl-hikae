package staging

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

var stableName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Run owns a private temporary directory that is removed when closed.
type Run struct {
	Path string
}

// New clears abandoned staged data from the prior process and creates a fresh run directory.
func New(stateDir string) (*Run, error) {
	root := filepath.Join(stateDir, "staging")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, errors.New("cannot create private staging directory")
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, errors.New("cannot secure private staging directory")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, errors.New("cannot inspect private staging directory")
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
			return nil, errors.New("cannot remove abandoned staged data")
		}
	}
	dir, err := os.MkdirTemp(root, "run-")
	if err != nil {
		return nil, errors.New("cannot create staged run directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, errors.New("cannot secure staged run directory")
	}
	return &Run{Path: dir}, nil
}

// NewNamed creates a stable source path so Kopia retention tracks staged sources across runs.
func NewNamed(stateDir, name string) (*Run, error) {
	if !stableName.MatchString(name) {
		return nil, errors.New("invalid staging source name")
	}
	root := filepath.Join(stateDir, "staging")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, errors.New("cannot create private staging directory")
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, errors.New("cannot secure private staging directory")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, errors.New("cannot inspect private staging directory")
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
			return nil, errors.New("cannot remove abandoned staged data")
		}
	}
	path := filepath.Join(root, name)
	if err := os.Mkdir(path, 0o700); err != nil {
		return nil, errors.New("cannot create staged source directory")
	}
	return &Run{Path: path}, nil
}

func (r *Run) Close() error {
	if r == nil || r.Path == "" {
		return nil
	}
	err := os.RemoveAll(r.Path)
	r.Path = ""
	if err != nil {
		return errors.New("cannot remove staged data")
	}
	return nil
}
