package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"unicode/utf8"

	xterm "github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

var readPasswordInput = readHiddenPassword

func readHiddenPassword(input io.Reader) ([]byte, error) {
	file, ok := input.(*os.File)
	if !ok {
		return nil, errors.New("hidden prompt requires a terminal")
	}
	fd := file.Fd()
	oldState, stateErr := xterm.GetState(fd)
	if stateErr == nil {
		defer func() { _ = xterm.Restore(fd, oldState) }()
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)

	type passwordResult struct {
		raw []byte
		err error
	}
	resCh := make(chan passwordResult, 1)
	go func() {
		raw, err := xterm.ReadPassword(fd)
		resCh <- passwordResult{raw: raw, err: err}
	}()

	select {
	case <-sigCh:
		if stateErr == nil {
			_ = xterm.Restore(fd, oldState)
		}
		return nil, errors.New("interrupted")
	case res := <-resCh:
		return res.raw, res.err
	}
}

type secretAddService interface {
	cwdTargetResolver
	AddSecret(context.Context, app.Target, string, string) (*app.SecretAddResult, error)
}

func newSecretAddCommand(service secretAddService) *cobra.Command {
	var repository string
	var valueFlag string
	command := &cobra.Command{
		Use:   "add <key>",
		Short: "Add a CI secret",
		Long: `Add a write-only CI secret to a repository's spindle.

The value comes from --value or standard input. On a terminal, tg prompts for
the value without echoing it. When piping stdin, a single trailing newline
(\n or \r\n) is stripped so "echo token | tg secret add DEPLOY_TOKEN" stores
"token" without a trailing newline.

Secrets are immutable: delete and add the secret again to rotate its value.
Without --repo, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightDynamicTemplate(cmd, &app.SecretAddResult{}); err != nil {
				return err
			}
			key := args[0]
			if err := app.ValidateSecretKey(key); err != nil {
				return err
			}
			target, err := resolveTargetFlag(cmd.Context(), repository, service)
			if err != nil {
				return err
			}
			value, err := readSecretValue(cmd, key, valueFlag)
			if err != nil {
				return err
			}
			result, err := service.AddSecret(cmd.Context(), target, key, value)
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(result *app.SecretAddResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Added secret %s.\n", result.Key)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repo DID")
	command.Flags().StringVar(&valueFlag, "value", "", "Secret value (other local processes may see command arguments; prefer stdin or the hidden prompt)")
	return command
}

func readSecretValue(cmd *cobra.Command, key, valueFlag string) (string, error) {
	if cmd.Flags().Changed("value") {
		if err := app.ValidateSecretValue(valueFlag); err != nil {
			return "", err
		}
		return valueFlag, nil
	}
	input := cmd.InOrStdin()
	if isTerminalInput(input) {
		return readPromptSecretValue(input, cmd.ErrOrStderr(), key)
	}
	return readPipedSecretValue(input)
}

func readPromptSecretValue(input io.Reader, errOut io.Writer, key string) (string, error) {
	_, _ = fmt.Fprintf(errOut, "Secret value for %s: ", sanitizeTerminalText(key))
	raw, err := readPasswordInput(input)
	_, _ = fmt.Fprintln(errOut)
	defer clear(raw)
	if err != nil {
		return "", fmt.Errorf("read secret value: %w", err)
	}
	raw = bytes.TrimSuffix(raw, []byte("\r"))
	return validateSecretBytes(raw)
}

func readPipedSecretValue(input io.Reader) (string, error) {
	// Read up to MaxSecretValueBytes + 3 so a max-length value followed by \r\n
	// fits completely while any oversized payload is detected without unbounded reads.
	raw, err := io.ReadAll(io.LimitReader(input, app.MaxSecretValueBytes+3))
	defer clear(raw)
	if err != nil {
		return "", fmt.Errorf("read secret value from stdin: %w", err)
	}
	if trimmed, ok := bytes.CutSuffix(raw, []byte("\r\n")); ok {
		raw = trimmed
	} else {
		raw = bytes.TrimSuffix(raw, []byte("\n"))
	}
	return validateSecretBytes(raw)
}

func validateSecretBytes(raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", errors.New("secret value cannot be empty")
	}
	if len(raw) > app.MaxSecretValueBytes {
		return "", fmt.Errorf("secret value exceeds maximum length of %d bytes", app.MaxSecretValueBytes)
	}
	if !utf8.Valid(raw) {
		return "", errors.New("secret value must be valid UTF-8")
	}
	value := string(raw)
	if err := app.ValidateSecretValue(value); err != nil {
		return "", err
	}
	return value, nil
}
