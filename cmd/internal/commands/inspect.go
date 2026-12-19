package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net/url"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func NewActorCommand(service *app.Service) *cobra.Command {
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
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			actor := ""
			if len(args) > 0 {
				actor = args[0]
			}
			result, err := service.ActorProfile(cmd.Context(), actor)
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(profile *backend.ActorProfileResult) {
				out := cmd.OutOrStdout()
				termui.RenderWithAvatars(cmd.Context(), out, service, []string{profile.DID}, func(avatars *termui.AvatarSet) {
					renderActorProfileWithAvatars(out, profile, avatars)
				})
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
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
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
			return termui.OutputPaged(cmd, result, func(activity *backend.ActorActivityResult) {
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
			return termui.OutputPaged(cmd, result, func(found *backend.ActorSearchResult) {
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
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := ""
			if len(args) > 0 {
				target = args[0]
			}
			result, err := service.LatestCommit(cmd.Context(), target, backend.LatestCommitOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(commit *backend.LatestCommitResult) {
				renderLatestCommit(cmd.OutOrStdout(), commit)
			})
		},
	}
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict direct host requests to public HTTPS endpoints")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func renderActorProfile(writer io.Writer, profile *backend.ActorProfileResult) {
	renderActorProfileWithAvatars(writer, profile, nil)
}

func renderActorProfileWithAvatars(writer io.Writer, profile *backend.ActorProfileResult, avatars *termui.AvatarSet) {
	theme := termui.ThemeFor(writer)
	plainFields := actorProfilePlainFields(profile, theme)
	if !profile.HasProfile {
		termui.RenderDetailDocument(writer, termui.DetailDocument{
			Title:       actorDisplayTitle(profile),
			TitlePrefix: avatars.Placeholder(profile.DID),
			Identifier:  termui.SanitizeTerminalText(profile.DID),
			Fields:      []termui.DetailField{{Label: "Profile", Value: "none"}},
			PlainFields: plainFields,
		})
		return
	}

	state := ""
	if profile.IsOrganization {
		state = "organization"
	}
	var meta []string
	if profile.Pronouns != "" {
		meta = append(meta, termui.SanitizeTerminalText(profile.Pronouns))
	}
	if profile.Location != "" {
		meta = append(meta, termui.SanitizeTerminalText(profile.Location))
	}

	var fields []termui.DetailField
	if len(profile.Labels) > 0 {
		fields = append(fields, termui.DetailField{Label: "Labels", Value: termui.SanitizeTerminalText(strings.Join(profile.Labels, ", "))})
	}
	if profile.PreferredHandle != "" && profile.PreferredHandle != profile.Handle {
		fields = append(fields, termui.DetailField{Label: "Preferred Handle", Value: termui.SanitizeTerminalText(profile.PreferredHandle)})
	}
	if len(profile.Links) > 0 {
		links := make([]string, 0, len(profile.Links))
		for _, link := range profile.Links {
			text := termui.RenderHyperlink(theme, termui.SanitizeTerminalText(link))
			links = append(links, text)
		}
		fields = append(fields, termui.DetailField{Label: "Links", Value: strings.Join(links, theme.Subtle.Render(" · "))})
	}
	if len(profile.PinnedRepositories) > 0 {
		pinned := make([]string, 0, len(profile.PinnedRepositories))
		for _, repo := range profile.PinnedRepositories {
			pinned = append(pinned, termui.SanitizeTerminalText(repo))
		}
		fields = append(fields, termui.DetailField{Label: "Pinned", Value: strings.Join(pinned, ", ")})
	}
	if profile.URI != "" {
		fields = append(fields, termui.DetailField{Label: "URI", Value: theme.Muted.Render(termui.SanitizeTerminalText(profile.URI))})
	}

	termui.RenderDetailDocument(writer, termui.DetailDocument{
		Title:       actorDisplayTitle(profile),
		TitlePrefix: avatars.Placeholder(profile.DID),
		Identifier:  termui.SanitizeTerminalText(profile.DID),
		State:       state,
		Meta:        meta,
		Fields:      fields,
		Body:        termui.TerminalCommentText(profile.Description),
		PlainFields: plainFields,
	})
}

func actorDisplayTitle(profile *backend.ActorProfileResult) string {
	if profile.Handle != "" {
		return "@" + termui.SanitizeTerminalText(profile.Handle)
	}
	return termui.SanitizeTerminalText(profile.DID)
}

func actorProfilePlainFields(profile *backend.ActorProfileResult, theme termui.UITheme) []termui.DetailField {
	fields := []termui.DetailField{
		{Label: "DID", Value: termui.TerminalCommentText(profile.DID)},
	}
	if profile.Handle != "" {
		fields = append(fields, termui.DetailField{Label: "Handle", Value: termui.TerminalCommentText(profile.Handle)})
	}
	if !profile.HasProfile {
		return append(fields, termui.DetailField{Label: "Profile", Value: "none"})
	}
	if profile.PreferredHandle != "" {
		fields = append(fields, termui.DetailField{Label: "Preferred Handle", Value: termui.TerminalCommentText(profile.PreferredHandle)})
	}
	if profile.IsOrganization {
		fields = append(fields, termui.DetailField{Label: "Type", Value: "organization"})
	}
	if len(profile.Labels) > 0 {
		fields = append(fields, termui.DetailField{Label: "Labels", Value: termui.TerminalCommentText(strings.Join(profile.Labels, ", "))})
	}
	if profile.Pronouns != "" {
		fields = append(fields, termui.DetailField{Label: "Pronouns", Value: termui.TerminalCommentText(profile.Pronouns)})
	}
	if profile.Location != "" {
		fields = append(fields, termui.DetailField{Label: "Location", Value: termui.TerminalCommentText(profile.Location)})
	}
	if len(profile.Links) > 0 {
		links := make([]string, 0, len(profile.Links))
		for _, link := range profile.Links {
			links = append(links, termui.RenderHyperlink(theme, termui.TerminalCommentText(link)))
		}
		fields = append(fields, termui.DetailField{Label: "Links", Value: strings.Join(links, ", ")})
	}
	if len(profile.PinnedRepositories) > 0 {
		pinned := make([]string, 0, len(profile.PinnedRepositories))
		for _, repo := range profile.PinnedRepositories {
			pinned = append(pinned, termui.TerminalCommentText(repo))
		}
		fields = append(fields, termui.DetailField{Label: "Pinned", Value: strings.Join(pinned, ", ")})
	}
	if profile.URI != "" {
		fields = append(fields, termui.DetailField{Label: "URI", Value: termui.TerminalCommentText(profile.URI)})
	}
	return fields
}

func renderActorActivity(writer io.Writer, activity *backend.ActorActivityResult) {
	if len(activity.Months) == 0 {
		_, _ = fmt.Fprintln(writer, "No activity.")
		return
	}
	caps := termui.DetectTerminalCaps(writer)
	if !caps.RichLayout() {
		rows := make([][]string, 0, len(activity.Months))
		for _, month := range activity.Months {
			rows = append(rows, []string{
				termui.TerminalCommentText(activityMonthLabel(month.Start)),
				strconv.Itoa(month.Commits),
				strconv.Itoa(month.CommitRepoCount),
				strconv.Itoa(len(month.Issues)),
				strconv.Itoa(len(month.Pulls)),
				strconv.Itoa(len(month.Repos)),
			})
		}
		termui.RenderPlainTable(writer, []string{"MONTH", "COMMITS", "COMMIT REPOS", "ISSUES", "PRS", "REPOS"}, rows)
		if activity.Truncated {
			_, _ = fmt.Fprintln(writer, "\n(activity truncated by server limit)")
		}
		return
	}

	theme := termui.NewTheme(caps)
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
	actorLabel := termui.SanitizeTerminalText(activity.Handle)
	if actorLabel == "" {
		actorLabel = termui.SanitizeTerminalText(activity.DID)
	} else {
		actorLabel = "@" + actorLabel
	}
	if actorLabel != "" {
		out.WriteString(theme.RenderHeaderBar(
			theme.Heading.Render(actorLabel),
			theme.RenderPill(pluralCount(len(activity.Months), "month", "months"), theme.AccentColor),
			nil,
			caps.Width,
		))
		out.WriteByte('\n')
	}

	rows := make([][]string, 0, len(activity.Months))
	for _, month := range activity.Months {
		rows = append(rows, []string{
			termui.SanitizeTerminalText(activityMonthLabel(month.Start)),
			strconv.Itoa(month.Commits),
			renderActivityBar(month.Commits, maxCommits, theme),
			strconv.Itoa(month.CommitRepoCount),
			strconv.Itoa(len(month.Issues)),
			strconv.Itoa(len(month.Pulls)),
			strconv.Itoa(len(month.Repos)),
		})
	}
	out.WriteString(termui.FormatRuledTable(
		[]string{"MONTH", "COMMITS", "ACTIVITY", "COMMIT REPOS", "ISSUES", "PRS", "REPOS"},
		rows,
		theme,
		termui.RuledTableOptions{
			RightAlign: []bool{false, true, false, true, true, true, true},
			PreStyled:  []bool{false, false, true, false, false, false, false},
		},
	))

	footerParts := []string{
		pluralCount(totalCommits, "commit", "commits"),
		pluralCount(totalIssues, "issue", "issues"),
		pluralCount(totalPulls, "PR", "PRs"),
		pluralCount(totalRepos, "repo", "repos"),
	}
	if activity.Truncated {
		footerParts = append(footerParts, theme.Warning.Render("truncated by server limit"))
	}
	out.WriteString(theme.RenderSummaryFooter(footerParts...))
	_ = termui.WriteStyledWithCaps(writer, caps, out.String())
}

func activityMonthLabel(start string) string {
	if len(start) >= 7 {
		return start[:7]
	}
	return start
}

func renderActivityBar(commits, maxCommits int, theme termui.UITheme) string {
	const maxBarWidth = 14
	if commits <= 0 || maxCommits <= 0 {
		return theme.Subtle.Render("·")
	}
	filled := max(1, (commits*maxBarWidth+maxCommits/2)/maxCommits)
	bar := strings.Repeat("▇", filled)
	if !theme.Caps.ColorEnabled {
		return bar
	}
	return lipgloss.NewStyle().Foreground(theme.AccentColor).Render(bar)
}

func renderActorSearch(writer io.Writer, found *backend.ActorSearchResult) {
	if len(found.Actors) == 0 {
		_, _ = fmt.Fprintln(writer, "No matching actors.")
		return
	}
	rows := make([][]string, 0, len(found.Actors))
	for _, actor := range found.Actors {
		rows = append(rows, []string{
			termui.SanitizeTerminalText(actor.Handle),
			termui.SanitizeTerminalText(actor.DID),
		})
	}
	caps := termui.DetectTerminalCaps(writer)
	if !caps.RichLayout() {
		termui.RenderPlainTable(writer, []string{"HANDLE", "DID"}, rows)
		return
	}
	theme := termui.NewTheme(caps)
	out := termui.FormatRuledTable([]string{"HANDLE", "DID"}, rows, theme, termui.RuledTableOptions{})
	out += theme.RenderSummaryFooter(pluralCount(len(found.Actors), "actor", "actors"))
	_ = termui.WriteStyledWithCaps(writer, caps, out)
}

func renderLatestCommit(writer io.Writer, commit *backend.LatestCommitResult) {
	plainFields := []termui.DetailField{
		{Label: "DID", Value: termui.TerminalCommentText(commit.DID)},
		{Label: "Host", Value: fmt.Sprintf("%s (%s)", termui.TerminalCommentText(commit.Host), commit.HostKind)},
		{Label: "Rev", Value: termui.TerminalCommentText(commit.Rev)},
		{Label: "Time", Value: termui.LocalTimestamp(commit.Time)},
		{Label: "CID", Value: termui.TerminalCommentText(commit.CID)},
	}
	theme := termui.ThemeFor(writer)
	termui.RenderDetailDocument(writer, termui.DetailDocument{
		Title:      termui.SanitizeTerminalText(commit.Host),
		Identifier: termui.SanitizeTerminalText(commit.Rev),
		State:      commit.HostKind,
		Meta:       []string{termui.LocalTimestamp(commit.Time)},
		Fields: []termui.DetailField{
			{Label: "DID", Value: theme.Muted.Render(termui.SanitizeTerminalText(commit.DID))},
			{Label: "CID", Value: theme.Muted.Render(termui.SanitizeTerminalText(commit.CID))},
		},
		PlainFields: plainFields,
	})
}

func NewKnotCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:   "knot",
		Short: "Inspect Tangled knot servers, health, and members",
	}
	command.AddCommand(
		newKnotInfoCommand(service),
		newKnotMembersCommand(service),
	)
	return command
}

