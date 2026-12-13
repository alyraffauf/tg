package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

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
			return output(cmd, result, func(tree *app.GitTreeResult) {
				renderGitTree(cmd.OutOrStdout(), tree)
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
			jsonOut, _ := cmd.Flags().GetBool("json")
			mdOut, _ := cmd.Flags().GetBool("markdown")
			if !jsonOut && !mdOut {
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
			return output(cmd, result, func(list *app.GitCommitListResult) {
				renderGitCommits(cmd.OutOrStdout(), list)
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
			return output(cmd, result, func(list *app.GitBranchListResult) {
				renderGitBranches(cmd.OutOrStdout(), list)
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
				jsonOut, _ := cmd.Flags().GetBool("json")
				mdOut, _ := cmd.Flags().GetBool("markdown")
				if jsonOut || mdOut {
					return errors.New("--output - writes raw archive bytes to stdout and cannot be combined with --json or --markdown")
				}
				_, err = service.RepoArchive(cmd.Context(), target, opts, cmd.OutOrStdout())
				return err
			}
			result, err := downloadArchiveToFile(cmd, service, target, opts, outputPath)
			if err != nil {
				return err
			}
			return output(cmd, result, func(res *app.GitArchiveResult) {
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

func renderGitTree(writer io.Writer, tree *app.GitTreeResult) {
	rows := make([][]string, 0, len(tree.Entries))
	for _, entry := range tree.Entries {
		sizeStr := strconv.FormatInt(entry.Size, 10)
		if entry.Kind == "directory" {
			sizeStr = "-"
		}
		commitText := ""
		if entry.LastCommit != nil {
			commitText = shortGitOID(entry.LastCommit.OID)
			if entry.LastCommit.Subject != "" {
				commitText += " " + terminalCommentText(entry.LastCommit.Subject)
			}
		}
		rows = append(rows, []string{
			terminalCommentText(entry.Kind),
			terminalCommentText(entry.Name),
			sizeStr,
			commitText,
		})
	}
	renderTable(writer, []string{"KIND", "NAME", "SIZE", "LAST COMMIT"}, rows, "Empty tree.")
}

func renderGitCommits(writer io.Writer, list *app.GitCommitListResult) {
	hasChangeID := false
	for _, c := range list.Commits {
		if c.ChangeID != "" {
			hasChangeID = true
			break
		}
	}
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
		renderTable(writer, []string{"COMMIT", "CHANGE", "AUTHOR", "DATE", "SUBJECT"}, rows, "No commits found.")
		return
	}
	renderTable(writer, []string{"COMMIT", "AUTHOR", "DATE", "SUBJECT"}, rows, "No commits found.")
}

func renderGitBranches(writer io.Writer, list *app.GitBranchListResult) {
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
	renderTable(writer, []string{"BRANCH", "HEAD", "COMMITTED"}, rows, "No branches found.")
}

func renderGitArchive(writer io.Writer, res *app.GitArchiveResult) {
	renderDetail(writer, []detailField{
		{"Output", terminalCommentText(res.Output)},
		{"Format", terminalCommentText(res.Format)},
		{"Ref", terminalCommentText(res.Ref)},
		{"Prefix", terminalCommentText(res.Prefix)},
		{"Source", terminalCommentText(res.Source)},
		{"Bytes", strconv.FormatInt(res.Bytes, 10)},
	}, "")
}

func shortGitOID(oid string) string {
	trimmed := terminalCommentText(oid)
	if len(trimmed) > 12 {
		return trimmed[:12]
	}
	return trimmed
}
