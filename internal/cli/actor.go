package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newActorCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:   "actor",
		Short: "Inspect Tangled actors, profiles, activity, and handles",
	}
	command.AddCommand(
		newActorProfileCommand(service),
		newActorActivityCommand(service),
		newActorSearchCommand(service),
		newActorLatestCommitCommand(service),
	)
	return command
}

func completeActorHandles(service *app.Service) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if service == nil || len(args) > 0 || strings.TrimSpace(toComplete) == "" {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Second)
		defer cancel()
		result, err := service.SearchActors(ctx, toComplete, 10)
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		completions := make([]string, 0, len(result.Actors))
		for _, actor := range result.Actors {
			if actor.Handle != "" {
				completions = append(completions, actor.Handle)
			}
		}
		return completions, cobra.ShellCompDirectiveNoFileComp
	}
}

func newActorProfileCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:               "profile [handle|did]",
		Short:             "View a Tangled actor profile",
		Long:              "Fetch a Tangled user or organization profile. Omit the argument to inspect your active logged-in account.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeActorHandles(service),
		RunE: func(cmd *cobra.Command, args []string) error {
			actor := ""
			if len(args) > 0 {
				actor = args[0]
			}
			result, err := service.ActorProfile(cmd.Context(), actor)
			if err != nil {
				return err
			}
			return output(cmd, result, func(profile *app.ActorProfileResult) {
				renderActorProfile(cmd.OutOrStdout(), profile)
			})
		},
	}
}

func newActorActivityCommand(service *app.Service) *cobra.Command {
	var months int
	command := &cobra.Command{
		Use:               "activity [handle|did]",
		Short:             "View an actor's contribution activity",
		Long:              "Show monthly commits, issues, pull requests, and repositories for an actor. Omit the argument to inspect your active account.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeActorHandles(service),
		RunE: func(cmd *cobra.Command, args []string) error {
			actor := ""
			if len(args) > 0 {
				actor = args[0]
			}
			result, err := service.ActorActivity(cmd.Context(), actor, months)
			if err != nil {
				return err
			}
			return output(cmd, result, func(activity *app.ActorActivityResult) {
				renderActorActivity(cmd.OutOrStdout(), activity)
			})
		},
	}
	command.Flags().IntVar(&months, "months", 6, "Number of UTC calendar months to include (1-12)")
	return command
}

func newActorSearchCommand(service *app.Service) *cobra.Command {
	var limit int
	command := &cobra.Command{
		Use:   "search <prefix>",
		Short: "Search Tangled handles by prefix",
		Long:  "Search Tangled accounts whose handle starts with the given prefix.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := service.SearchActors(cmd.Context(), args[0], limit)
			if err != nil {
				return err
			}
			return output(cmd, result, func(found *app.ActorSearchResult) {
				renderActorSearch(cmd.OutOrStdout(), found)
			})
		},
	}
	command.Flags().IntVar(&limit, "limit", 10, "Maximum number of handles to return (1-100)")
	return command
}

func newActorLatestCommitCommand(service *app.Service) *cobra.Command {
	var publicOnly bool
	command := &cobra.Command{
		Use:   "latest-commit [handle|did|handle/repo]",
		Short: "Show the latest ATProto commit for an account or repository",
		Long: `Call com.atproto.sync.getLatestCommit on an account's PDS or a repository's Knot.

Accepts a handle, account DID, repository DID, or handle/repo. Omit the argument
to inspect your active logged-in account.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := ""
			if len(args) > 0 {
				target = args[0]
			}
			result, err := service.LatestCommit(cmd.Context(), target, app.LatestCommitOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return output(cmd, result, func(commit *app.LatestCommitResult) {
				renderLatestCommit(cmd.OutOrStdout(), commit)
			})
		},
	}
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict direct host requests to public HTTPS endpoints")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func renderActorProfile(writer io.Writer, profile *app.ActorProfileResult) {
	fields := []detailField{
		{"DID", terminalCommentText(profile.DID)},
	}
	if profile.Handle != "" {
		fields = append(fields, detailField{"Handle", terminalCommentText(profile.Handle)})
	}
	if !profile.HasProfile {
		fields = append(fields, detailField{"Profile", "none"})
		renderDetail(writer, fields, "")
		return
	}
	if profile.PreferredHandle != "" {
		fields = append(fields, detailField{"Preferred Handle", terminalCommentText(profile.PreferredHandle)})
	}
	if profile.IsOrganization {
		fields = append(fields, detailField{"Type", "organization"})
	}
	if profile.Pronouns != "" {
		fields = append(fields, detailField{"Pronouns", terminalCommentText(profile.Pronouns)})
	}
	if profile.Location != "" {
		fields = append(fields, detailField{"Location", terminalCommentText(profile.Location)})
	}
	if len(profile.Links) > 0 {
		links := make([]string, 0, len(profile.Links))
		for _, link := range profile.Links {
			links = append(links, terminalCommentText(link))
		}
		fields = append(fields, detailField{"Links", strings.Join(links, ", ")})
	}
	if len(profile.PinnedRepositories) > 0 {
		pinned := make([]string, 0, len(profile.PinnedRepositories))
		for _, repo := range profile.PinnedRepositories {
			pinned = append(pinned, terminalCommentText(repo))
		}
		fields = append(fields, detailField{"Pinned", strings.Join(pinned, ", ")})
	}
	if profile.URI != "" {
		fields = append(fields, detailField{"URI", terminalCommentText(profile.URI)})
	}
	renderDetail(writer, fields, terminalCommentText(profile.Description))
}

func renderActorActivity(writer io.Writer, activity *app.ActorActivityResult) {
	if len(activity.Months) == 0 {
		_, _ = fmt.Fprintln(writer, "No activity.")
		return
	}
	rows := make([][]string, 0, len(activity.Months))
	for _, month := range activity.Months {
		label := month.Start
		if len(label) >= 7 {
			label = label[:7]
		}
		rows = append(rows, []string{
			terminalCommentText(label),
			strconv.Itoa(month.Commits),
			strconv.Itoa(month.CommitRepoCount),
			strconv.Itoa(len(month.Issues)),
			strconv.Itoa(len(month.Pulls)),
			strconv.Itoa(len(month.Repos)),
		})
	}
	renderTable(writer, []string{"MONTH", "COMMITS", "COMMIT REPOS", "ISSUES", "PRS", "REPOS"}, rows, "No activity.")
	if activity.Truncated {
		_, _ = fmt.Fprintln(writer, "\n(activity truncated by server limit)")
	}
}

func renderActorSearch(writer io.Writer, found *app.ActorSearchResult) {
	if len(found.Actors) == 0 {
		_, _ = fmt.Fprintln(writer, "No matching actors.")
		return
	}
	rows := make([][]string, 0, len(found.Actors))
	for _, actor := range found.Actors {
		rows = append(rows, []string{
			terminalCommentText(actor.Handle),
			terminalCommentText(actor.DID),
		})
	}
	renderTable(writer, []string{"HANDLE", "DID"}, rows, "No matching actors.")
}

func renderLatestCommit(writer io.Writer, commit *app.LatestCommitResult) {
	renderDetail(writer, []detailField{
		{"DID", terminalCommentText(commit.DID)},
		{"Host", fmt.Sprintf("%s (%s)", terminalCommentText(commit.Host), commit.HostKind)},
		{"Rev", terminalCommentText(commit.Rev)},
		{"Time", localTimestamp(commit.Time)},
		{"CID", terminalCommentText(commit.CID)},
	}, "")
}
