package app

import (
	"os"
	"path/filepath"

	"github.com/alyraffauf/tg/atproto"
)

// AuthDir returns the directory where file-backed credentials (--insecure) are
// stored, along with whether that directory currently exists on disk.
func (s *Service) AuthDir() (*AuthDirResult, error) {
	dir, err := atproto.CredentialsDir()
	if err != nil {
		return nil, err
	}
	info, statErr := os.Stat(dir)
	exists := statErr == nil && info.IsDir()
	return &AuthDirResult{
		Path:            dir,
		Exists:          exists,
		CredentialsFile: filepath.Join(dir, atproto.CredentialsFileName),
		DefaultStorage:  "keyring",
	}, nil
}
