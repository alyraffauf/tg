//go:build !windows

package backend

import (
	"os"
)

func replaceSkillFile(source, destination string) error {
	return os.Rename(source, destination)
}
