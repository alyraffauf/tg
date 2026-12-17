//go:build !windows

package app

import "os"

func replaceSkillFile(source, destination string) error {
	return os.Rename(source, destination)
}