func newKnotInfoCommand(service *app.Service) *cobra.Command {
	var publicOnly bool
	command := &cobra.Command{
		Use:   "info <host|did>",
		Short: "Describe a Knot server and probe its health",
		Long:  "Call org.tangled.knot.describeKnot and probe /xrpc/_health on a Knot server.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			info, err := service.KnotInfo(cmd.Context(), args[0], backend.KnotProbeOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, info, func(result *backend.KnotInfoResult) {
				renderKnotInfo(cmd.OutOrStdout(), result)
			})
		},
	}
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict probes to public HTTPS endpoints (unless approved in TG_KNOT_ALLOW_PRIVATE)")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func newKnotMembersCommand(service *app.Service) *cobra.Command {
	var limit int
	var cursor string
	var publicOnly bool
	command := &cobra.Command{
		Use:   "members <host|did>",
		Short: "List members of a Knot server",
		Long:  "List one page of org.tangled.knot.member records from a Knot server's did:web repository.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > 100 {
				return errors.New("knot members limit must be between 1 and 100")
			}
			members, err := service.KnotMembers(cmd.Context(), args[0], backend.KnotProbeOptions{
				PublicOnly: publicOnly,
				Limit:      limit,
				Cursor:     cursor,
			})
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, members, func(result *backend.KnotMemberListResult) {
				renderKnotMembers(cmd.OutOrStdout(), result)
			})
		},
	}
	command.Flags().IntVarP(&limit, "limit", "L", 50, "Maximum number of members to return (1-100)")
	command.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor from a previous page")
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict probes to public HTTPS endpoints (unless approved in TG_KNOT_ALLOW_PRIVATE)")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func renderKnotInfo(writer io.Writer, info *backend.KnotInfoResult) {
	healthValue := "unhealthy"
	state := "unhealthy"
	var meta []string
	if info.Healthy {
		state = "healthy"
		healthValue = fmt.Sprintf("ok (HTTP %d, %dms)", info.HealthStatus, info.HealthLatencyMs)
		meta = append(meta, fmt.Sprintf("HTTP %d", info.HealthStatus), fmt.Sprintf("%dms", info.HealthLatencyMs))
	} else if info.HealthError != "" {
		healthValue = "unhealthy (" + termui.TerminalCommentText(info.HealthError) + ")"
		meta = append(meta, termui.SanitizeTerminalText(info.HealthError))
	}
	if info.Version != "" {
		meta = append(meta, "v"+strings.TrimPrefix(termui.SanitizeTerminalText(info.Version), "v"))
	}
	if info.Legacy {
		meta = append(meta, "legacy")
	}

	plainFields := []termui.DetailField{
		{Label: "Host", Value: termui.TerminalCommentText(info.Host)},
	}
	var fields []termui.DetailField
	if info.DID != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "DID", Value: termui.TerminalCommentText(info.DID)})
		fields = append(fields, termui.DetailField{Label: "DID", Value: termui.SanitizeTerminalText(info.DID)})
	}
	if info.Version != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Version", Value: termui.TerminalCommentText(info.Version)})
	}
	if info.Legacy {
		plainFields = append(plainFields, termui.DetailField{Label: "Legacy", Value: "true"})
	}
	if len(info.Capabilities) > 0 {
		caps := termui.TerminalCommentText(strings.Join(info.Capabilities, ", "))
		plainFields = append(plainFields, termui.DetailField{Label: "Capabilities", Value: caps})
		fields = append(fields, termui.DetailField{Label: "Capabilities", Value: caps})
	}
	if info.ContactEmail != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Contact", Value: termui.TerminalCommentText(info.ContactEmail)})
		fields = append(fields, termui.DetailField{Label: "Contact", Value: termui.SanitizeTerminalText(info.ContactEmail)})
	}
	if info.PrivacyPolicy != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Privacy Policy", Value: termui.TerminalCommentText(info.PrivacyPolicy)})
		fields = append(fields, termui.DetailField{Label: "Privacy Policy", Value: termui.SanitizeTerminalText(info.PrivacyPolicy)})
	}
	if info.TermsOfService != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Terms of Service", Value: termui.TerminalCommentText(info.TermsOfService)})
		fields = append(fields, termui.DetailField{Label: "Terms of Service", Value: termui.SanitizeTerminalText(info.TermsOfService)})
	}
	plainFields = append(plainFields, termui.DetailField{Label: "Health", Value: healthValue})

	termui.RenderDetailDocument(writer, termui.DetailDocument{
		Title:       termui.SanitizeTerminalText(info.Host),
		State:       state,
		Meta:        meta,
		Fields:      fields,
		PlainFields: plainFields,
	})
}

