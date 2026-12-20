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
	if info, err := os.Stat(stateDir); err == nil {
		if owner, ok := info.Sys().(*syscall.Stat_t); ok {
			if err := requireStateOwner(uint32(os.Geteuid()), owner.Uid); err != nil {
				return nil, err
			}
		}
	}
	path := filepath.Join(stateDir, "run.lock")
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, errors.New("cannot open Hikae run lock")
	}
	file := os.NewFile(uintptr(fd), path)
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

func requireStateOwner(effectiveUID, ownerUID uint32) error {
	if effectiveUID == 0 && ownerUID != 0 {
		return errors.New("run Hikae as the owner of its state directory")
	}
	return nil
}
