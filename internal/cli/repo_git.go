package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newRepoTreeCommand(service *app.Service) *cobra.Command {
	var ref string
	var path string
	command := &cobra.Command{
		Use:   "tree [handle/repo | repo-did]",
		Short: "Browse a remote repository directory tree",
		Long:  "List files and directories at a ref and path without cloning. Supports both Bobbin (default) and direct Knot (--via knot) reads.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := resolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			result, err := service.RepoTree(cmd.Context(), target, ref, path)
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(tree *app.GitTreeResult) {
				renderGitTreeWithTarget(cmd.OutOrStdout(), tree, target.String())
			})
		},
	}
	command.Flags().StringVar(&ref, "ref", "HEAD", "Git ref (branch, tag, or commit OID)")
	command.Flags().StringVar(&path, "path", "", "Subdirectory path within the repository")
	return command
}

func newRepoBlobCommand(service *app.Service) *cobra.Command {
	var ref string
	command := &cobra.Command{
		Use:     "blob <path> [handle/repo | repo-did]",
		Aliases: []string{"cat"},
		Short:   "Read a file from a remote repository",
		Long:    "Fetch a file's contents from Bobbin without cloning. Prints raw file bytes in default mode, or structured JSON/Markdown with --json or --markdown.",
		Args:    cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := resolveTarget(cmd.Context(), args[1:], service)
			if err != nil {
				return err
			}
			result, err := service.RepoBlob(cmd.Context(), target, ref, args[0])
			if err != nil {
				return err
			}
			mode, err := resolveOutputMode(cmd)
			if err != nil {
				return err
			}
			if mode.kind == outputHuman {
				_, err = cmd.OutOrStdout().Write(result.Raw)
				return err
			}
			return output(cmd, result, func(blob *app.GitBlobResult) {
				_, _ = cmd.OutOrStdout().Write(blob.Raw)
			})
		},
	}
	command.Flags().StringVar(&ref, "ref", "HEAD", "Git ref (branch, tag, or commit OID)")
	return command
}

func newRepoCommitsCommand(service *app.Service) *cobra.Command {
	var ref string
	var path string
	var limit int
	command := &cobra.Command{
		Use:   "commits [handle/repo | repo-did]",
		Short: "List remote repository commits",
		Long:  "List commits reachable from a ref without cloning, including Jujutsu change-id headers when present. Supports both Bobbin and --via knot.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > 100 {
				return errors.New("commits limit must be between 1 and 100")
			}
			target, err := resolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			result, err := service.RepoCommits(cmd.Context(), target, ref, path, limit)
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(list *app.GitCommitListResult) {
				renderGitCommitsWithTarget(cmd.OutOrStdout(), list, target.String())
			})
		},
	}
	command.Flags().StringVar(&ref, "ref", "HEAD", "Git ref (branch, tag, or commit OID)")
	command.Flags().StringVar(&path, "path", "", "Only list commits touching this path")
	command.Flags().IntVar(&limit, "limit", 20, "Maximum number of commits to return (1-100)")
	return command
}

func newRepoBranchesCommand(service *app.Service) *cobra.Command {
	var limit int
	command := &cobra.Command{
		Use:   "branches [handle/repo | repo-did]",
		Short: "List remote repository branches",
		Long:  "List branches and head commit OIDs without cloning. Supports both Bobbin and --via knot.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > 100 {
				return errors.New("branches limit must be between 1 and 100")
			}
			target, err := resolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			result, err := service.RepoBranches(cmd.Context(), target, limit)
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(list *app.GitBranchListResult) {
				renderGitBranchesWithTarget(cmd.OutOrStdout(), list, target.String())
			})
		},
	}
	command.Flags().IntVar(&limit, "limit", 50, "Maximum number of branches to return (1-100)")
	return command
}