func renderKnotMembers(writer io.Writer, result *backend.KnotMemberListResult) {
	caps := termui.DetectTerminalCaps(writer)
	rich := caps.RichLayout()
	rows := make([][]string, 0, len(result.Items))
	for _, member := range result.Items {
		handle := member.Handle
		if handle == "" {
			handle = "-"
			if rich {
				handle = "—"
			}
		}
		created := termui.LocalTimestamp(member.CreatedAt)
		if rich {
			created = termui.ShortDate(member.CreatedAt)
		}
		rows = append(rows, []string{
			termui.TerminalCommentText(handle),
			termui.TerminalCommentText(member.DID),
			termui.TerminalCommentText(created),
		})
	}
	if !rich {
		termui.RenderTable(writer, []string{"HANDLE", "DID", "CREATED"}, rows, "No knot members.")
		if result.Cursor != "" {
			_, _ = fmt.Fprintf(writer, "\nNext cursor: %s\n", termui.TerminalCommentText(result.Cursor))
		}
		return
	}
	theme := termui.NewTheme(caps)
	if len(rows) == 0 {
		out := theme.Muted.Render("No knot members.") + "\n"
		if result.Cursor != "" {
			out += theme.RenderSummaryFooter("next cursor " + termui.SanitizeTerminalText(result.Cursor))
		}
		_ = termui.WriteStyledWithCaps(writer, caps, out)
		return
	}
	out := termui.FormatRuledTable([]string{"HANDLE", "DID", "CREATED"}, rows, theme, termui.RuledTableOptions{})
	parts := []string{pluralCount(len(result.Items), "member", "members")}
	if result.Cursor != "" {
		parts = append(parts, "next cursor "+termui.SanitizeTerminalText(result.Cursor))
	}
	out += theme.RenderSummaryFooter(parts...)
	_ = termui.WriteStyledWithCaps(writer, caps, out)
}

func NewIdentityCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:               "identity <did|handle>",
		Short:             "Resolve and classify a DID or handle",
		Long:              "Resolve a DID or handle and classify it as account, repo, knot, or spindle along with its service endpoints.",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := service.InspectIdentity(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(ident *backend.IdentityResult) {
				renderIdentity(cmd.OutOrStdout(), ident)
			})
		},
	}
}

func renderIdentity(writer io.Writer, ident *backend.IdentityResult) {
	plainFields := []termui.DetailField{
		{Label: "DID", Value: termui.TerminalCommentText(ident.DID)},
		{Label: "Kind", Value: termui.TerminalCommentText(ident.Kind)},
	}
	var fields []termui.DetailField
	if ident.Handle != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Handle", Value: termui.TerminalCommentText(ident.Handle)})
	}
	if ident.PDS != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "PDS", Value: termui.TerminalCommentText(ident.PDS)})
		fields = append(fields, termui.DetailField{Label: "PDS", Value: termui.SanitizeTerminalText(ident.PDS)})
	}
	if ident.Knot != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Knot", Value: termui.TerminalCommentText(ident.Knot)})
		fields = append(fields, termui.DetailField{Label: "Knot", Value: termui.SanitizeTerminalText(ident.Knot)})
	}
	if ident.Spindle != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "Spindle", Value: termui.TerminalCommentText(ident.Spindle)})
		fields = append(fields, termui.DetailField{Label: "Spindle", Value: termui.SanitizeTerminalText(ident.Spindle)})
	}

	title := termui.SanitizeTerminalText(ident.DID)
	identifier := ""
	if ident.Handle != "" {
		title = "@" + termui.SanitizeTerminalText(ident.Handle)
		identifier = termui.SanitizeTerminalText(ident.DID)
	}
	termui.RenderDetailDocument(writer, termui.DetailDocument{
		Title:       title,
		Identifier:  identifier,
		State:       ident.Kind,
		Fields:      fields,
		PlainFields: plainFields,
	})

	if len(ident.Services) > 0 {
		if !termui.DetectTerminalCaps(writer).RichLayout() {
			_, _ = fmt.Fprintln(writer)
		}
		rows := make([][]string, 0, len(ident.Services))
		for _, svc := range ident.Services {
			rows = append(rows, []string{
				termui.TerminalCommentText(svc.ID),
				termui.TerminalCommentText(svc.Type),
				termui.TerminalCommentText(svc.Endpoint),
			})
		}
		termui.RenderTable(writer, []string{"SERVICE", "TYPE", "ENDPOINT"}, rows, "")
	}
}

func NewRecordCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:   "record",
		Short: "Inspect ATProto records and Knot edit history",
	}
	command.AddCommand(
		newRecordGetCommand(service),
		newRecordListCommand(service),
		newRecordHistoryCommand(service),
	)
	return command
}

