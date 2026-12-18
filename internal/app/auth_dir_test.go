package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuthDir(t *testing.T) {
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)

	service := &Service{}
	wantDir := filepath.Join(dataHome, "tg")
	wantCreds := filepath.Join(wantDir, "credentials.json")

	got, err := service.AuthDir()
	if err != nil {
		t.Fatalf("AuthDir() error = %v", err)
	}
	if got.Path != wantDir {
		t.Fatalf("Path = %q, want %q", got.Path, wantDir)
	}
	if got.CredentialsFile != wantCreds {
		t.Fatalf("CredentialsFile = %q, want %q", got.CredentialsFile, wantCreds)
	}
	if got.DefaultStorage != "keyring" {
		t.Fatalf("DefaultStorage = %q, want %q", got.DefaultStorage, "keyring")
	}
	if got.Exists {
		t.Fatalf("Exists = true before directory creation, want false")
	}
	if _, statErr := os.Stat(wantDir); !os.IsNotExist(statErr) {
		t.Fatalf("AuthDir() created directory unexpectedly: stat err = %v", statErr)
	}

	if err = os.MkdirAll(wantDir, 0o700); err != nil {
		t.Fatalf("create dir: %v", err)
	}
	got, err = service.AuthDir()
	if err != nil {
		t.Fatalf("AuthDir() after mkdir error = %v", err)
	}
	if !got.Exists {
		t.Fatalf("Exists = false after directory creation, want true")
	}
}
