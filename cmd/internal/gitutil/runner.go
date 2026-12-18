// Package gitutil runs local git commands and parses Tangled repository remotes.
package gitutil

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/alyraffauf/tg/internal/logutil"
)

const maxQuietStderrBytes = 8 << 10

// Client runs git commands with configurable output sinks.
type Client struct {
	// Dir is the default working directory for checkout-local operations.
	Dir    string
	Stdout io.Writer
	Stderr io.Writer
	Logger *slog.Logger
	Quiet  bool
}

// NewClient returns a git client connected to the supplied output sinks.
// Nil sinks discard command output.
func NewClient(stdout, stderr io.Writer) *Client {
	return &Client{Stdout: stdout, Stderr: stderr}
}

func (c *Client) workingDir(dir string) string {
	if dir == "" && c != nil {
		return c.Dir
	}
	return dir
}

func (c *Client) logRun(ctx context.Context, dir, name string, args []string, start time.Time, err error) {
	if c == nil || c.Logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("cmd", name),
		slog.String("args", strings.Join(logutil.RedactArgs(args), " ")),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()),
	}
	if dir != "" {
		attrs = append(attrs, slog.String("dir", dir))
	}
	if err != nil {
		attrs = append(attrs, slog.String("err", logutil.RedactString(err.Error())))
	}
	c.Logger.LogAttrs(ctx, slog.LevelDebug, "git command", attrs...)
}

func (c *Client) writers() (io.Writer, io.Writer) {
	if c == nil {
		return io.Discard, io.Discard
	}
	stdout, stderr := c.Stdout, c.Stderr
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	return stdout, stderr
}

func (c *Client) execCommand(ctx context.Context, dir string, env []string, stdin io.Reader, name string, args ...string) error {
	start := time.Now()
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // executes git subprocess with validated arguments
	cmd.Dir = c.workingDir(dir)
	cmd.Env = env
	cmd.Stdin = stdin
	var captured *boundedBuffer
	if c != nil && c.Quiet {
		captured = &boundedBuffer{limit: maxQuietStderrBytes}
		cmd.Stdout = io.Discard
		cmd.Stderr = captured
	} else {
		cmd.Stdout, cmd.Stderr = c.writers()
	}
	err := cmd.Run()
	if err != nil && captured != nil {
		if detail := formatQuietStderr(captured.Bytes()); detail != "" {
			err = fmt.Errorf("%w: %s", err, detail)
		}
	}
	c.logRun(ctx, dir, name, args, start, err)
	return err
}

func formatQuietStderr(raw []byte) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ""
	}
	return logutil.RedactString(trimmed)
}

type boundedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) <= remaining {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:remaining])
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) Bytes() []byte {
	return b.buf.Bytes()
}

// run executes a command in the foreground, connected to the client's sinks.
func (c *Client) run(ctx context.Context, name string, args ...string) error {
	return c.execCommand(ctx, "", nil, nil, name, args...)
}

func (c *Client) runWithEnv(ctx context.Context, env []string, name string, args ...string) error {
	return c.execCommand(ctx, "", env, nil, name, args...)
}

func (c *Client) runInWithEnv(ctx context.Context, dir string, env []string, name string, args ...string) error {
	return c.execCommand(ctx, dir, env, nil, name, args...)
}

// appendGitConfigEnv adds one ephemeral git config key/value pair via
// GIT_CONFIG_COUNT without modifying .git/config or dropping existing entries.
func appendGitConfigEnv(base []string, key, value string) []string {
	count := 0
	env := make([]string, 0, len(base)+3)
	for _, entry := range base {
		if raw, ok := strings.CutPrefix(entry, "GIT_CONFIG_COUNT="); ok {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				count = parsed
			}
			continue
		}
		env = append(env, entry)
	}
	env = append(env,
		"GIT_CONFIG_COUNT="+strconv.Itoa(count+1),
		"GIT_CONFIG_KEY_"+strconv.Itoa(count)+"="+key,
		"GIT_CONFIG_VALUE_"+strconv.Itoa(count)+"="+value,
	)
	return env
}

// runGitIn runs a git subprocess with working directory set to dir.
func (c *Client) runGitIn(ctx context.Context, dir string, args ...string) error {
	return c.execCommand(ctx, dir, nil, nil, "git", args...)
}

var defaultClient = NewClient(nil, nil)
