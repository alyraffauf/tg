package app

import (
	"path/filepath"
	"syscall"
	"testing"
)

func TestReadMarkdownImageRejectsFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "image.png")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readMarkdownImage(path); err == nil {
		t.Fatal("accepted a named pipe as an image")
	}
}