func newRecordGetCommand(service *app.Service) *cobra.Command {
	var publicOnly bool
	command := &cobra.Command{
		Use:   "get <at-uri>",
		Short: "Fetch an ATProto record from its Knot or PDS",
		Long:  "Fetch a record by AT-URI, automatically routing repository DIDs to their Knot and account DIDs to their PDS.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := service.GetRecord(cmd.Context(), args[0], backend.RecordProbeOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(record *backend.RecordResult) {
				renderRecordResult(cmd.OutOrStdout(), record)
			})
		},
	}
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict direct reads to public HTTPS endpoints")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func newRecordListCommand(service *app.Service) *cobra.Command {
	var limit int
	var cursor string
	var publicOnly bool
	command := &cobra.Command{
		Use:               "list <did|handle> <collection>",
		Short:             "List records in a collection from a Knot or PDS",
		Long:              "List one page of records for a DID or handle and collection NSID, routing repository DIDs to their Knot and account DIDs to their PDS.",
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > 100 {
				return errors.New("record list limit must be between 1 and 100")
			}
			result, err := service.ListRecords(cmd.Context(), args[0], args[1], limit, cursor, backend.RecordProbeOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(list *backend.RecordListResult) {
				renderRecordListResult(cmd.OutOrStdout(), list)
			})
		},
	}
	command.Flags().IntVarP(&limit, "limit", "L", 50, "Maximum number of records to return (1-100)")
	command.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor from a previous page")
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict direct reads to public HTTPS endpoints")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func newRecordHistoryCommand(service *app.Service) *cobra.Command {
	var includeValues bool
	var publicOnly bool
	command := &cobra.Command{
		Use:   "history <at-uri>",
		Short: "Show a Knot record's edit history and PDS attestations",
		Long:  "List every Knot revision of a record (oldest first) and check each editor's PDS for a matching org.tangled.graph.attestation record.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := service.RecordHistory(cmd.Context(), args[0], backend.RecordHistoryOptions{
				IncludeValues: includeValues,
				PublicOnly:    publicOnly,
			})
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(history *backend.RecordHistoryResult) {
				renderRecordHistory(cmd.OutOrStdout(), history)
			})
		},
	}
	command.Flags().BoolVar(&includeValues, "values", false, "Fetch and include each revision's JSON value from the Knot")
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict direct reads to public HTTPS endpoints")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func renderRecordResult(writer io.Writer, record *backend.RecordResult) {
	plainFields := []termui.DetailField{
		{Label: "URI", Value: termui.TerminalCommentText(record.URI)},
		{Label: "Host", Value: fmt.Sprintf("%s (%s)", termui.TerminalCommentText(record.Host), record.HostKind)},
	}
	var fields []termui.DetailField
	if record.CID != "" {
		plainFields = append(plainFields, termui.DetailField{Label: "CID", Value: termui.TerminalCommentText(record.CID)})
		fields = append(fields, termui.DetailField{Label: "CID", Value: termui.SanitizeTerminalText(record.CID)})
	}
	termui.RenderDetailDocument(writer, termui.DetailDocument{
		Title:       termui.SanitizeTerminalText(record.URI),
		State:       record.HostKind,
		Meta:        []string{termui.SanitizeTerminalText(record.Host)},
		Fields:      fields,
		PlainFields: plainFields,
	})
	if len(record.Value) > 0 {
		renderRecordJSONPayload(writer, record.Value)
	}
}

func renderRecordJSONPayload(writer io.Writer, raw []byte) {
	caps := termui.DetectTerminalCaps(writer)
	var pretty bytes.Buffer
	text := termui.TerminalCommentText(string(raw))
	if json.Indent(&pretty, raw, "", "  ") == nil {
		text = termui.TerminalCommentText(pretty.String())
	}
	if !caps.RichLayout() {
		_, _ = fmt.Fprintf(writer, "\n%s\n", text)
		return
	}
	theme := termui.NewTheme(caps)
	width := caps.Width
	if width <= 0 {
		width = termui.DefaultTerminalWidth
	}
	_ = termui.WriteStyledWithCaps(writer, caps, "\n"+theme.RenderRule(width)+"\n\n"+termui.HighlightJSON(text, theme)+"\n")
}

func renderRecordListResult(writer io.Writer, list *backend.RecordListResult) {
	caps := termui.DetectTerminalCaps(writer)
	rich := caps.RichLayout()
	rows := make([][]string, 0, len(list.Items))
	for _, item := range list.Items {
		cidVal := item.CID
		if cidVal == "" {
			cidVal = "-"
			if rich {
				cidVal = "—"
			}
		}
		rows = append(rows, []string{
			termui.TerminalCommentText(item.URI),
			termui.TerminalCommentText(cidVal),
		})
	}
	if !rich {
		termui.RenderTable(writer, []string{"URI", "CID"}, rows, "No records found.")
		if list.Cursor != "" {
			_, _ = fmt.Fprintf(writer, "\nNext cursor: %s\n", termui.TerminalCommentText(list.Cursor))
		}
		return
	}
	theme := termui.NewTheme(caps)
	if len(rows) == 0 {
		out := theme.Muted.Render("No records found.") + "\n"
		if list.Cursor != "" {
			out += theme.RenderSummaryFooter("next cursor " + termui.SanitizeTerminalText(list.Cursor))
		}
		_ = termui.WriteStyledWithCaps(writer, caps, out)
		return
	}
	header := []string{"URI", "CID"}
	if caps.Width > 0 && termui.TotalColumnsWidth(termui.MeasureTableColumnWidths(header, rows, termui.RuledTableOptions{})) > caps.Width {
		header[0] = "RKEY"
		for i := range rows {
			rows[i][0] = termui.ShortRecordKey(rows[i][0])
		}
	}
	out := termui.FormatRuledTable(header, rows, theme, termui.RuledTableOptions{})
	parts := []string{pluralCount(len(list.Items), "record", "records")}
	if list.Cursor != "" {
		parts = append(parts, "next cursor "+termui.SanitizeTerminalText(list.Cursor))
	}
	out += theme.RenderSummaryFooter(parts...)
	_ = termui.WriteStyledWithCaps(writer, caps, out)
}

func renderRecordHistory(writer io.Writer, history *backend.RecordHistoryResult) {
	caps := termui.DetectTerminalCaps(writer)
	rows := buildRecordHistoryRows(history.Versions, caps.RichLayout())
	header := []string{"CHANGE", "EDITOR", "CID", "ATTESTATION", "CREATED"}
	termui.RenderTableWithPlainOrder(writer, header, rows, "No recorded versions.", 0, 1, 4, 2, 3)
	renderRecordHistoryValues(writer, caps, history.Versions)
	renderRecordHistoryWarnings(writer, caps, history.UnreadEditors)
}

func buildRecordHistoryRows(versions []backend.RecordHistoryEntry, interactive bool) [][]string {
	rows := make([][]string, 0, len(versions))
	for _, v := range versions {
		status := "unattested"
		if v.Attested {
			status = "attested"
		}
		if interactive {
			status = termui.StateLabelWithSymbol(status)
		}
		cidVal := v.CID
		if v.Deleted {
			cidVal = "(deleted)"
		}
		created := termui.LocalTimestamp(v.CreatedAt)
		if interactive {
			created = termui.ShortDate(v.CreatedAt)
		}
		rows = append(rows, []string{
			termui.TerminalCommentText(v.ChangeID),
			termui.TerminalCommentText(v.Editor),
			termui.TerminalCommentText(cidVal),
			status,
			termui.TerminalCommentText(created),
		})
	}
	return rows
}

func renderRecordHistoryValues(writer io.Writer, caps termui.TerminalCaps, versions []backend.RecordHistoryEntry) {
	theme := termui.NewTheme(caps)
	for _, v := range versions {
		if len(v.Value) == 0 {
			continue
		}
		var pretty bytes.Buffer
		text := termui.TerminalCommentText(string(v.Value))
		if json.Indent(&pretty, v.Value, "", "  ") == nil {
			text = termui.TerminalCommentText(pretty.String())
		}
		if caps.RichLayout() {
			_ = termui.WriteStyledWithCaps(writer, caps, "\n"+theme.Heading.Render("Change "+termui.SanitizeTerminalText(v.ChangeID))+"\n"+termui.HighlightJSON(text, theme)+"\n")
			continue
		}
		_, _ = fmt.Fprintf(writer, "\nChange %s:\n%s\n", termui.TerminalCommentText(v.ChangeID), text)
	}
}

func renderRecordHistoryWarnings(writer io.Writer, caps termui.TerminalCaps, unread []backend.RecordHistoryUnread) {
	for _, u := range unread {
		if caps.RichLayout() {
			termui.RenderWarning(writer, fmt.Sprintf("could not read attestations for %s: %s", termui.SanitizeTerminalText(u.Editor), termui.SanitizeTerminalText(u.Error)))
			continue
		}
		_, _ = fmt.Fprintf(writer, "\nwarning: could not read attestations for %s: %s\n", termui.TerminalCommentText(u.Editor), termui.TerminalCommentText(u.Error))
	}
}

