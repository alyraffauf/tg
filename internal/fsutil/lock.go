//go:build !windows

package fsutil

import (
	"fmt"
	"golang.org/x/sys/unix"
	"os"
)

// TryLock obtains an exclusive process lock. The OS releases it on process exit.
func TryLock(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("watch session busy: %w", err)
	}
	return file, nil
}
