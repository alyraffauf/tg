package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/charmbracelet/x/editor"
	"github.com/spf13/cobra"
)

const (
	editorBytesPerMiB  = 1 << 20
	maxEditorDraftSize = 100 * editorBytesPerMiB
)

type editedDraft struct {
	Contents string
	Path     string
}

// editorOutputWriter selects the output stream for interactive editor UI so
// structured stdout (--json/--markdown) and redirected stdout are never
// corrupted by terminal editor escapes.
func editorOutputWriter(cmd *cobra.Command) io.Writer {
	if cmd == nil {
		return io.Discard
	}
	jsonOut, _ := cmd.Flags().GetBool("json")
	mdOut, _ := cmd.Flags().GetBool("markdown")
	if jsonOut || mdOut {
		return cmd.ErrOrStderr()
	}
	if isTerminalWriter(cmd.OutOrStdout()) {
		return cmd.OutOrStdout()
	}
	return cmd.ErrOrStderr()
}

func editDraft(ctx context.Context, kind, pattern, template string, input io.Reader, output, errorOutput io.Writer) (editedDraft, error) {
	spec, _, err := resolveEditorSetting(configRawValue{}, flagSettings{})
	if err != nil {
		return editedDraft{}, fmt.Errorf("open %s editor: %w", kind, err)
	}
	return editDraftWithEditor(ctx, spec, kind, pattern, template, input, output, errorOutput)
}

func editDraftWithEditor(ctx context.Context, spec programSpec, kind, pattern, template string, input io.Reader, output, errorOutput io.Writer) (editedDraft, error) {
	file, err := os.CreateTemp("", pattern)
	if err != nil {
		return editedDraft{}, fmt.Errorf("create %s draft: %w", kind, err)
	}
	path := file.Name()
	if _, err = file.WriteString(template); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return editedDraft{}, fmt.Errorf("write %s draft: %w", kind, err)
	}
	if err = file.Close(); err != nil {
		_ = os.Remove(path)
		return editedDraft{}, fmt.Errorf("close %s draft: %w", kind, err)
	}

	command, err := editorCommandContext(ctx, spec, path)
	if err != nil {
		_ = os.Remove(path)
		return editedDraft{}, fmt.Errorf("open %s editor: %w", kind, err)
	}
	command.Stdin = input
	command.Stdout = output
	command.Stderr = errorOutput
	if err = command.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(path)
			return editedDraft{}, fmt.Errorf("run %s editor: %w (configure an editor with --editor, TG_EDITOR, editor in config.toml, VISUAL, or EDITOR)", kind, err)
		}
		return editedDraft{}, fmt.Errorf("run %s editor: %w; draft saved to %s", kind, err, path)
	}

	contents, err := readDraftContents(path, kind, maxEditorDraftSize)
	if err != nil {
		return editedDraft{}, err
	}
	return editedDraft{Contents: contents, Path: path}, nil
}

func editorCommandContext(ctx context.Context, spec programSpec, path string) (*exec.Cmd, error) {
	if os.Getenv("SNAP_REVISION") != "" {
		return editor.CommandContext(ctx, "tg", path)
	}
	if !spec.isEmpty() {
		return spec.commandContext(ctx, path), nil
	}
	return editor.CommandContext(ctx, "tg", path)
}

func readDraftContents(path, kind string, sizeMax int64) (string, error) {
	//nolint:gosec // reads temporary draft file created by tg for $EDITOR
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("read %s draft: %w; draft saved to %s", kind, err, path)
	}
	defer func() { _ = file.Close() }()

	contents, err := io.ReadAll(io.LimitReader(file, sizeMax+1))
	if err != nil {
		return "", fmt.Errorf("read %s draft: %w; draft saved to %s", kind, err, path)
	}
	if int64(len(contents)) > sizeMax {
		return "", fmt.Errorf("read %s draft: contents exceed the %d MiB limit; draft saved to %s", kind, sizeMax/editorBytesPerMiB, path)
	}
	return string(contents), nil
}

func removeDraft(path, kind string, errorOutput io.Writer) {
	if err := os.Remove(path); err != nil {
		_, _ = fmt.Fprintf(errorOutput, "warning: remove %s draft %s: %v\n", kind, path, err)
	}
}