func newRepoArchiveCommand(service *app.Service) *cobra.Command {
	var ref string
	var format string
	var prefix string
	var outputPath string
	command := &cobra.Command{
		Use:   "archive [handle/repo | repo-did]",
		Short: "Download a repository archive without cloning",
		Long:  "Stream a tar.gz or zip archive for any branch, tag, or commit from Bobbin or directly from the Knot (--via knot). Pass --output - to write raw archive bytes to stdout.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := resolveTarget(cmd.Context(), args, service)
			if err != nil {
				return err
			}
			opts := app.GitArchiveOptions{Ref: ref, Format: format, Prefix: prefix}
			if outputPath == "-" {
				mode, modeErr := resolveOutputMode(cmd)
				if modeErr != nil {
					return modeErr
				}
				if mode.kind != outputHuman {
					return errors.New("--output - writes raw archive bytes to stdout and cannot be combined with --json, --markdown, or --template")
				}
				_, err = service.RepoArchive(cmd.Context(), target, opts, cmd.OutOrStdout())
				return err
			}
			result, err := downloadArchiveToFile(cmd, service, target, opts, outputPath)
			if err != nil {
				return err
			}
			return outputStatus(cmd, result, func(res *app.GitArchiveResult) {
				renderGitArchive(cmd.OutOrStdout(), res)
			})
		},
	}
	command.Flags().StringVar(&ref, "ref", "HEAD", "Git ref (branch, tag, or commit OID)")
	command.Flags().StringVar(&format, "format", "tar.gz", "Archive format: tar.gz or zip")
	command.Flags().StringVar(&prefix, "prefix", "", "Directory prefix inside the archive")
	command.Flags().StringVarP(&outputPath, "output", "o", "", "Output file path (or - for stdout)")
	return command
}

