// Package fsutil provides cross-platform filesystem locking and durability helpers.
package fsutil

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// TryLock obtains an exclusive process lock. The OS releases it on process exit.
func TryLock(path string) (*os.File, error) {
	return lock(path, windows.LOCKFILE_FAIL_IMMEDIATELY)
}

// Lock waits for an exclusive lock, which is released when the file is closed.
func Lock(path string) (*os.File, error) {
	return lock(path, 0)
}

func lock(path string, flags uint32) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // lock path is selected by callers within application state directories
	if err != nil {
		return nil, err
	}
	if err = windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|flags, 0, 1, 0, &windows.Overlapped{}); err != nil {
		_ = file.Close()
		if flags != 0 {
			return nil, fmt.Errorf("watch session busy: %w", err)
		}
		return nil, fmt.Errorf("lock %q: %w", path, err)
	}
	return file, nil
}
