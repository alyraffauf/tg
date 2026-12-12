// Package gitutil runs local git commands and parses Tangled repository remotes.
package gitutil

import (
	"context"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// Client runs git commands with configurable output sinks.
type Client struct {
	Stdout io.Writer
	Stderr io.Writer
}

// NewClient returns a git client connected to the supplied output sinks.
// Nil sinks discard command output.
func NewClient(stdout, stderr io.Writer) *Client {
	return &Client{Stdout: stdout, Stderr: stderr}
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

// run executes a command in the foreground, connected to the client's sinks.
func (c *Client) run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // executes git subprocess with validated arguments
	cmd.Stdout, cmd.Stderr = c.writers()
	return cmd.Run()
}

func (c *Client) runWithEnv(ctx context.Context, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // executes git subprocess with validated arguments
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = c.writers()
	return cmd.Run()
}

func (c *Client) runInWithEnv(ctx context.Context, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // executes git subprocess with validated arguments
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = c.writers()
	return cmd.Run()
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

// runIn is like run but sets the working directory to dir.
func (c *Client) runIn(ctx context.Context, dir, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // executes git subprocess with validated arguments
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = c.writers()
	return cmd.Run()
}

var defaultClient = NewClient(nil, nil)