func downloadArchiveToFile(
	cmd *cobra.Command,
	service *app.Service,
	target app.Target,
	opts app.GitArchiveOptions,
	outputPath string,
) (*app.GitArchiveResult, error) {
	destPath := strings.TrimSpace(outputPath)
	destDir := "."
	if destPath != "" {
		destDir = filepath.Dir(destPath)
	}
	tmp, err := os.CreateTemp(destDir, ".tg-archive-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary archive file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	result, err := service.RepoArchive(cmd.Context(), target, opts, tmp)
	if closeErr := tmp.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if destPath == "" {
		destPath = result.Prefix + "." + result.Format
		if err := os.Link(tmpPath, destPath); err != nil {
			return nil, fmt.Errorf("publish archive to %q: %w", destPath, err)
		}
		result.Output = destPath
		return result, nil
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return nil, fmt.Errorf("move archive to %q: %w", destPath, err)
	}
	cleanup = false
	result.Output = destPath
	return result, nil
}

func renderGitCommits(writer io.Writer, list *app.GitCommitListResult) {
	renderGitCommitsWithTarget(writer, list, "")
}

func renderGitCommitsWithTarget(writer io.Writer, list *app.GitCommitListResult, displayRepo string) {
	caps := detectTerminalCaps(writer)
	if !caps.richLayout() {
		renderPlainGitCommits(writer, list)
		return
	}

	theme := newTheme(caps)
	var out strings.Builder
	headerBar := formatGitRepoHeader(displayRepo, list.Repo, list.Path, list.Ref, list.Source, theme, caps.width)
	if len(list.Commits) == 0 {
		if headerBar != "" {
			out.WriteString(headerBar)
			out.WriteString("\n\n")
		}
		out.WriteString(theme.muted.Render("No commits found."))
		out.WriteByte('\n')
		_ = writeStyledWithCaps(writer, caps, out.String())
		return
	}
	if headerBar != "" {
		out.WriteString(headerBar)
		out.WriteByte('\n')
	}

	hasChangeID := gitCommitsHaveChangeID(list.Commits)
	header := []string{"COMMIT", "SUBJECT", "AUTHOR", "DATE"}
	rightAlign := []bool{false, false, false, true}
	flexCols := []int{1, 2}
	if hasChangeID {
		header = []string{"COMMIT", "CHANGE", "SUBJECT", "AUTHOR", "DATE"}
		rightAlign = []bool{false, false, false, false, true}
		flexCols = []int{2, 3}
	}

	rows := make([][]string, 0, len(list.Commits))
	for _, c := range list.Commits {
		date := relativeTime(c.Author.When)
		if date == "" {
			date = "—"
		}
		if hasChangeID {
			changeID := sanitizeTerminalText(c.ChangeID)
			if changeID == "" {
				changeID = "—"
			}
			rows = append(rows, []string{
				shortCommit(sanitizeTerminalText(c.OID)),
				changeID,
				sanitizeTerminalText(c.Subject),
				sanitizeTerminalText(c.Author.Name),
				date,
			})
			continue
		}
		rows = append(rows, []string{
			shortCommit(sanitizeTerminalText(c.OID)),
			sanitizeTerminalText(c.Subject),
			sanitizeTerminalText(c.Author.Name),
			date,
		})
	}

	out.WriteString(formatRuledTable(header, rows, theme, ruledTableOptions{
		rightAlign:  rightAlign,
		flexColumns: flexCols,
	}))
	out.WriteString(theme.renderSummaryFooter(pluralCount(len(list.Commits), "commit", "commits")))
	_ = writeStyledWithCaps(writer, caps, out.String())
}

func renderPlainGitCommits(writer io.Writer, list *app.GitCommitListResult) {
	if len(list.Commits) == 0 {
		_, _ = fmt.Fprintln(writer, "No commits found.")
		return
	}
	hasChangeID := gitCommitsHaveChangeID(list.Commits)
	rows := make([][]string, 0, len(list.Commits))
	for _, c := range list.Commits {
		if hasChangeID {
			rows = append(rows, []string{
				shortGitOID(c.OID),
				terminalCommentText(c.ChangeID),
				terminalCommentText(c.Author.Name),
				terminalCommentText(localTimestamp(c.Author.When)),
				terminalCommentText(c.Subject),
			})
			continue
		}
		rows = append(rows, []string{
			shortGitOID(c.OID),
			terminalCommentText(c.Author.Name),
			terminalCommentText(localTimestamp(c.Author.When)),
			terminalCommentText(c.Subject),
		})
	}
	if hasChangeID {
		renderPlainTable(writer, []string{"COMMIT", "CHANGE", "AUTHOR", "DATE", "SUBJECT"}, rows)
		return
	}
	renderPlainTable(writer, []string{"COMMIT", "AUTHOR", "DATE", "SUBJECT"}, rows)
}

func gitCommitsHaveChangeID(commits []app.GitCommit) bool {
	for _, c := range commits {
		if c.ChangeID != "" {
			return true
		}
	}
	return false
}

func renderGitBranches(writer io.Writer, list *app.GitBranchListResult) {
	renderGitBranchesWithTarget(writer, list, "")
}

func renderGitBranchesWithTarget(writer io.Writer, list *app.GitBranchListResult, displayRepo string) {
	caps := detectTerminalCaps(writer)
	if !caps.richLayout() {
		renderPlainGitBranches(writer, list)
		return
	}

	theme := newTheme(caps)
	var out strings.Builder
	headerBar := formatGitRepoHeader(displayRepo, list.Repo, "", "", list.Source, theme, caps.width)
	if len(list.Branches) == 0 {
		if headerBar != "" {
			out.WriteString(headerBar)
			out.WriteString("\n\n")
		}
		out.WriteString(theme.muted.Render("No branches found."))
		out.WriteByte('\n')
		_ = writeStyledWithCaps(writer, caps, out.String())
		return
	}
	if headerBar != "" {
		out.WriteString(headerBar)
		out.WriteByte('\n')
	}

	rows := make([][]string, 0, len(list.Branches))
	for _, b := range list.Branches {
		name := sanitizeTerminalText(b.Name)
		branchCell := theme.subtle.Render("○") + " " + theme.title.Render(name)
		if b.Default {
			dot := "●"
			if theme.caps.colorEnabled {
				dot = lipgloss.NewStyle().Foreground(theme.openColor).Render(dot)
			}
			branchCell = dot + " " + theme.heading.Render(name) + "  " + theme.renderPill("default", theme.openColor)
		}
		committed := relativeTime(b.CommittedAt)
		if committed == "" {
			committed = "—"
		}
		rows = append(rows, []string{
			branchCell,
			shortCommit(sanitizeTerminalText(b.Head)),
			committed,
		})
	}

	out.WriteString(formatRuledTable([]string{"BRANCH", "HEAD", "COMMITTED"}, rows, theme, ruledTableOptions{
		rightAlign:  []bool{false, false, true},
		flexColumns: []int{0},
		preStyled:   []bool{true, false, false},
	}))
	out.WriteString(theme.renderSummaryFooter(pluralCount(len(list.Branches), "branch", "branches")))
	_ = writeStyledWithCaps(writer, caps, out.String())
}

func renderPlainGitBranches(writer io.Writer, list *app.GitBranchListResult) {
	if len(list.Branches) == 0 {
		_, _ = fmt.Fprintln(writer, "No branches found.")
		return
	}
	rows := make([][]string, 0, len(list.Branches))
	for _, b := range list.Branches {
		name := terminalCommentText(b.Name)
		if b.Default {
			name += " *"
		}
		rows = append(rows, []string{
			name,
			shortGitOID(b.Head),
			terminalCommentText(localTimestamp(b.CommittedAt)),
		})
	}
	renderPlainTable(writer, []string{"BRANCH", "HEAD", "COMMITTED"}, rows)
}

func formatGitRepoHeader(displayRepo, repoDID, path, ref, source string, theme uiTheme, maxWidth int) string {
	repoLabel := sanitizeTerminalText(displayRepo)
	if repoLabel == "" {
		repoLabel = sanitizeTerminalText(repoDID)
	}
	cleanPath := sanitizeTerminalText(path)

	var title string
	switch {
	case repoLabel != "" && cleanPath != "":
		title = theme.muted.Render(repoLabel) + theme.subtle.Render("/") + theme.heading.Render(cleanPath)
	case cleanPath != "":
		title = theme.heading.Render(cleanPath)
	case repoLabel != "":
		title = theme.heading.Render(repoLabel)
	}

	badge := theme.renderRefPill(sanitizeTerminalText(ref))
	var meta []string
	if strings.EqualFold(source, "knot") {
		meta = append(meta, "via knot")
	}
	return theme.renderHeaderBar(title, badge, meta, maxWidth)
}

func renderGitArchive(writer io.Writer, res *app.GitArchiveResult) {
	plainFields := []detailField{
		{"Output", terminalCommentText(res.Output)},
		{"Format", terminalCommentText(res.Format)},
		{"Ref", terminalCommentText(res.Ref)},
		{"Prefix", terminalCommentText(res.Prefix)},
		{"Source", terminalCommentText(res.Source)},
		{"Bytes", strconv.FormatInt(res.Bytes, 10)},
	}
	sizeValue := fmt.Sprintf("%s (%d bytes)", formatByteSize(res.Bytes), res.Bytes)
	renderDetailDocument(writer, detailDocument{
		title:      terminalCommentText(res.Output),
		identifier: terminalCommentText(res.Ref),
		meta:       []string{terminalCommentText(res.Format), sizeValue, "via " + terminalCommentText(res.Source)},
		fields: []detailField{
			{"Prefix", terminalCommentText(res.Prefix)},
		},
		plainFields: plainFields,
	})
}

func shortGitOID(oid string) string {
	trimmed := terminalCommentText(oid)
	if len(trimmed) > 12 {
		return trimmed[:12]
	}
	return trimmed
}
