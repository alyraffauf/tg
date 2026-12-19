//go:build unix

package base16

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLoadFileRejectsFIFOWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "pipe.yaml")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("Mkfifo: %v", err)
	}
	if _, err := LoadFile(fifoPath); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("LoadFile(fifo) error = %v, want regular file error", err)
	}
	if found := DiscoverInDirs([]string{dir}); len(found) != 0 {
		t.Fatalf("DiscoverInDirs(fifo dir) = %+v, want empty", found)
	}
}
