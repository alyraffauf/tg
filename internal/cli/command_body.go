package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func commandBody(body, bodyFile string) (string, error) {
	if bodyFile == "" {
		return body, nil
	}
	if body != "" {
		return "", errors.New("--body and --body-file cannot be used together")
	}
	//nolint:gosec // reads user-specified --body-file path
	data, err := os.ReadFile(bodyFile)
	if err != nil {
		return "", fmt.Errorf("read body file: %w", err)
	}
	return string(data), nil
}

func bodyImageDir(bodyFile string) string {
	if bodyFile == "" {
		return ""
	}
	return filepath.Dir(bodyFile)
}
