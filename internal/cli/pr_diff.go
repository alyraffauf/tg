package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPRDiffCommand(service *app.Service) *cobra.Command {
	var repository string

	command := &cobra.Command{
		Use:   "diff <record-key|url|at-uri>",
		Short: "Print the latest patch for a pull request",
		Long: `Print the latest unified diff patch for a pull request identified by record key,
Tangled web URL, or at:// URI.

On a terminal, human output is piped through diff-pager (or pager when
diff-pager is unset). Use --diff-pager, TG_DIFF_PAGER, or --no-pager to
control paging.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target, rkey, err := resolveTicketFlag(ctx, repository, args[0], app.TicketKindPull, service)
			if err != nil {
				return err
			}
			patch, err := service.PullPatch(ctx, target, rkey)
			if err != nil {
				return err
			}
			return writePRDiff(cmd, patch.Patch)
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

func writePRDiff(cmd *cobra.Command, patch []byte) error {
	mode, err := resolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if mode.kind != outputHuman {
		var writeErr error
		if outErr := output(cmd, app.PullDiffResult{Patch: string(patch)}, func(diff app.PullDiffResult) {
			if wErr := renderPatchDiff(cmd.OutOrStdout(), []byte(diff.Patch)); wErr != nil {
				writeErr = fmt.Errorf("write patch: %w", wErr)
			}
		}); outErr != nil {
			return outErr
		}
		return writeErr
	}
	ui := uiSettingsFromCommand(cmd)
	if ui.DiffPager.Enabled() && isTerminalWriter(cmd.OutOrStdout()) {
		payload := patch
		if !ui.DiffPagerExplicit {
			buf := newTerminalBuffer(cmd.OutOrStdout())
			if err := renderPatchDiff(buf, patch); err != nil {
				return fmt.Errorf("write patch: %w", err)
			}
			payload = buf.Bytes()
		}
		return writeDiffOutput(cmd, payload)
	}
	if err := renderPatchDiff(cmd.OutOrStdout(), patch); err != nil {
		return fmt.Errorf("write patch: %w", err)
	}
	return nil
}

func renderPatchDiff(writer io.Writer, patch []byte) error {
	caps := detectTerminalCaps(writer)
	if !caps.colorEnabled {
		_, err := writer.Write(patch)
		return err
	}
	theme := newTheme(caps)
	return writeStyledWithCaps(writer, caps, colorizePatchDiff(string(patch), theme))
}

func colorizePatchDiff(raw string, theme uiTheme) string {
	if !theme.caps.colorEnabled || raw == "" {
		return raw
	}
	var out strings.Builder
	out.Grow(len(raw) * 2)
	var state diffColorState
	for raw != "" {
		line, rest, hasNewline := strings.Cut(raw, "\n")
		suffix := ""
		if hasNewline {
			suffix = "\n"
		}
		cr := ""
		if strings.HasSuffix(line, "\r") {
			cr = "\r"
			line = strings.TrimSuffix(line, "\r")
		}
		out.WriteString(state.styleLine(line, theme))
		out.WriteString(cr)
		out.WriteString(suffix)
		raw = rest
	}
	return out.String()
}

type diffColorState struct {
	oldRemaining int
	newRemaining int
}

func (s *diffColorState) inHunk() bool {
	return s.oldRemaining > 0 || s.newRemaining > 0
}

func (s *diffColorState) styleLine(line string, theme uiTheme) string {
	if strings.HasPrefix(line, "diff --git ") {
		s.oldRemaining = 0
		s.newRemaining = 0
		return theme.diffHeader.Render(line)
	}
	if s.inHunk() {
		return s.styleHunkLine(line, theme)
	}
	if oldCount, newCount, ok := parseUnifiedHunkCounts(line); ok {
		s.oldRemaining = oldCount
		s.newRemaining = newCount
		return theme.diffHunk.Render(line)
	}
	if isDiffHeaderLine(line) {
		return theme.diffHeader.Render(line)
	}
	return line
}

func (s *diffColorState) styleHunkLine(line string, theme uiTheme) string {
	switch {
	case strings.HasPrefix(line, "+"):
		s.newRemaining = max(0, s.newRemaining-1)
		return theme.diffAdded.Render(line)
	case strings.HasPrefix(line, "-"):
		s.oldRemaining = max(0, s.oldRemaining-1)
		return theme.diffRemoved.Render(line)
	case strings.HasPrefix(line, `\ `):
		return line
	default:
		s.oldRemaining = max(0, s.oldRemaining-1)
		s.newRemaining = max(0, s.newRemaining-1)
		return line
	}
}

func isDiffHeaderLine(line string) bool {
	for _, prefix := range []string{
		"diff --git ",
		"index ",
		"--- ",
		"+++ ",
		"new file mode ",
		"deleted file mode ",
		"old mode ",
		"new mode ",
		"similarity index ",
		"rename from ",
		"rename to ",
		"Binary files ",
	} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func parseUnifiedHunkCounts(line string) (oldCount, newCount int, ok bool) {
	rest, found := strings.CutPrefix(line, "@@ -")
	if !found {
		return 0, 0, false
	}
	header, _, found := strings.Cut(rest, " @@")
	if !found {
		return 0, 0, false
	}
	oldPart, newPart, found := strings.Cut(header, " +")
	if !found {
		return 0, 0, false
	}
	oldCount, ok = parseHunkRangeCount(oldPart)
	if !ok {
		return 0, 0, false
	}
	newCount, ok = parseHunkRangeCount(newPart)
	if !ok {
		return 0, 0, false
	}
	return oldCount, newCount, true
}

func parseHunkRangeCount(part string) (int, bool) {
	startStr, countStr, hasCount := strings.Cut(part, ",")
	if _, err := strconv.Atoi(startStr); err != nil {
		return 0, false
	}
	if !hasCount {
		return 1, true
	}
	count, err := strconv.Atoi(countStr)
	if err != nil || count < 0 {
		return 0, false
	}
	return count, true
}
