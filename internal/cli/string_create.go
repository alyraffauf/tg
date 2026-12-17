package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	xterm "github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

const bytesPerMiB = 1 << 20

// maxStringContents caps string contents at 100 MiB, a client-side sanity
// limit for a text record.
const maxStringContents = 100 * bytesPerMiB

var isTerminalInput = func(input io.Reader) bool {
	file, ok := input.(*os.File)
	return ok && xterm.IsTerminal(file.Fd())
}

type stringCreateService interface {
	CreateString(context.Context, app.CreateStringInput) (*app.CreatedRecordResult, error)
}

func newStringCreateCommand(service stringCreateService) *cobra.Command {
	var description, filenameFlag string

	command := &cobra.Command{
		Use:   "create [<file>]",
		Short: "Create a string",
		Long: `Create a string from a file, standard input, or your configured editor.

Pass a file to read it. Pass "-" to read standard input. Without a file, tg
opens your configured editor (editor config, TG_EDITOR, VISUAL, or EDITOR)
when run interactively and otherwise reads standard input. Set --non-interactive
or TG_INTERACTIVE=never to disable opening an editor.

When reading from standard input or an editor, set --filename. Contents must be
valid UTF-8 and no larger than 100 MiB. Run "tg auth login" first.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotCreated); err != nil {
				return err
			}
			contents, filename, draftPath, canceled, err := loadStringInput(cmd, args, filenameFlag)
			if err != nil {
				return wrapDraftError(err, draftPath)
			}
			if canceled {
				return nil
			}

			result, err := service.CreateString(cmd.Context(), app.CreateStringInput{
				Filename:    filename,
				Description: description,
				Contents:    contents,
			})
			if err != nil {
				return wrapDraftError(err, draftPath)
			}
			if draftPath != "" {
				removeDraft(draftPath, "string", commandWarningWriter(cmd))
			}
			setTemplateMeta(cmd, templateMeta{writeKind: "string", writeAction: "created", writeName: filename})
			return outputStatus(cmd, result, func(result *app.CreatedRecordResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created string %s\n", result.URI)
			})
		},
	}
	command.Flags().StringVarP(&description, "description", "d", "", "String description")
	command.Flags().StringVarP(&filenameFlag, "filename", "f", "", "Filename (default: source file's name)")
	return command
}

func loadStringInput(cmd *cobra.Command, args []string, filenameFlag string) (contents, filename, draftPath string, canceled bool, err error) {
	input := cmd.InOrStdin()
	if len(args) == 0 {
		ui := uiSettingsFromCommand(cmd)
		switch ui.Interactive {
		case interactiveAlways:
			return editStringInput(cmd, filenameFlag)
		case interactiveNever:
			if isTerminalInput(input) {
				return "", "", "", false, errors.New("cannot open editor in non-interactive mode; pass a file path or pipe contents via standard input")
			}
		case interactiveAuto:
			if isTerminalInput(input) {
				if err = requireInteractiveEditor(cmd, "pass a file path or pipe contents via standard input"); err != nil {
					return "", "", "", false, err
				}
				return editStringInput(cmd, filenameFlag)
			}
		}
	}
	contents, filename, err = stringContents(input, args, filenameFlag)
	return contents, filename, "", false, err
}

func editStringInput(cmd *cobra.Command, filenameFlag string) (contents, filename, draftPath string, canceled bool, err error) {
	if filenameFlag == "" {
		return "", "", "", false, errors.New("provide --filename when composing in an editor")
	}
	ui := uiSettingsFromCommand(cmd)
	draft, err := editDraftWithEditor(cmd.Context(), ui.Editor, "string", "tg-string-*", "", cmd.InOrStdin(), editorOutputWriter(cmd), cmd.ErrOrStderr())
	if err != nil {
		return "", "", "", false, err
	}
	if draft.Contents == "" {
		removeDraft(draft.Path, "string", commandWarningWriter(cmd))
		if !isQuiet(cmd) {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "String creation canceled.")
		}
		return "", "", "", true, nil
	}
	contents, filename, err = validateStringContents(draft.Contents, filenameFlag)
	return contents, filename, draft.Path, false, err
}

func wrapDraftError(err error, draftPath string) error {
	if draftPath != "" {
		return fmt.Errorf("%w; draft saved to %s", err, draftPath)
	}
	return err
}

// stringContents reads string contents from the file named in args (or stdin
// when absent or "-") and resolves the filename: the flag wins, then the
// file's basename. Contents must be non-empty, valid UTF-8, and within
// maxStringContents.
func stringContents(stdin io.Reader, args []string, filenameFlag string) (contents, filename string, err error) {
	if len(args) == 0 || args[0] == "-" {
		if filenameFlag == "" {
			return "", "", errors.New("provide --filename when reading from standard input")
		}
		data, err := io.ReadAll(io.LimitReader(stdin, maxStringContents+1))
		if err != nil {
			return "", "", fmt.Errorf("read standard input: %w", err)
		}
		contents, filename = string(data), filenameFlag
	} else {
		source, err := os.Open(args[0])
		if err != nil {
			return "", "", fmt.Errorf("open file %q: %w", args[0], err)
		}
		defer func() { _ = source.Close() }()
		data, err := io.ReadAll(io.LimitReader(source, maxStringContents+1))
		if err != nil {
			return "", "", fmt.Errorf("read file %q: %w", args[0], err)
		}
		contents, filename = string(data), filenameFlag
		if filename == "" {
			filename = filepath.Base(args[0])
		}
	}

	return validateStringContents(contents, filename)
}

func validateStringContents(contents, filename string) (string, string, error) {
	if contents == "" {
		return "", "", errors.New("contents must not be empty")
	}
	if len(contents) > maxStringContents {
		return "", "", fmt.Errorf("contents exceed the %d MiB limit", maxStringContents/bytesPerMiB)
	}
	if !utf8.ValidString(contents) {
		return "", "", errors.New("contents must be valid UTF-8")
	}
	return contents, filename, nil
}