func NewStreamCommand(service *app.Service) *cobra.Command {
	var repoFlag string
	var actors []string
	var collections []string
	var issueRKey string
	var pullRKey string
	var since string
	var limit int
	var timeout time.Duration
	var noReconnect bool
	var pretty bool

	command := &cobra.Command{
		Use:   "stream",
		Short: "Stream live Tangled events from Jetstream",
		Long:  "Subscribe to Tangled's Jetstream firehose with optional repository, actor, ticket, collection, cursor, timeout, and reconnect controls. Defaults to org.tangled.* when no DID or collection filter is provided. Without --issue/--pr, --repo and --actor combine as a union of DIDs; with --issue or --pr, --actor restricts matches within that ticket scope.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, ticketRKey, detectTarget, err := resolveStreamTicketTarget(cmd.Context(), service, repoFlag, issueRKey, pullRKey)
			if err != nil {
				return err
			}
			if err = validateStreamFlags(cmd, pretty, timeout); err != nil {
				return err
			}
			mode, err := resolveStreamOutputMode(cmd, pretty)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			encoder := json.NewEncoder(out)

			return service.StreamEvents(cmd.Context(), backend.StreamOptions{
				Target:       target,
				DetectTarget: detectTarget,
				Actors:       actors,
				Collections:  collections,
				TicketRKey:   ticketRKey,
				Since:        since,
				Limit:        limit,
				Timeout:      timeout,
				NoReconnect:  noReconnect,
			}, func(event backend.StreamEvent) error {
				return writeStreamEvent(cmd, out, encoder, event, mode, pretty)
			})
		},
	}

	command.Flags().StringVarP(&repoFlag, "repo", "R", "", "Filter events for a repository (handle/repo or did:plc:...)")
	command.Flags().StringArrayVar(&actors, "actor", nil, "Filter events by account handle or DID (repeatable)")
	_ = command.RegisterFlagCompletionFunc("actor", termui.CompleteHandleFlag(service))
	command.Flags().StringArrayVar(&collections, "collection", nil, "Filter by shorthand (refs, ticket, comment, reaction, artifact, patch), NSID, or prefix.* (repeatable or comma-separated)")
	_ = command.RegisterFlagCompletionFunc("collection", func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return completeStreamCollections(toComplete), cobra.ShellCompDirectiveNoSpace | cobra.ShellCompDirectiveNoFileComp
	})
	command.Flags().StringVar(&issueRKey, "issue", "", "Scope stream to activity on a single issue (record key, Tangled URL, or at:// URI)")
	command.Flags().StringVar(&pullRKey, "pr", "", "Scope stream to activity on a single pull request (record key, Tangled URL, or at:// URI)")
	command.Flags().StringVar(&since, "since", "", "Replay from RFC3339 timestamp or Unix microsecond cursor")
	command.Flags().IntVar(&limit, "limit", 0, "Stop after emitting this many events (0 for unlimited)")
	command.Flags().DurationVar(&timeout, "timeout", 0, "Stop and exit with status 8 if the stream does not finish within this duration (e.g. 30s, 2m)")
	command.Flags().BoolVar(&noReconnect, "no-reconnect", false, "Exit when the connection closes instead of reconnecting")
	command.Flags().BoolVar(&pretty, "pretty", false, "Pretty-print each event as indented JSON (implies --json)")
	return command
}

func resolveStreamTicketTarget(ctx context.Context, service *app.Service, repoFlag, issueRKey, pullRKey string) (*backend.Target, string, bool, error) {
	if issueRKey != "" && pullRKey != "" {
		return nil, "", false, errors.New("--issue and --pr cannot be used together")
	}
	if issueRKey != "" {
		target, rkey, err := service.ResolveOptionalTicketRef(ctx, repoFlag, issueRKey, backend.TicketKindIssue)
		if err != nil {
			return nil, "", false, err
		}
		return target, rkey, target == nil, nil
	}
	if pullRKey != "" {
		target, rkey, err := service.ResolveOptionalTicketRef(ctx, repoFlag, pullRKey, backend.TicketKindPull)
		if err != nil {
			return nil, "", false, err
		}
		return target, rkey, target == nil, nil
	}
	if repoFlag != "" {
		parsed, err := backend.ParseTarget(repoFlag)
		if err != nil {
			return nil, "", false, err
		}
		return &parsed, "", false, nil
	}
	return nil, "", false, nil
}

func validateStreamFlags(cmd *cobra.Command, pretty bool, timeout time.Duration) error {
	mdOut, _ := cmd.Flags().GetBool("markdown")
	if pretty && mdOut {
		return errors.New("--pretty and --markdown cannot be used together")
	}
	if pretty && cmd.Flags().Changed("template") {
		return errors.New("--pretty and --template cannot be used together")
	}
	if cmd.Flags().Changed("timeout") && timeout <= 0 {
		return errors.New("stream --timeout must be greater than zero")
	}
	return nil
}

func resolveStreamOutputMode(cmd *cobra.Command, pretty bool) (termui.ResolvedOutputMode, error) {
	if pretty {
		return termui.ResolvedOutputMode{Kind: termui.OutputJSON, Choice: "json"}, nil
	}
	return termui.ResolveOutputMode(cmd)
}

func writeStreamEvent(cmd *cobra.Command, out io.Writer, encoder *json.Encoder, event backend.StreamEvent, mode termui.ResolvedOutputMode, pretty bool) error {
	if pretty {
		return termui.RenderJSON(out, event)
	}
	switch mode.Kind {
	case termui.OutputJSON:
		return encoder.Encode(event)
	case termui.OutputMarkdown:
		return renderStreamEventMarkdown(out, event)
	case termui.OutputTemplate:
		if mode.Inline {
			return termui.RenderDynamicInlineTemplate(cmd, mode, event, termui.TemplateMeta{})
		}
		return renderStreamEvent(out, event)
	case termui.OutputHuman:
		return renderStreamEvent(out, event)
	}
	return nil
}

func completeStreamCollections(toComplete string) []string {
	prefix := ""
	current := toComplete
	used := map[string]bool{}
	if idx := strings.LastIndex(toComplete, ","); idx >= 0 {
		prefix = toComplete[:idx+1]
		current = toComplete[idx+1:]
		for part := range strings.SplitSeq(toComplete[:idx], ",") {
			if name := strings.ToLower(strings.TrimSpace(part)); name != "" {
				used[name] = true
			}
		}
	}
	currentLower := strings.ToLower(strings.TrimSpace(current))
	shorthands := backend.StreamCollectionShorthands()
	candidates := make([]string, 0, len(shorthands))
	for _, item := range shorthands {
		if used[item.Name] || used[strings.ToLower(item.Collection)] {
			continue
		}
		if strings.HasPrefix(item.Name, currentLower) {
			candidates = append(candidates, prefix+item.Name+"\t"+item.Collection)
		}
	}
	return candidates
}

func renderStreamEvent(writer io.Writer, event backend.StreamEvent) error {
	caps := termui.DetectTerminalCaps(writer)
	if caps.RichLayout() {
		return renderInteractiveStreamEvent(writer, caps, event)
	}
	return renderPlainStreamEvent(writer, event)
}

