package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/alyraffauf/tg"
)

func TestSkillShowMatchesEmbeddedRepoSkill(t *testing.T) {
	t.Parallel()

	onDisk, err := os.ReadFile(filepath.Join("..", "..", "SKILL.md"))
	if err != nil {
		t.Fatalf("read repo SKILL.md: %v", err)
	}

	service := &Service{}
	result := service.SkillShow("0.12.0")
	if result.Name != "tg" {
		t.Fatalf("Name = %q, want %q", result.Name, "tg")
	}
	if result.Version != "0.12.0" {
		t.Fatalf("Version = %q, want %q", result.Version, "0.12.0")
	}
	if result.Content != string(onDisk) {
		t.Fatal("SkillShow content does not match repo SKILL.md")
	}
	if !strings.HasPrefix(result.Content, "---\nname: tg\ndescription:") {
		t.Fatalf("SkillShow content missing expected frontmatter: %q", result.Content[:min(len(result.Content), 80)])
	}
}

func TestSkillPathUsesXDGDataHomeAndRefreshesStaleContent(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)

	service := &Service{}
	wantPath := filepath.Join(xdg, "tg", "skills", "tg", "SKILL.md")

	if err := os.MkdirAll(filepath.Dir(wantPath), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(wantPath, []byte("stale skill from older version\n"), 0o600); err != nil {
		t.Fatalf("seed stale skill: %v", err)
	}

	result, err := service.SkillPath("0.12.0")
	if err != nil {
		t.Fatalf("SkillPath() error = %v", err)
	}
	if result.Name != "tg" || result.Version != "0.12.0" {
		t.Fatalf("SkillPath() metadata = %+v", result)
	}
	if result.Path != wantPath {
		t.Fatalf("Path = %q, want %q", result.Path, wantPath)
	}

	got, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("read written skill: %v", err)
	}
	if string(got) != tg.SkillMarkdown {
		t.Fatal("written skill file does not match embedded SKILL.md")
	}

	info, err := os.Stat(result.Path)
	if err != nil {
		t.Fatalf("stat written skill: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", info.Mode().Perm())
	}

	entries, err := os.ReadDir(filepath.Dir(result.Path))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "SKILL.md" {
		t.Fatalf("unexpected directory entries: %+v", entries)
	}
}

func TestSkillPathIgnoresRelativeXDGDataHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", "relative/data")

	service := &Service{}
	result, err := service.SkillPath("0.12.0")
	if err != nil {
		t.Fatalf("SkillPath() error = %v", err)
	}
	wantPath := filepath.Join(home, ".local", "share", "tg", "skills", "tg", "SKILL.md")
	if result.Path != wantPath {
		t.Fatalf("Path = %q, want %q", result.Path, wantPath)
	}
	if !filepath.IsAbs(result.Path) {
		t.Fatalf("Path = %q is not absolute", result.Path)
	}
}

func TestSkillPathRejectsRelativeHomeDirectory(t *testing.T) {
	t.Setenv("HOME", "relative/home")
	t.Setenv("USERPROFILE", "relative/home")
	t.Setenv("XDG_DATA_HOME", "")

	service := &Service{}
	if _, err := service.SkillPath("0.12.0"); err == nil || !strings.Contains(err.Error(), "not an absolute path") {
		t.Fatalf("SkillPath() error = %v, want non-absolute home error", err)
	}
}

func TestSkillPathReplacesSymlinkWithoutModifyingTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test requires Unix symlink permissions")
	}
	t.Parallel()

	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("untouched\n"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	skillPath := filepath.Join(dir, "SKILL.md")
	if err := os.Symlink(outside, skillPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	service := &Service{skillDirectory: dir}
	result, err := service.SkillPath("0.12.0")
	if err != nil {
		t.Fatalf("SkillPath() error = %v", err)
	}
	if result.Path != skillPath {
		t.Fatalf("Path = %q, want %q", result.Path, skillPath)
	}

	outsideData, err := os.ReadFile(outside) //nolint:gosec // reads temp file created in this test
	if err != nil {
		t.Fatalf("read outside file: %v", err)
	}
	if string(outsideData) != "untouched\n" {
		t.Fatalf("outside symlink target was modified: %q", string(outsideData))
	}

	linkInfo, err := os.Lstat(skillPath)
	if err != nil {
		t.Fatalf("lstat skill file: %v", err)
	}
	if linkInfo.Mode()&os.ModeSymlink != 0 {
		t.Fatal("SKILL.md remained a symlink instead of being replaced with a regular file")
	}
}

func TestSkillPathReturnsErrorWhenDestinationIsDirectory(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "SKILL.md"), 0o700); err != nil {
		t.Fatalf("mkdir conflicting dir: %v", err)
	}

	service := &Service{skillDirectory: dir}
	if _, err := service.SkillPath("0.12.0"); err == nil {
		t.Fatal("SkillPath() succeeded when SKILL.md is a directory")
	}
}

func TestSkillPathConcurrentWrites(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	service := &Service{skillDirectory: dir}

	const workers = 8
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			res, err := service.SkillPath("0.12.0")
			if err != nil {
				errs <- err
				return
			}
			got, err := os.ReadFile(res.Path)
			if err != nil {
				errs <- err
				return
			}
			if string(got) != tg.SkillMarkdown {
				errs <- os.ErrInvalid
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent SkillPath() error = %v", err)
	}
}
