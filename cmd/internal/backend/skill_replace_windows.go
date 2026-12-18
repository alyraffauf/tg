//go:build windows

package backend

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func replaceSkillFile(source, destination string) error {
	const maxAttempts = 10
	var err error
	for attempt := range maxAttempts {
		err = os.Rename(source, destination)
		if err == nil {
			return nil
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return err
		}
		if attempt+1 < maxAttempts {
			time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
		}
	}
	return err
}
