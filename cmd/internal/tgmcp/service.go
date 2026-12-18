package tgmcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

type settings struct {
	flags    termui.FlagSettings
	timeout  time.Duration
	maxBytes int
}

func fromEnv(flags termui.FlagSettings) (settings, error) {
	cfg := settings{timeout: 30 * time.Second, maxBytes: 128 << 20}
	if raw, set := os.LookupEnv("TGMCP_TIMEOUT_SECONDS"); set {
		n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil || math.IsNaN(n) || n <= 0 || n >= float64(math.MaxInt64)/float64(time.Second) {
			return settings{}, errors.New("TGMCP_TIMEOUT_SECONDS must be finite and positive")
		}
		cfg.timeout = max(time.Nanosecond, time.Duration(n*float64(time.Second)))
	}
	if raw, set := os.LookupEnv("TGMCP_MAX_OUTPUT_BYTES"); set {
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || n <= 0 {
			return settings{}, errors.New("TGMCP_MAX_OUTPUT_BYTES must be positive")
		}
		cfg.maxBytes = n
	}
	if accountName := os.Getenv("TGMCP_ACCOUNT"); !flags.AccountSet && accountName != "" {
		flags.Account, flags.AccountSet = accountName, true
	}
	if config := os.Getenv("TGMCP_CONFIG"); !flags.ConfigSet && config != "" {
		flags.ConfigPath, flags.ConfigSet = config, true
	}
	flags.ConfigFiles = append(termui.SplitConfigFileList(os.Getenv("TGMCP_CONFIG_FILES")), flags.ConfigFiles...)
	flags.ConfigOverrides = append(termui.SplitConfigOverrideLines(os.Getenv("TGMCP_CONFIG_ITEMS")), flags.ConfigOverrides...)
	flags.JSONOutput, flags.StructuredOutput = true, true
	flags.UIEnv = map[string]string{"pager": "", "diff-pager": "", "interactive": "never"}
	flags.Color, flags.ColorSet = "never", true
	flags.Hyperlinks, flags.HyperlinksSet = "never", true
	flags.Graphics, flags.GraphicsSet = "none", true
	cfg.flags = flags
	return cfg, nil
}

// Resolve config per call so credentials, pinned accounts, and Git operations
// belong to the requested checkout. Never mutate process state or write to stdout.
func (c *call) configure(ctx context.Context, flags termui.FlagSettings) error {
	if c.has("as_account") {
		// The request selects the effective identity. An inherited --act-as
		// would otherwise sign the operation with the organization's account.
		flags.Account, flags.AccountSet = strings.TrimSpace(c.str("as_account")), true
		flags.ActAs, flags.ActAsSet = "", true
	}
	dir := c.str("working_directory")
	if dir != "" {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return toolErrorf("Working directory %s does not exist. Use an existing checkout or create one with clone_repo.", quoteValue(dir))
		}
		flags.WorkingDirectory = dir
	}
	if c.name == "config_path" {
		c.config.Path, c.config.PathErr = termui.InspectConfigPath(flags)
		return nil
	}
	resolved, err := termui.LoadResolvedConfig(flags)
	if err != nil {
		return err
	}
	c.config = resolved
	c.service, err = c.config.NewService(ctx, backend.Options{WorkingDirectory: dir, Stdout: io.Discard, Stderr: io.Discard})
	if err == nil {
		c.service.Auth.BindAccountForOperation()
	}
	return err
}

const diagnosticLimit = 64 << 10

func diagnostic(s string) string {
	if len(s) > diagnosticLimit {
		return strings.ToValidUTF8(s[:diagnosticLimit], "�") + " [truncated]"
	}
	return s
}

func operationError(path string, err error, partial []byte) error {
	if errors.Is(err, backend.ErrNotAuthenticated) {
		err = errors.New("not logged in; run \"tg auth login\" first")
	}
	msg := diagnostic(err.Error())
	switch {
	case strings.Contains(strings.ToLower(msg), "not logged in"):
		msg += ". Check the account with auth_status or list_accounts. Ask the user to run tg auth login <handle> on the server host."
	case strings.Contains(msg, "repo \"") && strings.Contains(msg, "not found for handle"):
		msg += ". Use search_repos or list_repos to find the handle/repo target."
	}
	if partial != nil {
		msg += "\nPartial tg output. The operation may have succeeded:\n" + diagnostic(string(partial))
	}
	return fmt.Errorf("tg %s: Error: %s", path, msg)
}
