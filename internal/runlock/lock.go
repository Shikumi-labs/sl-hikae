package runlock

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

var ErrAlreadyRunning = errors.New("another Hikae run is active on this machine")

func Acquire(stateDir string) (func(), error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, errors.New("cannot create Hikae state directory")
	}
	path := filepath.Join(stateDir, "run.lock")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, errors.New("cannot open Hikae run lock")
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if err == syscall.EWOULDBLOCK || err == syscall.EAGAIN {
			return nil, ErrAlreadyRunning
		}
		return nil, errors.New("cannot acquire Hikae run lock")
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
	}, nil
}
