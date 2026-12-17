package app

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/alyraffauf/tg"
	"github.com/alyraffauf/tg/internal/fsutil"
)

const (
	skillName     = "tg"
	skillFileName = "SKILL.md"
)

// SkillShow returns the bundled agent skill content for this version of tg.
func (s *Service) SkillShow(version string) *SkillShowResult {
	return &SkillShowResult{
		Name:    skillName,
		Version: version,
		Content: tg.SkillMarkdown,
	}
}

// SkillPath writes the bundled agent skill for this version of tg to disk and
// returns its path.
func (s *Service) SkillPath(version string) (*SkillPathResult, error) {
	dir, err := s.skillDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, skillFileName)
	if err := writeSkillFileAtomic(dir, path, []byte(tg.SkillMarkdown)); err != nil {
		return nil, err
	}
	return &SkillPathResult{
		Name:    skillName,
		Version: version,
		Path:    path,
	}, nil
}

func (s *Service) skillDir() (string, error) {
	if s != nil && s.skillDirectory != "" {
		return filepath.Clean(s.skillDirectory), nil
	}
	root := os.Getenv("XDG_DATA_HOME")
	if root == "" || !filepath.IsAbs(root) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("locate home directory: %w", err)
		}
		if !filepath.IsAbs(home) {
			return "", fmt.Errorf("home directory %q is not an absolute path", home)
		}
		root = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(root, "tg", "skills", skillName), nil
}

func writeSkillFileAtomic(dir, path string, content []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create skill directory: %w", err)
	}
	file, err := os.CreateTemp(dir, ".SKILL.md-*")
	if err != nil {
		return fmt.Errorf("create temporary skill file: %w", err)
	}
	temporary := file.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(temporary)
		}
	}()
	if err = file.Chmod(0o600); err != nil {
		_ = file.Close()
		return fmt.Errorf("set skill file permissions: %w", err)
	}
	if _, err = file.Write(content); err != nil {
		_ = file.Close()
		return fmt.Errorf("write skill file: %w", err)
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync skill file: %w", err)
	}
	if err = file.Close(); err != nil {
		return fmt.Errorf("close skill file: %w", err)
	}
	if err = replaceSkillFile(temporary, path); err != nil {
		return fmt.Errorf("replace skill file: %w", err)
	}
	cleanup = false
	if err = fsutil.SyncDir(dir); err != nil {
		return fmt.Errorf("sync skill directory: %w", err)
	}
	return nil
}
