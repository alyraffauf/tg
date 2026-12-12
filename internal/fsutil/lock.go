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
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // lock path is selected by callers within application state directories
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("watch session busy: %w", err)
	}
	return file, nil
}