func renderPlainStreamEvent(writer io.Writer, event backend.StreamEvent) error {
	ts := termui.TerminalCommentText(termui.LocalTimestamp(event.Time))
	if ts == "" {
		ts = "-"
	}
	switch event.Kind {
	case "commit":
		line := fmt.Sprintf("%s  commit/%s  %s", ts, termui.TerminalCommentText(event.Operation), termui.TerminalCommentText(event.URI))
		if event.CID != "" {
			line += "  " + termui.TerminalCommentText(event.CID)
		}
		_, err := fmt.Fprintln(writer, line)
		return err
	case "identity":
		_, err := fmt.Fprintf(writer, "%s  identity  %s  handle=%s\n", ts, termui.TerminalCommentText(event.DID), termui.TerminalCommentText(event.Handle))
		return err
	case "account":
		active := false
		if event.Active != nil {
			active = *event.Active
		}
		line := fmt.Sprintf("%s  account  %s  active=%t", ts, termui.TerminalCommentText(event.DID), active)
		if event.Status != "" {
			line += "  status=" + termui.TerminalCommentText(event.Status)
		}
		_, err := fmt.Fprintln(writer, line)
		return err
	default:
		_, err := fmt.Fprintf(writer, "%s  %s  %s\n", ts, termui.TerminalCommentText(event.Kind), termui.TerminalCommentText(event.DID))
		return err
	}
}

func renderInteractiveStreamEvent(writer io.Writer, caps termui.TerminalCaps, event backend.StreamEvent) error {
	theme := termui.NewTheme(caps)
	ts := termui.SanitizeTerminalText(termui.LocalTimestamp(event.Time))
	if ts == "" {
		ts = "—"
	}
	tsRendered := theme.Muted.Render(ts)

	var body string
	switch event.Kind {
	case "commit":
		op := termui.SanitizeTerminalText(event.Operation)
		badge := renderStreamOpBadge(theme, op)
		body = badge + "  " + theme.Identifier.Render(termui.SanitizeTerminalText(event.URI))
		if event.CID != "" {
			body += "  " + theme.Subtle.Render(termui.SanitizeTerminalText(event.CID))
		}
	case "identity":
		badge := theme.RenderPill("identity", theme.MergedColor)
		body = badge + "  " + theme.Bold.Render(termui.SanitizeTerminalText(event.Handle)) + "  " + theme.Muted.Render(termui.SanitizeTerminalText(event.DID))
	case "account":
		active := event.Active != nil && *event.Active
		badge := theme.RenderPill("account", theme.DraftColor)
		meta := fmt.Sprintf("active=%t", active)
		if event.Status != "" {
			meta += "  status=" + termui.SanitizeTerminalText(event.Status)
		}
		body = badge + "  " + theme.Identifier.Render(termui.SanitizeTerminalText(event.DID)) + "  " + theme.Muted.Render(meta)
	default:
		badge := theme.RenderPill(termui.SanitizeTerminalText(event.Kind), nil)
		body = badge + "  " + theme.Identifier.Render(termui.SanitizeTerminalText(event.DID))
	}
	return termui.WriteStyledWithCaps(writer, caps, tsRendered+"  "+body+"\n")
}

func renderStreamOpBadge(theme termui.UITheme, op string) string {
	symbol := "●"
	switch strings.ToLower(op) {
	case "create":
		symbol = "+"
	case "update":
		symbol = "~"
	case "delete":
		symbol = "-"
	}
	label := symbol + " " + op
	if !theme.Caps.ColorEnabled {
		return label
	}
	if c := theme.StateColor(op); c != nil {
		return lipgloss.NewStyle().Foreground(c).Bold(true).Render(label)
	}
	return theme.Muted.Render(label)
}

func renderStreamEventMarkdown(writer io.Writer, event backend.StreamEvent) error {
	var parts []string
	if event.Time != "" {
		parts = append(parts, termui.EscapeMarkdownInline(event.Time))
	}
	switch event.Kind {
	case "commit":
		parts = append(parts, termui.MarkdownCode("commit/"+event.Operation), termui.MarkdownCode(event.URI))
		if event.CID != "" {
			parts = append(parts, termui.MarkdownCode(event.CID))
		}
	case "identity":
		parts = append(parts, termui.MarkdownCode("identity"), termui.MarkdownCode(event.DID))
		if event.Handle != "" {
			parts = append(parts, "handle="+termui.EscapeMarkdownInline(event.Handle))
		}
	case "account":
		active := false
		if event.Active != nil {
			active = *event.Active
		}
		parts = append(parts, termui.MarkdownCode("account"), termui.MarkdownCode(event.DID), fmt.Sprintf("active=%t", active))
		if event.Status != "" {
			parts = append(parts, "status="+termui.EscapeMarkdownInline(event.Status))
		}
	default:
		parts = append(parts, termui.MarkdownCode(event.Kind), termui.MarkdownCode(event.DID))
	}
	_, err := fmt.Fprintf(writer, "- %s\n", strings.Join(parts, " "))
	return err
}

func NewAPICommand(service *app.Service) *cobra.Command {
	var fields []string
	var method string

	command := &cobra.Command{
		Use:     "api <nsid>",
		Aliases: []string{"xrpc"},
		Short:   "Call an XRPC method on the appview",
		Long: "Call an XRPC GET or unauthenticated POST method on the configured Tangled appview (default: https://api.tangled.org).\n\n" +
			"For GET requests, repeatable -f/--field KEY=VALUE flags are sent as query parameters (repeating a key sends multiple query parameters). " +
			"For POST requests, -f/--field KEY=VALUE flags build a top-level JSON object where valid JSON values (numbers, booleans, null, arrays, objects, quoted strings) are encoded as JSON and other values are encoded as strings (repeating a key overrides the previous value).\n\n" +
			"By default, JSON responses are pretty-printed directly to stdout (falling back to compact JSON for deeply nested or very large payloads); non-JSON responses are escaped on interactive terminals and written verbatim when redirected. Pass --json for a structured envelope including status and content type, or --markdown for Markdown output.\n\n" +
			"GET requests follow --read-auth / --anonymous. POST requests are sent without viewer or service auth; procedures requiring authentication (such as private enrichment or Pocket writes) need a dedicated command or authenticated client.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.EqualFold(strings.TrimSpace(method), "post") {
				if err := termui.PreflightDynamicTemplate(cmd, &backend.APIResult{}); err != nil {
					return err
				}
			}
			result, err := service.CallAPI(cmd.Context(), backend.APIOptions{
				NSID:   args[0],
				Method: method,
				Fields: fields,
			})
			if err != nil {
				return err
			}
			mode, err := termui.ResolveOutputMode(cmd)
			if err != nil {
				return err
			}
			if mode.Kind == termui.OutputHuman {
				return renderAPIResult(cmd.OutOrStdout(), result)
			}
			if mode.Kind == termui.OutputJSON && len(result.Data) > 0 && !termui.CanPrettyIndentJSON(result.Data, termui.MaxPrettyJSONDepth, termui.MaxPrettyJSONOutputBytes) {
				return renderCompactAPIEnvelope(cmd.OutOrStdout(), result)
			}
			return termui.Output(cmd, result, func(res *backend.APIResult) {
				_ = renderAPIResult(cmd.OutOrStdout(), res)
			})
		},
	}

	command.Flags().StringArrayVarP(&fields, "field", "f", nil, "Query parameter for GET, or JSON field for POST as KEY=VALUE (repeatable)")
	command.Flags().StringVarP(&method, "method", "X", "get", "HTTP method: get or post")
	_ = command.RegisterFlagCompletionFunc("method", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return []string{"get", "post"}, cobra.ShellCompDirectiveNoFileComp
	})
	return command
}

func renderAPIResult(writer io.Writer, result *backend.APIResult) error {
	return RenderAPIResultWithCaps(writer, termui.DetectTerminalCaps(writer), termui.DetectJSONTerminalCaps(writer), result)
}

