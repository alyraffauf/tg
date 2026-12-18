//go:build !windows

// Package fsutil provides cross-platform filesystem locking and durability helpers.
package fsutil

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// TryLock obtains an exclusive process lock. The OS releases it on process exit.
func TryLock(path string) (*os.File, error) {
	return lock(path, unix.LOCK_NB)
}

// Lock waits for an exclusive lock, which is released when the file is closed.
func Lock(path string) (*os.File, error) {
	return lock(path, 0)
}

func lock(path string, flags int) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // lock path is selected by callers within application state directories
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(file.Fd()), unix.LOCK_EX|flags); err != nil {
		_ = file.Close()
		if flags != 0 {
			return nil, fmt.Errorf("watch session busy: %w", err)
		}
		return nil, fmt.Errorf("lock %q: %w", path, err)
	}
	return file, nil
}
