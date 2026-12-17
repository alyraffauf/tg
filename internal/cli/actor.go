package cli

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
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

func newActorProfileCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:               "profile [handle|did]",
		Short:             "View a Tangled actor profile",
		Long:              "Fetch a Tangled user or organization profile. Omit the argument to inspect your active logged-in account.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			actor := ""
			if len(args) > 0 {
				actor = args[0]
			}
			result, err := service.ActorProfile(cmd.Context(), actor)
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(profile *app.ActorProfileResult) {
				out := cmd.OutOrStdout()
				avatars := loadAvatarsForWriter(cmd.Context(), service, out, []string{profile.DID})
				avatars.transmit(out)
				renderActorProfileWithAvatars(out, profile, avatars)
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
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if months < 1 || months > 12 {
				return errors.New("activity months must be between 1 and 12")
			}
			actor := ""
			if len(args) > 0 {
				actor = args[0]
			}
			result, err := service.ActorActivity(cmd.Context(), actor, months)
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(activity *app.ActorActivityResult) {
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
			if limit < 1 || limit > 100 {
				return errors.New("search limit must be between 1 and 100")
			}
			result, err := service.SearchActors(cmd.Context(), args[0], limit)
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(found *app.ActorSearchResult) {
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
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := ""
			if len(args) > 0 {
				target = args[0]
			}
			result, err := service.LatestCommit(cmd.Context(), target, app.LatestCommitOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return outputPaged(cmd, result, func(commit *app.LatestCommitResult) {
				renderLatestCommit(cmd.OutOrStdout(), commit)
			})
		},
	}
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict direct host requests to public HTTPS endpoints")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func renderActorProfile(writer io.Writer, profile *app.ActorProfileResult) {
	renderActorProfileWithAvatars(writer, profile, nil)
}

func renderActorProfileWithAvatars(writer io.Writer, profile *app.ActorProfileResult, avatars *avatarSet) {
	theme := themeFor(writer)
	plainFields := actorProfilePlainFields(profile, theme)
	if !profile.HasProfile {
		renderDetailDocument(writer, detailDocument{
			title:       actorDisplayTitle(profile),
			titlePrefix: avatars.placeholder(profile.DID),
			identifier:  sanitizeTerminalText(profile.DID),
			fields:      []detailField{{"Profile", "none"}},
			plainFields: plainFields,
		})
		return
	}

	state := ""
	if profile.IsOrganization {
		state = "organization"
	}
	var meta []string
	if profile.Pronouns != "" {
		meta = append(meta, sanitizeTerminalText(profile.Pronouns))
	}
	if profile.Location != "" {
		meta = append(meta, sanitizeTerminalText(profile.Location))
	}

	var fields []detailField
	if profile.PreferredHandle != "" && profile.PreferredHandle != profile.Handle {
		fields = append(fields, detailField{"Preferred Handle", sanitizeTerminalText(profile.PreferredHandle)})
	}
	if len(profile.Links) > 0 {
		links := make([]string, 0, len(profile.Links))
		for _, link := range profile.Links {
			text := renderHyperlink(theme, sanitizeTerminalText(link))
			links = append(links, text)
		}
		fields = append(fields, detailField{"Links", strings.Join(links, theme.subtle.Render(" · "))})
	}
	if len(profile.PinnedRepositories) > 0 {
		pinned := make([]string, 0, len(profile.PinnedRepositories))
		for _, repo := range profile.PinnedRepositories {
			pinned = append(pinned, sanitizeTerminalText(repo))
		}
		fields = append(fields, detailField{"Pinned", strings.Join(pinned, ", ")})
	}
	if profile.URI != "" {
		fields = append(fields, detailField{"URI", theme.muted.Render(sanitizeTerminalText(profile.URI))})
	}

	renderDetailDocument(writer, detailDocument{
		title:       actorDisplayTitle(profile),
		titlePrefix: avatars.placeholder(profile.DID),
		identifier:  sanitizeTerminalText(profile.DID),
		state:       state,
		meta:        meta,
		fields:      fields,
		body:        terminalCommentText(profile.Description),
		plainFields: plainFields,
	})
}

func actorDisplayTitle(profile *app.ActorProfileResult) string {
	if profile.Handle != "" {
		return "@" + sanitizeTerminalText(profile.Handle)
	}
	return sanitizeTerminalText(profile.DID)
}

func actorProfilePlainFields(profile *app.ActorProfileResult, theme uiTheme) []detailField {
	fields := []detailField{
		{"DID", terminalCommentText(profile.DID)},
	}
	if profile.Handle != "" {
		fields = append(fields, detailField{"Handle", terminalCommentText(profile.Handle)})
	}
	if !profile.HasProfile {
		return append(fields, detailField{"Profile", "none"})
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
			links = append(links, renderHyperlink(theme, terminalCommentText(link)))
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
	return fields
}

func renderActorActivity(writer io.Writer, activity *app.ActorActivityResult) {
	if len(activity.Months) == 0 {
		_, _ = fmt.Fprintln(writer, "No activity.")
		return
	}
	caps := detectTerminalCaps(writer)
	if !caps.richLayout() {
		rows := make([][]string, 0, len(activity.Months))
		for _, month := range activity.Months {
			rows = append(rows, []string{
				terminalCommentText(activityMonthLabel(month.Start)),
				strconv.Itoa(month.Commits),
				strconv.Itoa(month.CommitRepoCount),
				strconv.Itoa(len(month.Issues)),
				strconv.Itoa(len(month.Pulls)),
				strconv.Itoa(len(month.Repos)),
			})
		}
		renderPlainTable(writer, []string{"MONTH", "COMMITS", "COMMIT REPOS", "ISSUES", "PRS", "REPOS"}, rows)
		if activity.Truncated {
			_, _ = fmt.Fprintln(writer, "\n(activity truncated by server limit)")
		}
		return
	}

	theme := newTheme(caps)
	maxCommits := 0
	var totalCommits, totalIssues, totalPulls, totalRepos int
	for _, m := range activity.Months {
		if m.Commits > maxCommits {
			maxCommits = m.Commits
		}
		totalCommits += m.Commits
		totalIssues += len(m.Issues)
		totalPulls += len(m.Pulls)
		totalRepos += len(m.Repos)
	}

	var out strings.Builder
	actorLabel := sanitizeTerminalText(activity.Handle)
	if actorLabel == "" {
		actorLabel = sanitizeTerminalText(activity.DID)
	} else {
		actorLabel = "@" + actorLabel
	}
	if actorLabel != "" {
		out.WriteString(theme.renderHeaderBar(
			theme.heading.Render(actorLabel),
			theme.renderPill(pluralCount(len(activity.Months), "month", "months"), theme.accentColor),
			nil,
			caps.width,
		))
		out.WriteByte('\n')
	}

	rows := make([][]string, 0, len(activity.Months))
	for _, month := range activity.Months {
		rows = append(rows, []string{
			sanitizeTerminalText(activityMonthLabel(month.Start)),
			strconv.Itoa(month.Commits),
			renderActivityBar(month.Commits, maxCommits, theme),
			strconv.Itoa(month.CommitRepoCount),
			strconv.Itoa(len(month.Issues)),
			strconv.Itoa(len(month.Pulls)),
			strconv.Itoa(len(month.Repos)),
		})
	}
	out.WriteString(formatRuledTable(
		[]string{"MONTH", "COMMITS", "ACTIVITY", "COMMIT REPOS", "ISSUES", "PRS", "REPOS"},
		rows,
		theme,
		ruledTableOptions{
			rightAlign: []bool{false, true, false, true, true, true, true},
			preStyled:  []bool{false, false, true, false, false, false, false},
		},
	))

	footerParts := []string{
		pluralCount(totalCommits, "commit", "commits"),
		pluralCount(totalIssues, "issue", "issues"),
		pluralCount(totalPulls, "PR", "PRs"),
		pluralCount(totalRepos, "repo", "repos"),
	}
	if activity.Truncated {
		footerParts = append(footerParts, theme.warning.Render("truncated by server limit"))
	}
	out.WriteString(theme.renderSummaryFooter(footerParts...))
	_ = writeStyledWithCaps(writer, caps, out.String())
}

func activityMonthLabel(start string) string {
	if len(start) >= 7 {
		return start[:7]
	}
	return start
}

func renderActivityBar(commits, maxCommits int, theme uiTheme) string {
	const maxBarWidth = 14
	if commits <= 0 || maxCommits <= 0 {
		return theme.subtle.Render("·")
	}
	filled := max(1, (commits*maxBarWidth+maxCommits/2)/maxCommits)
	bar := strings.Repeat("▇", filled)
	if !theme.caps.colorEnabled {
		return bar
	}
	return lipgloss.NewStyle().Foreground(theme.accentColor).Render(bar)
}

func renderActorSearch(writer io.Writer, found *app.ActorSearchResult) {
	if len(found.Actors) == 0 {
		_, _ = fmt.Fprintln(writer, "No matching actors.")
		return
	}
	rows := make([][]string, 0, len(found.Actors))
	for _, actor := range found.Actors {
		rows = append(rows, []string{
			sanitizeTerminalText(actor.Handle),
			sanitizeTerminalText(actor.DID),
		})
	}
	caps := detectTerminalCaps(writer)
	if !caps.richLayout() {
		renderPlainTable(writer, []string{"HANDLE", "DID"}, rows)
		return
	}
	theme := newTheme(caps)
	out := formatRuledTable([]string{"HANDLE", "DID"}, rows, theme, ruledTableOptions{})
	out += theme.renderSummaryFooter(pluralCount(len(found.Actors), "actor", "actors"))
	_ = writeStyledWithCaps(writer, caps, out)
}

func renderLatestCommit(writer io.Writer, commit *app.LatestCommitResult) {
	plainFields := []detailField{
		{"DID", terminalCommentText(commit.DID)},
		{"Host", fmt.Sprintf("%s (%s)", terminalCommentText(commit.Host), commit.HostKind)},
		{"Rev", terminalCommentText(commit.Rev)},
		{"Time", localTimestamp(commit.Time)},
		{"CID", terminalCommentText(commit.CID)},
	}
	theme := themeFor(writer)
	renderDetailDocument(writer, detailDocument{
		title:      sanitizeTerminalText(commit.Host),
		identifier: sanitizeTerminalText(commit.Rev),
		state:      commit.HostKind,
		meta:       []string{localTimestamp(commit.Time)},
		fields: []detailField{
			{"DID", theme.muted.Render(sanitizeTerminalText(commit.DID))},
			{"CID", theme.muted.Render(sanitizeTerminalText(commit.CID))},
		},
		plainFields: plainFields,
	})
}