func RenderAPIResultWithCaps(writer io.Writer, termCaps, jsonCaps termui.TerminalCaps, result *backend.APIResult) error {
	if len(result.Data) > 0 {
		return renderRawJSONWithCaps(writer, termCaps, jsonCaps, result.Data)
	}
	if len(result.Raw) > 0 {
		if termCaps.Interactive {
			if _, err := io.WriteString(writer, termui.EscapeTerminalControls(result.Raw)); err != nil {
				return fmt.Errorf("write XRPC response: %w", err)
			}
			return nil
		}
		if _, err := writer.Write(result.Raw); err != nil {
			return fmt.Errorf("write XRPC response: %w", err)
		}
	}
	return nil
}

func renderRawJSONWithCaps(writer io.Writer, termCaps, jsonCaps termui.TerminalCaps, raw json.RawMessage) error {
	formatted := termui.FormatBoundedJSON(raw)
	if termCaps.Interactive {
		text := termui.EscapeJSONTerminalControls(formatted) + "\n"
		if !jsonCaps.ColorEnabled || len(text) > termui.MaxPrettyJSONOutputBytes {
			_, err := io.WriteString(writer, text)
			return err
		}
		return termui.WriteStyledWithCaps(writer, jsonCaps, termui.HighlightJSON(text, termui.NewTheme(jsonCaps)))
	}
	if _, err := writer.Write(formatted); err != nil {
		return err
	}
	_, err := writer.Write([]byte{'\n'})
	return err
}

func renderCompactAPIEnvelope(writer io.Writer, result *backend.APIResult) error {
	copyResult := *result
	copyResult.Data = termui.CompactJSONBytes(result.Data)
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(&copyResult); err != nil {
		return err
	}
	if termui.DetectTerminalCaps(writer).Interactive {
		_, err := io.WriteString(writer, termui.EscapeJSONTerminalControls(buf.Bytes()))
		return err
	}
	_, err := writer.Write(buf.Bytes())
	return err
}

type browseService interface {
	TargetFromCWD(context.Context) (backend.Target, error)
	ResolveRepoWebURL(context.Context, backend.Target) (string, error)
	IssueWebURL(context.Context, backend.Target, string) (string, error)
	PullWebURL(context.Context, backend.Target, string, ...app.ViewOptions) (string, error)
	CommentWebURL(context.Context, backend.Target, string) (string, error)
	PipelineWebURL(context.Context, backend.Target, string, string) (string, error)
}

var OpenBrowseURL = openURL

