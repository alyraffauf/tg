//go:build !unix

package base16

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

func openRegularFileNoBlock(path string) (fs.File, error) {
	dir, name := os.DirFS(filepath.Dir(path)), filepath.Base(path)
	info, err := fs.Stat(dir, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	file, err := dir.Open(name)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		_ = file.Close()
		return nil, errors.New("theme file changed before opening")
	}
	return file, nil
}
