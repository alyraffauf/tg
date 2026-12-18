package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type browseService interface {
	TargetFromCWD(context.Context) (app.Target, error)
	ResolveRepoWebURL(context.Context, app.Target) (string, error)
	IssueWebURL(context.Context, app.Target, string) (string, error)
	PullWebURL(context.Context, app.Target, string, ...app.ViewOptions) (string, error)
	CommentWebURL(context.Context, app.Target, string) (string, error)
	PipelineWebURL(context.Context, app.Target, string, string) (string, error)
}

var openBrowseURL = openURL

func newBrowseCommand(service browseService) *cobra.Command {
	var repository string
	var issueRkey string
	var prRkey string
	var commentRef string
	var pipelineID string
	var workflow string
	var noBrowser bool

	command := &cobra.Command{
		Use:   "browse [handle/repo | repo-did]",
		Short: "Open a repository, issue, pull request, comment, or pipeline in your browser",
		Long: `Open a Tangled repository, issue, pull request, individual comment, or pipeline
in your default web browser.

Uses --web-url (or TG_WEB_URL / web-url in config.toml) as the base URL,
defaulting to ` + app.DefaultWebURL + `.

Without a repository argument or --repo, tg uses the origin remote in the
current directory. A comment at:// URI can be opened without a local checkout
or --repo.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("workflow") && !cmd.Flags().Changed("pipeline") {
				return errors.New("--workflow requires --pipeline")
			}
			if !noBrowser {
				jsonOutput, _ := cmd.Flags().GetBool("json")
				markdownOutput, _ := cmd.Flags().GetBool("markdown")
				if jsonOutput || markdownOutput {
					return errors.New("--json and --markdown require --no-browser")
				}
				if cmd.Flags().Changed("template") {
					return errors.New("--template requires --no-browser")
				}
			}
			targetURL, err := resolveBrowseResourceURL(cmd, args, service, browseSelection{
				repoFlag:    repository,
				repoSet:     cmd.Flags().Changed("repo"),
				issueRkey:   issueRkey,
				issueSet:    cmd.Flags().Changed("issue"),
				prRkey:      prRkey,
				prSet:       cmd.Flags().Changed("pr"),
				commentRef:  commentRef,
				commentSet:  cmd.Flags().Changed("comment"),
				pipelineID:  pipelineID,
				pipelineSet: cmd.Flags().Changed("pipeline"),
				workflow:    workflow,
			})
			if err != nil {
				return err
			}
			if noBrowser {
				return output(cmd, &app.BrowseResult{URL: targetURL}, func(result *app.BrowseResult) {
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), result.URL)
				})
			}
			return openInBrowser(cmd, targetURL)
		},
	}

	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo or repository DID")
	command.Flags().StringVar(&issueRkey, "issue", "", "Open an issue by record key")
	command.Flags().StringVar(&prRkey, "pr", "", "Open a pull request by record key")
	command.Flags().StringVar(&commentRef, "comment", "", "Open a comment by record key or at:// URI")
	command.Flags().StringVar(&pipelineID, "pipeline", "", "Open a pipeline by ID")
	command.Flags().StringVar(&workflow, "workflow", "", "Workflow ID or name to open with --pipeline")
	command.Flags().BoolVarP(&noBrowser, "no-browser", "n", false, "Print the URL instead of opening a browser")
	command.MarkFlagsMutuallyExclusive("issue", "pr", "comment", "pipeline")
	return command
}

type browseSelection struct {
	repoFlag    string
	repoSet     bool
	issueRkey   string
	issueSet    bool
	prRkey      string
	prSet       bool
	commentRef  string
	commentSet  bool
	pipelineID  string
	pipelineSet bool
	workflow    string
}

func resolveBrowseResourceURL(cmd *cobra.Command, args []string, service browseService, sel browseSelection) (string, error) {
	ctx := cmd.Context()
	if len(args) == 1 && sel.repoSet {
		return "", errors.New("specify the repository either as a positional argument or with --repo, not both")
	}
	if sel.commentSet {
		var target app.Target
		var err error
		if len(args) == 1 || sel.repoSet || !strings.HasPrefix(strings.TrimSpace(sel.commentRef), "at://") {
			target, err = resolveBrowseTarget(ctx, args, sel.repoFlag, sel.repoSet, service)
			if err != nil {
				return "", err
			}
		}
		return service.CommentWebURL(ctx, target, sel.commentRef)
	}
	target, err := resolveBrowseTarget(ctx, args, sel.repoFlag, sel.repoSet, service)
	if err != nil {
		return "", err
	}
	switch {
	case sel.issueSet:
		return service.IssueWebURL(ctx, target, sel.issueRkey)
	case sel.prSet:
		return service.PullWebURL(ctx, target, sel.prRkey)
	case sel.pipelineSet:
		return service.PipelineWebURL(ctx, target, sel.pipelineID, sel.workflow)
	default:
		return service.ResolveRepoWebURL(ctx, target)
	}
}

func resolveBrowseTarget(ctx context.Context, args []string, repoFlag string, repoSet bool, service cwdTargetResolver) (app.Target, error) {
	if len(args) == 1 {
		return app.ParseTarget(args[0])
	}
	if repoSet {
		return app.ParseTarget(repoFlag)
	}
	return service.TargetFromCWD(ctx)
}

func rejectWebOutputConflict(cmd *cobra.Command) error {
	jsonOutput, _ := cmd.Flags().GetBool("json")
	markdownOutput, _ := cmd.Flags().GetBool("markdown")
	if jsonOutput || markdownOutput {
		return errors.New("--web cannot be used with --json or --markdown")
	}
	if cmd.Flags().Changed("template") {
		return errors.New("--web cannot be used with --template")
	}
	return nil
}

func openInBrowser(cmd *cobra.Command, targetURL string) error {
	if err := validateBrowserURL(targetURL); err != nil {
		return err
	}
	if !isQuiet(cmd) {
		stderr := cmd.ErrOrStderr()
		theme := themeFor(stderr)
		_ = writeStyledWithCaps(stderr, theme.caps, fmt.Sprintf("Opening %s in your browser.\n", renderHyperlink(theme, targetURL)))
	}
	if err := openBrowseURL(cmd.Context(), targetURL); err != nil {
		return fmt.Errorf("open browser: %w", err)
	}
	return nil
}

func validateBrowserURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return fmt.Errorf("refusing to open invalid browser URL %q", rawURL)
	}
	return nil
}

// openURL passes the URL as an argument instead of through a shell.
func openURL(ctx context.Context, rawURL string) error {
	switch runtime.GOOS {
	case "darwin":
		//nolint:gosec // opens system browser with the constructed Tangled URL without a shell
		return exec.CommandContext(ctx, "open", "--", rawURL).Start()
	case "windows":
		//nolint:gosec // opens system browser with the constructed Tangled URL without a shell
		return exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", rawURL).Start()
	default:
		if isWSL() {
			if _, err := exec.LookPath("wslview"); err == nil {
				//nolint:gosec // opens browser on WSL with the constructed Tangled URL without a shell
				return exec.CommandContext(ctx, "wslview", rawURL).Start()
			}
			if _, err := exec.LookPath("rundll32.exe"); err == nil {
				//nolint:gosec // opens Windows browser from WSL with the constructed Tangled URL without a shell
				return exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", rawURL).Start()
			}
		}
		//nolint:gosec // opens system browser with the constructed Tangled URL without a shell
		return exec.CommandContext(ctx, "xdg-open", rawURL).Start()
	}
}