func NewBrowseCommand(service browseService) *cobra.Command {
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
defaulting to ` + backend.DefaultWebURL + `.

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
				return termui.Output(cmd, &backend.BrowseResult{URL: targetURL}, func(result *backend.BrowseResult) {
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
		var target backend.Target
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

func resolveBrowseTarget(ctx context.Context, args []string, repoFlag string, repoSet bool, service termui.CwdTargetResolver) (backend.Target, error) {
	if len(args) == 1 {
		return backend.ParseTarget(args[0])
	}
	if repoSet {
		return backend.ParseTarget(repoFlag)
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
	if !termui.IsQuiet(cmd) {
		stderr := cmd.ErrOrStderr()
		theme := termui.ThemeFor(stderr)
		_ = termui.WriteStyledWithCaps(stderr, theme.Caps, fmt.Sprintf("Opening %s in your browser.\n", termui.RenderHyperlink(theme, targetURL)))
	}
	if err := OpenBrowseURL(cmd.Context(), targetURL); err != nil {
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

const (
	narrowTreeBreakpoint  = 54
	compactTreeBreakpoint = 74
	wideTreeBreakpoint    = 100
)

type treeColumn string

const (
	treeColName    treeColumn = "NAME"
	treeColSize    treeColumn = "SIZE"
	treeColCommit  treeColumn = "COMMIT"
	treeColMessage treeColumn = "LAST COMMIT"
	treeColUpdated treeColumn = "UPDATED"
)

func renderGitTree(writer io.Writer, tree *backend.GitTreeResult) {
	renderGitTreeWithTarget(writer, tree, "")
}

func renderGitTreeWithTarget(writer io.Writer, tree *backend.GitTreeResult, displayRepo string) {
	caps := termui.DetectTerminalCaps(writer)
	if !caps.RichLayout() {
		renderPlainGitTree(writer, tree)
		return
	}

	theme := termui.NewTheme(caps)
	var out strings.Builder
	header := formatGitTreeHeader(tree, displayRepo, theme, caps.Width)

	if len(tree.Entries) == 0 {
		if header != "" {
			out.WriteString(header)
			out.WriteString("\n\n")
		}
		out.WriteString(theme.Muted.Render("Empty directory."))
		out.WriteByte('\n')
		_ = termui.WriteStyledWithCaps(writer, caps, out.String())
		return
	}

	sorted := sortGitTreeEntries(tree.Entries)
	if caps.Width > 0 && caps.Width < narrowTreeBreakpoint {
		if header != "" {
			out.WriteString(header)
			out.WriteString("\n\n")
		}
		out.WriteString(renderNarrowGitTree(sorted, theme, caps.Width))
	} else {
		if header != "" {
			out.WriteString(header)
			out.WriteByte('\n')
		}
		out.WriteString(renderInteractiveGitTreeTable(sorted, theme))
	}
	out.WriteString(formatGitTreeFooter(sorted, theme))
	_ = termui.WriteStyledWithCaps(writer, caps, out.String())
}

func renderPlainGitTree(writer io.Writer, tree *backend.GitTreeResult) {
	if len(tree.Entries) == 0 {
		_, _ = fmt.Fprintln(writer, "Empty tree.")
		return
	}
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
				commitText += " " + termui.SanitizeTerminalText(entry.LastCommit.Subject)
			}
		}
		rows = append(rows, []string{
			termui.SanitizeTerminalText(entry.Kind),
			termui.SanitizeTerminalText(entry.Name),
			sizeStr,
			commitText,
		})
	}
	termui.RenderPlainTable(writer, []string{"KIND", "NAME", "SIZE", "LAST COMMIT"}, rows)
}

func formatGitTreeHeader(tree *backend.GitTreeResult, displayRepo string, theme termui.UITheme, maxWidth int) string {
	return formatGitRepoHeader(displayRepo, tree.Repo, tree.Path, tree.Ref, tree.Source, theme, maxWidth)
}

func sortGitTreeEntries(entries []backend.GitTreeEntry) []backend.GitTreeEntry {
	sorted := slices.Clone(entries)
	slices.SortStableFunc(sorted, func(a, b backend.GitTreeEntry) int {
		if ka, kb := treeKindOrder(a.Kind), treeKindOrder(b.Kind); ka != kb {
			return ka - kb
		}
		la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name)
		if la != lb {
			return strings.Compare(la, lb)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return sorted
}

func treeKindOrder(kind string) int {
	switch kind {
	case "directory":
		return 0
	case "submodule":
		return 1
	default:
		return 2
	}
}

func renderInteractiveGitTreeTable(entries []backend.GitTreeEntry, theme termui.UITheme) string {
	cols := selectGitTreeColumns(entries, theme.Caps.Width)
	header := make([]string, len(cols))
	rightAlign := make([]bool, len(cols))
	preStyled := make([]bool, len(cols))
	var flexCols []int

	for i, col := range cols {
		header[i] = string(col)
		switch col {
		case treeColName:
			preStyled[i] = true
		case treeColSize:
			rightAlign[i] = true
			preStyled[i] = true
		case treeColCommit:
			preStyled[i] = true
		case treeColMessage:
			flexCols = append(flexCols, i)
		case treeColUpdated:
			rightAlign[i] = true
			preStyled[i] = true
		}
	}
	if nameIdx := slices.Index(cols, treeColName); nameIdx >= 0 {
		flexCols = append(flexCols, nameIdx)
	}

	rows := make([][]string, 0, len(entries))
	for _, entry := range entries {
		row := make([]string, len(cols))
		for i, col := range cols {
			row[i] = formatGitTreeCell(entry, col, theme)
		}
		rows = append(rows, row)
	}

	return termui.FormatRuledTable(header, rows, theme, termui.RuledTableOptions{
		RightAlign:  rightAlign,
		FlexColumns: flexCols,
		PreStyled:   preStyled,
	})
}

func selectGitTreeColumns(entries []backend.GitTreeEntry, width int) []treeColumn {
	hasCommits := slices.ContainsFunc(entries, func(e backend.GitTreeEntry) bool {
		return e.LastCommit != nil && (e.LastCommit.OID != "" || e.LastCommit.Subject != "")
	})
	if !hasCommits {
		return []treeColumn{treeColName, treeColSize}
	}

	hasDates := slices.ContainsFunc(entries, func(e backend.GitTreeEntry) bool {
		return e.LastCommit != nil && strings.TrimSpace(e.LastCommit.Committer.When) != ""
	})

	switch {
	case width > 0 && width < compactTreeBreakpoint:
		return []treeColumn{treeColName, treeColSize, treeColMessage}
	case width > 0 && width < wideTreeBreakpoint:
		return []treeColumn{treeColName, treeColSize, treeColCommit, treeColMessage}
	case hasDates:
		return []treeColumn{treeColName, treeColSize, treeColCommit, treeColMessage, treeColUpdated}
	default:
		return []treeColumn{treeColName, treeColSize, treeColCommit, treeColMessage}
	}
}

func formatGitTreeCell(entry backend.GitTreeEntry, col treeColumn, theme termui.UITheme) string {
	switch col {
	case treeColName:
		return formatGitTreeEntryName(entry, theme)
	case treeColSize:
		if entry.Kind == "directory" || entry.Kind == "submodule" {
			return theme.Subtle.Render("—")
		}
		return theme.Muted.Render(termui.FormatByteSize(entry.Size))
	case treeColCommit:
		if entry.LastCommit == nil || entry.LastCommit.OID == "" {
			return theme.Subtle.Render("—")
		}
		return theme.CommitHash.Render(termui.ShortCommit(termui.SanitizeTerminalText(entry.LastCommit.OID)))
	case treeColMessage:
		if entry.LastCommit == nil || entry.LastCommit.Subject == "" {
			return "—"
		}
		return termui.SanitizeTerminalText(entry.LastCommit.Subject)
	case treeColUpdated:
		if entry.LastCommit == nil {
			return theme.Subtle.Render("—")
		}
		age := termui.RelativeTime(entry.LastCommit.Committer.When)
		if age == "" {
			return theme.Subtle.Render("—")
		}
		return theme.Muted.Render(age)
	default:
		return ""
	}
}

func formatGitTreeEntryName(entry backend.GitTreeEntry, theme termui.UITheme) string {
	name := termui.SanitizeTerminalText(entry.Name)
	switch entry.Kind {
	case "directory":
		glyph := "▸"
		if theme.Caps.ColorEnabled {
			glyph = lipgloss.NewStyle().Foreground(theme.AccentColor).Render(glyph)
		}
		return glyph + " " + theme.Directory.Render(name) + theme.Subtle.Render("/")
	case "submodule":
		glyph := "◆"
		if theme.Caps.ColorEnabled {
			glyph = theme.Submodule.Render(glyph)
		}
		return glyph + " " + theme.Submodule.Render(name) + theme.Subtle.Render("@")
	case "symlink":
		glyph := "→"
		if theme.Caps.ColorEnabled {
			glyph = theme.Symlink.Render(glyph)
		}
		return glyph + " " + theme.Symlink.Render(name)
	default:
		return theme.Subtle.Render("·") + " " + theme.Title.Render(name)
	}
}

func renderNarrowGitTree(entries []backend.GitTreeEntry, theme termui.UITheme, maxWidth int) string {
	var out strings.Builder
	contentWidth := max(1, maxWidth-2)

	for i, entry := range entries {
		if i > 0 {
			out.WriteByte('\n')
		}
		bar := theme.RenderAccentBar(gitTreeEntryAccent(entry.Kind, theme))
		name := formatGitTreeEntryName(entry, theme)
		if entry.Kind != "directory" && entry.Kind != "submodule" {
			sizeText := theme.Muted.Render(termui.FormatByteSize(entry.Size))
			if lipgloss.Width(name)+2+lipgloss.Width(sizeText) <= contentWidth {
				out.WriteString(bar + " " + name + "  " + sizeText + "\n")
			} else {
				out.WriteString(bar + " " + truncateStyled(name, contentWidth) + "\n")
			}
		} else {
			out.WriteString(bar + " " + truncateStyled(name, contentWidth) + "\n")
		}

		if commitLine := formatNarrowTreeCommitLine(entry.LastCommit, theme, contentWidth); commitLine != "" {
			out.WriteString(bar + " " + commitLine + "\n")
		}
	}
	return out.String()
}

func gitTreeEntryAccent(kind string, theme termui.UITheme) color.Color {
	switch kind {
	case "directory":
		return theme.AccentColor
	case "submodule":
		return theme.DraftColor
	case "symlink":
		return theme.MergedColor
	default:
		return theme.Subtle.GetForeground()
	}
}

func formatNarrowTreeCommitLine(commit *backend.GitCommitSummary, theme termui.UITheme, budget int) string {
	if commit == nil || budget <= 0 {
		return ""
	}
	var parts []string
	used := 0
	sep := theme.Subtle.Render(" · ")
	sepW := lipgloss.Width(sep)

	if oid := termui.ShortCommit(termui.SanitizeTerminalText(commit.OID)); oid != "" && lipgloss.Width(oid) <= budget {
		parts = append(parts, theme.CommitHash.Render(oid))
		used += lipgloss.Width(oid)
	}
	if age := termui.RelativeTime(commit.Committer.When); age != "" && used+sepW+lipgloss.Width(age) <= budget {
		parts = append(parts, theme.Muted.Render(age))
		used += sepW + lipgloss.Width(age)
	}
	if subj := termui.SanitizeTerminalText(commit.Subject); subj != "" {
		rem := budget - used
		if len(parts) > 0 {
			rem -= sepW
		}
		if rem >= 6 {
			parts = append(parts, theme.Muted.Render(termui.TruncateDisplayWidth(subj, rem)))
		}
	}
	return strings.Join(parts, sep)
}

func formatGitTreeFooter(entries []backend.GitTreeEntry, theme termui.UITheme) string {
	var dirs, files, symlinks, submodules int
	var totalBytes int64
	for _, entry := range entries {
		switch entry.Kind {
		case "directory":
			dirs++
		case "submodule":
			submodules++
		case "symlink":
			symlinks++
		default:
			files++
			if entry.Size > 0 {
				totalBytes += entry.Size
			}
		}
	}

	var parts []string
	if dirs > 0 {
		parts = append(parts, pluralCount(dirs, "directory", "directories"))
	}
	if files > 0 {
		parts = append(parts, pluralCount(files, "file", "files"))
	}
	if symlinks > 0 {
		parts = append(parts, pluralCount(symlinks, "symlink", "symlinks"))
	}
	if submodules > 0 {
		parts = append(parts, pluralCount(submodules, "submodule", "submodules"))
	}
	if files > 0 {
		parts = append(parts, termui.FormatByteSize(totalBytes))
	}
	return theme.RenderSummaryFooter(parts...)
}

func pluralCount(count int, singular, plural string) string {
	if count == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", count, plural)
}

func truncateStyled(cell string, maxWidth int) string {
	if maxWidth <= 0 || lipgloss.Width(cell) <= maxWidth {
		return cell
	}
	return termui.RenderRuledTableCell("", cell, maxWidth, termui.UITheme{}, true)
}
