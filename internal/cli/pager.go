package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

const pagerCancelWaitDelay = 500 * time.Millisecond

type terminalBackedWriter interface {
	terminalTarget() io.Writer
}

type terminalBuffer struct {
	bytes.Buffer

	target io.Writer
}

func newTerminalBuffer(target io.Writer) *terminalBuffer {
	return &terminalBuffer{target: target}
}

func (b *terminalBuffer) terminalTarget() io.Writer {
	return b.target
}

func writeDiffOutput(cmd *cobra.Command, patch []byte) error {
	ui := uiSettingsFromCommand(cmd)
	if err := writePaged(cmd.Context(), ui.DiffPager, patch, cmd.OutOrStdout(), cmd.ErrOrStderr()); err != nil {
		return fmt.Errorf("write patch: %w", err)
	}
	return nil
}

func writePaged(ctx context.Context, pager pagerConfig, data []byte, stdout, stderr io.Writer) error {
	if len(data) == 0 {
		return nil
	}
	if !pager.Enabled() || !isTerminalWriter(stdout) {
		_, err := stdout.Write(data)
		return err
	}
	ok, err := runPager(ctx, pager.Program, data, stdout, stderr)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	_, err = stdout.Write(data)
	return err
}

func runPager(ctx context.Context, program programSpec, data []byte, stdout, stderr io.Writer) (bool, error) {
	command := program.commandContext(ctx)
	command.Stdout = stdout
	command.Stderr = stderr
	command.WaitDelay = pagerCancelWaitDelay
	if _, ok := lookupEnv("LESS"); !ok {
		command.Env = append(os.Environ(), "LESS=FRX")
	}

	stdin, err := command.StdinPipe()
	if err != nil {
		renderWarning(stderr, fmt.Sprintf("could not run pager %q: %v", program.String(), err))
		return false, nil
	}
	if err := command.Start(); err != nil {
		_ = stdin.Close()
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		renderWarning(stderr, fmt.Sprintf("could not run pager %q: %v", program.String(), err))
		return false, nil
	}

	closeStdin := sync.OnceValue(stdin.Close)
	stopCancel := context.AfterFunc(ctx, func() { _ = closeStdin() })
	_, writeErr := stdin.Write(data)
	stopCancel()
	closeErr := closeStdin()
	waitErr := command.Wait()

	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if writeErr != nil && !isBrokenPipeError(writeErr) {
		renderWarning(stderr, fmt.Sprintf("pager %q failed, printing directly", program.String()))
		return false, nil
	}
	if closeErr != nil && !isBrokenPipeError(closeErr) {
		renderWarning(stderr, fmt.Sprintf("pager %q failed, printing directly", program.String()))
		return false, nil
	}
	if waitErr != nil {
		renderWarning(stderr, fmt.Sprintf("pager %q failed, printing directly", program.String()))
		//nolint:nilerr // pager failure intentionally falls back to writing directly to stdout
		return false, nil
	}
	return true, nil
}

func isBrokenPipeError(err error) bool {
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, os.ErrClosed)
}
