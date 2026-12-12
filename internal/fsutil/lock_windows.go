// Package fsutil provides cross-platform filesystem locking and durability helpers.
package fsutil

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// TryLock obtains an exclusive process lock. The OS releases it on process exit.
func TryLock(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // lock path is selected by callers within application state directories
	if err != nil {
		return nil, err
	}
	if err = windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{}); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("watch session busy: %w", err)
	}
	return file, nil
}
