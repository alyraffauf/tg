package termui

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/alyraffauf/tg/cmd/internal/backend"
)

func RenderStringListMarkdown(writer io.Writer, items []backend.StringItem) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No strings found._\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			markdownCodeTableCell(item.Rkey),
			markdownCodeTableCell(item.Filename),
			escapeMarkdownTableProse(item.Description),
			escapeMarkdownTableProse(ShortDate(item.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Rkey", "Filename", "Description", "Created"}, rows)
}

func renderStringViewMarkdown(writer io.Writer, view *backend.StringViewResult) error {
	var out strings.Builder
	heading := MarkdownCode(view.Filename)
	if view.Rkey != "" {
		heading += " (" + MarkdownCode(view.Rkey) + ")"
	}
	fmt.Fprintf(&out, "# %s\n\n", heading)
	if view.Description != "" {
		fmt.Fprintf(&out, "%s\n\n", EscapeMarkdownInline(view.Description))
	}
	writeMarkdownBulletFields(&out, []DetailField{
		{"Author", EscapeMarkdownInline(view.Author.Handle)},
		{"Created", EscapeMarkdownInline(LocalTimestamp(view.CreatedAt))},
	})
	out.WriteByte('\n')
	out.WriteString(MarkdownCodeBlock(markdownFenceLang(view.Filename), view.Contents))
	_, err := io.WriteString(writer, out.String())
	return err
}

func RenderSSHKeyListMarkdown(writer io.Writer, items []backend.SSHKeyItem) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No SSH keys found._\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, key := range items {
		rows = append(rows, []string{
			escapeMarkdownTableProse(key.Name),
			markdownCodeTableCell(key.Key),
			escapeMarkdownTableProse(ShortDate(key.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Name", "Key", "Added"}, rows)
}

func RenderArtifactListMarkdown(writer io.Writer, items []backend.Artifact, emptyMessage string) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_"+emptyMessage+"_\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			markdownCodeTableCell(item.Rkey),
			escapeMarkdownTableProse(item.Name),
			escapeMarkdownTableProse(ArtifactTagDisplay(item.Tags)),
			markdownCodeTableCell(ShortCommit(item.Commit)),
			escapeMarkdownTableProse(FormatByteSize(item.Size)),
			escapeMarkdownTableProse(ArtifactAuthorDisplay(item.Author)),
			escapeMarkdownTableProse(ShortDate(item.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"ID", "Name", "Tag", "Commit", "Size", "Author", "Created"}, rows)
}

func renderArtifactUploadMarkdown(writer io.Writer, result *backend.ArtifactUploadResult) error {
	if len(result.Items) == 0 {
		_, err := io.WriteString(writer, "_No artifacts uploaded._\n")
		return err
	}
	rows := make([][]string, 0, len(result.Items))
	for _, item := range result.Items {
		rows = append(rows, []string{
			markdownCodeTableCell(item.Rkey),
			escapeMarkdownTableProse(item.Name),
			escapeMarkdownTableProse(item.Tag),
			escapeMarkdownTableProse(FormatByteSize(item.Size)),
			markdownCodeTableCell(item.URI),
		})
	}
	return renderMarkdownRawTable(writer, []string{"ID", "Name", "Tag", "Size", "URI"}, rows)
}

func renderArtifactDeleteMarkdown(writer io.Writer, result *backend.ArtifactDeleteResult) error {
	fields := []DetailField{{"Deleted", MarkdownCode(result.Rkey)}}
	if result.Name != "" {
		fields = append(fields, DetailField{"Name", EscapeMarkdownInline(result.Name)})
	}
	if result.Tag != "" {
		fields = append(fields, DetailField{"Tag", MarkdownCode(result.Tag)})
	}
	if result.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(result.URI)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderAuthListMarkdown(writer io.Writer, items []backend.AuthAccountResult) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No accounts._\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			FormatAuthAccountActive(item),
			escapeMarkdownTableProse(item.Handle),
			markdownCodeTableCell(item.DID),
			escapeMarkdownTableProse(item.Method),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Active", "Handle", "DID", "Method"}, rows)
}

func RenderAuthStatusMarkdown(writer io.Writer, result *backend.AuthStatusResult) error {
	if !result.Authenticated {
		return RenderMarkdownFields(writer, "Not logged in", []DetailField{
			{"Action", MarkdownCode("tg auth login <handle>")},
		})
	}
	fields := make([]DetailField, 0, 6)
	if result.Handle != "" {
		fields = append(fields, DetailField{"Account", EscapeMarkdownInline(result.Handle)})
	}
	if result.DID != "" {
		fields = append(fields, DetailField{"DID", MarkdownCode(result.DID)})
	}
	if result.Pinned {
		fields = append(fields, DetailField{"Pinned", MarkdownCode("tangled.user")})
	}
	if result.ControllerHandle != "" {
		fields = append(fields, DetailField{"Controller", EscapeMarkdownInline(result.ControllerHandle)})
	}
	if result.ControllerDID != "" {
		fields = append(fields, DetailField{"Controller DID", MarkdownCode(result.ControllerDID)})
	}
	switch result.Status {
	case backend.SessionStatusActive:
		fields = append(fields, DetailField{"Session", "Active"})
		return RenderMarkdownFields(writer, "Authenticated", fields)
	case backend.SessionStatusExpired:
		fields = append(fields, DetailField{"Action", MarkdownCode("tg auth login " + result.Handle)})
		return RenderMarkdownFields(writer, "Session expired", fields)
	default:
		fields = append(fields,
			DetailField{"Reason", "Network error"},
			DetailField{"Retry", MarkdownCode("tg auth status")},
		)
		return RenderMarkdownFields(writer, "Could not verify session", fields)
	}
}

func RenderAuthDelegationMarkdown(writer io.Writer, result *backend.AuthDelegationResult) error {
	if result.ExitedOrgDID != "" {
		return RenderMarkdownFields(writer, "Returned to controller account", []DetailField{
			{"Account", EscapeMarkdownInline(result.Handle)},
			{"DID", MarkdownCode(result.DID)},
			{"Exited", MarkdownCode(result.ExitedOrgDID)},
		})
	}
	fields := []DetailField{
		{"Account", EscapeMarkdownInline(result.Handle)},
		{"DID", MarkdownCode(result.DID)},
	}
	if result.ControllerHandle != "" {
		fields = append(fields, DetailField{"Controller", EscapeMarkdownInline(result.ControllerHandle)})
	}
	if result.ControllerDID != "" {
		fields = append(fields, DetailField{"Controller DID", MarkdownCode(result.ControllerDID)})
	}
	return RenderMarkdownFields(writer, "Acting as organization", fields)
}

func RenderAuthSetupGitMarkdown(writer io.Writer, result *backend.AuthSetupGitResult) error {
	fields := []DetailField{
		{"Repository", EscapeMarkdownInline(result.Repo)},
		{"Knot", MarkdownCode(result.Knot)},
	}
	configs := result.CredentialConfigs
	if len(configs) == 0 && result.CredentialConfig != "" {
		configs = []string{result.CredentialConfig}
	}
	for _, cfg := range configs {
		fields = append(fields, DetailField{"Config", MarkdownCode(cfg)})
	}
	usePathConfigs := result.UseHTTPPathConfigs
	if len(usePathConfigs) == 0 && result.UseHTTPPathConfig != "" {
		usePathConfigs = []string{result.UseHTTPPathConfig}
	}
	for _, cfg := range usePathConfigs {
		fields = append(fields, DetailField{"HTTP Path", MarkdownCode(cfg + " = true")})
	}
	fields = append(fields, DetailField{"Helper", MarkdownCode(result.Helper)})
	if result.PinnedDID != "" {
		if result.PinnedHandle != "" {
			fields = append(fields, DetailField{"Pinned", EscapeMarkdownInline(result.PinnedHandle)})
		}
		fields = append(fields,
			DetailField{"Pinned DID", MarkdownCode(result.PinnedDID)},
			DetailField{"Pin Scope", MarkdownCode("tangled.user")},
		)
	}
	return RenderMarkdownFields(writer, "Configured Git HTTPS credentials", fields)
}

func renderAttestationListMarkdown(writer io.Writer, result *backend.AttestationListResult) error {
	if len(result.Items) == 0 {
		_, err := io.WriteString(writer, "_No pending attestations._\n")
		return err
	}
	var out strings.Builder
	for _, item := range result.Items {
		fmt.Fprintf(&out, "- %s\n", MarkdownCode(item.Subject.URI))
	}
	_, err := io.WriteString(writer, out.String())
	return err
}

func renderPullWatchMarkdown(writer io.Writer, result *backend.PullWatchResult) error {
	var out strings.Builder
	for _, event := range result.Events {
		fmt.Fprintf(&out, "- %s **%s** (%s)\n", MarkdownCode(event.ObservedAt), EscapeMarkdownInline(event.Type), MarkdownCode(event.Source))
	}
	if len(result.Events) > 0 {
		out.WriteByte('\n')
	}

	fields := []DetailField{{"Cursor", MarkdownCode(result.Cursor)}}
	if result.StopReason != "" {
		fields = append(fields, DetailField{"Stop Reason", EscapeMarkdownInline(result.StopReason)})
	}
	if len(result.Coverage) > 0 {
		sources := make([]string, 0, len(result.Coverage))
		for source := range result.Coverage {
			sources = append(sources, source)
		}
		slices.Sort(sources)
		parts := make([]string, 0, len(sources))
		for _, source := range sources {
			parts = append(parts, fmt.Sprintf("%s=%s", MarkdownCode(source), EscapeMarkdownInline(result.Coverage[source])))
		}
		fields = append(fields, DetailField{"Coverage", strings.Join(parts, ", ")})
	}
	writeMarkdownBulletFields(&out, fields)

	if len(result.Errors) > 0 {
		out.WriteString("\n## Errors\n\n")
		for _, failure := range result.Errors {
			entry := fmt.Sprintf("%s (%s): %s", MarkdownCode(failure.Code), MarkdownCode(failure.Source), EscapeMarkdownInline(failure.Message))
			if failure.EventID != "" {
				entry += " (" + MarkdownCode(failure.EventID) + ")"
			}
			fmt.Fprintf(&out, "- %s\n", entry)
		}
	}
	_, err := io.WriteString(writer, out.String())
	return err
}

func RenderMarkdownFields(writer io.Writer, heading string, fields []DetailField) error {
	var out strings.Builder
	if heading != "" {
		fmt.Fprintf(&out, "# %s\n\n", heading)
	}
	writeMarkdownBulletFields(&out, fields)
	_, err := io.WriteString(writer, out.String())
	return err
}

func writeMarkdownBulletFields(out *strings.Builder, fields []DetailField) {
	for _, field := range fields {
		fmt.Fprintf(out, "- **%s:** %s\n", field.Label, field.Value)
	}
}

// renderMarkdownRawTable writes a GFM table where each cell has already been
// formatted/escaped for GFM table syntax.
func renderMarkdownRawTable(writer io.Writer, header []string, rows [][]string) error {
	var out strings.Builder
	writeMarkdownRawRow(&out, header)
	seps := make([]string, len(header))
	for i := range seps {
		seps[i] = "---"
	}
	writeMarkdownRawRow(&out, seps)
	for _, row := range rows {
		writeMarkdownRawRow(&out, row)
	}
	_, err := io.WriteString(writer, out.String())
	return err
}

func writeMarkdownRawRow(out *strings.Builder, cells []string) {
	out.WriteString("| ")
	for i, cell := range cells {
		if i > 0 {
			out.WriteString(" | ")
		}
		out.WriteString(cell)
	}
	out.WriteString(" |\n")
}

// EscapeMarkdownInline neutralizes line breaks and Markdown/HTML metacharacters
// in literal single-line metadata so untrusted values cannot break headings,
// list items, or swallow the rest of a document.
func EscapeMarkdownInline(text string) string {
	cleaned := sanitizeSingleLine(text)
	var out strings.Builder
	out.Grow(len(cleaned))
	for i := range len(cleaned) {
		ch := cleaned[i]
		switch ch {
		case '\\', '`', '*', '_', '[', ']', '<', '>', '#', '~', '!':
			out.WriteByte('\\')
		}
		out.WriteByte(ch)
	}
	return out.String()
}

// escapeMarkdownTableProse escapes prose text for a GFM table cell. Backslashes
// and inline metacharacters are escaped first, then pipes are escaped so both
// literal pipes and backslashes before pipes round-trip cleanly in GFM.
func escapeMarkdownTableProse(text string) string {
	escaped := EscapeMarkdownInline(text)
	return strings.ReplaceAll(escaped, "|", `\|`)
}

// markdownCodeTableCell renders text as inline code inside a GFM table cell.
// GFM unescapes \| inside code spans during table parsing without unescaping
// other backslashes, so only | is escaped after wrapping in backticks.
func markdownCodeTableCell(text string) string {
	return strings.ReplaceAll(MarkdownCode(text), "|", `\|`)
}

func markdownLabelList(labels []backend.Label) string {
	parts := make([]string, 0, len(labels))
	for _, label := range labels {
		parts = append(parts, MarkdownCode(labelDisplayName(label)))
	}
	return strings.Join(parts, ", ")
}

func markdownLabelTableCell(labels []backend.Label) string {
	parts := make([]string, 0, len(labels))
	for _, label := range labels {
		parts = append(parts, markdownCodeTableCell(labelDisplayName(label)))
	}
	return strings.Join(parts, ", ")
}

func joinMarkdownCodeList(values []string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, MarkdownCode(value))
	}
	return strings.Join(parts, ", ")
}

// MarkdownCode formats text as a CommonMark inline code span using a backtick
// delimiter longer than any backtick run inside text.
func MarkdownCode(text string) string {
	text = sanitizeSingleLine(text)
	if text == "" {
		return ""
	}
	maxRun := maxBacktickRun(text)
	delim := strings.Repeat("`", maxRun+1)
	needsPad := strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") ||
		(strings.HasPrefix(text, " ") && strings.HasSuffix(text, " ") && hasNonASCIISpace(text))
	if needsPad {
		return delim + " " + text + " " + delim
	}
	return delim + text + delim
}

func hasNonASCIISpace(text string) bool {
	for i := range len(text) {
		if text[i] != ' ' {
			return true
		}
	}
	return false
}

// MarkdownCodeBlock formats text as a CommonMark fenced code block using a
// fence longer than any backtick run in text.
func MarkdownCodeBlock(lang, content string) string {
	fenceLen := max(3, maxBacktickRun(content)+1)
	fence := strings.Repeat("`", fenceLen)
	var out strings.Builder
	out.WriteString(fence)
	out.WriteString(lang)
	out.WriteByte('\n')
	out.WriteString(content)
	if content != "" && !strings.HasSuffix(content, "\n") {
		out.WriteByte('\n')
	}
	out.WriteString(fence)
	out.WriteByte('\n')
	return out.String()
}

func maxBacktickRun(text string) int {
	maxRun := 0
	run := 0
	for i := range len(text) {
		if text[i] == '`' {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 0
		}
	}
	return maxRun
}

func markdownFenceLang(filename string) string {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filename)), ".")
	switch ext {
	case "go", "rs", "py", "js", "ts", "tsx", "jsx", "sh", "bash", "zsh", "fish", "nix", "json", "yaml", "yml", "toml", "sql", "html", "css", "md", "c", "h", "cpp", "hpp", "java", "rb", "lua", "diff", "patch":
		return ext
	default:
		return ""
	}
}

//nolint:forbidigo // type-switched Markdown renderer for actor results
func renderActorMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case *backend.ActorProfileResult:
		return true, RenderActorProfileMarkdown(writer, v)
	case *backend.ActorActivityResult:
		return true, RenderActorActivityMarkdown(writer, v)
	case *backend.ActorSearchResult:
		return true, RenderActorSearchMarkdown(writer, v)
	case *backend.LatestCommitResult:
		return true, RenderLatestCommitMarkdown(writer, v)
	default:
		return false, nil
	}
}

func RenderActorProfileMarkdown(writer io.Writer, profile *backend.ActorProfileResult) error {
	title := profile.Handle
	if title == "" {
		title = profile.DID
	}
	fields := []DetailField{
		{"DID", MarkdownCode(profile.DID)},
	}
	if !profile.HasProfile {
		fields = append(fields, DetailField{"Profile", "none"})
		return RenderMarkdownFields(writer, EscapeMarkdownInline(title), fields)
	}
	if profile.PreferredHandle != "" {
		fields = append(fields, DetailField{"Preferred Handle", EscapeMarkdownInline(profile.PreferredHandle)})
	}
	if profile.IsOrganization {
		fields = append(fields, DetailField{"Type", "organization"})
	}
	if len(profile.Labels) > 0 {
		fields = append(fields, DetailField{"Labels", EscapeMarkdownInline(strings.Join(profile.Labels, ", "))})
	}
	if profile.Pronouns != "" {
		fields = append(fields, DetailField{"Pronouns", EscapeMarkdownInline(profile.Pronouns)})
	}
	if profile.Location != "" {
		fields = append(fields, DetailField{"Location", EscapeMarkdownInline(profile.Location)})
	}
	if len(profile.Links) > 0 {
		fields = append(fields, DetailField{"Links", strings.Join(profile.Links, ", ")})
	}
	if profile.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(profile.URI)})
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\n", EscapeMarkdownInline(title))
	for _, field := range fields {
		if field.Value != "" {
			fmt.Fprintf(&out, "- **%s:** %s\n", field.Label, field.Value)
		}
	}
	if strings.TrimSpace(profile.Description) != "" {
		out.WriteByte('\n')
		out.WriteString(strings.TrimRight(profile.Description, "\n"))
		out.WriteByte('\n')
	}
	_, err := io.WriteString(writer, out.String())
	return err
}

func RenderActorActivityMarkdown(writer io.Writer, activity *backend.ActorActivityResult) error {
	if len(activity.Months) == 0 {
		_, err := io.WriteString(writer, "No activity.\n")
		return err
	}
	rows := make([][]string, 0, len(activity.Months))
	for _, month := range activity.Months {
		label := month.Start
		if len(label) >= 7 {
			label = label[:7]
		}
		rows = append(rows, []string{
			markdownCodeTableCell(label),
			strconv.Itoa(month.Commits),
			strconv.Itoa(month.CommitRepoCount),
			strconv.Itoa(len(month.Issues)),
			strconv.Itoa(len(month.Pulls)),
			strconv.Itoa(len(month.Repos)),
		})
	}
	if err := renderMarkdownRawTable(writer, []string{"Month", "Commits", "Commit Repos", "Issues", "PRs", "Repos"}, rows); err != nil {
		return err
	}
	if activity.Truncated {
		_, err := io.WriteString(writer, "\n*(activity truncated by server limit)*\n")
		return err
	}
	return nil
}

func RenderActorSearchMarkdown(writer io.Writer, found *backend.ActorSearchResult) error {
	if len(found.Actors) == 0 {
		_, err := io.WriteString(writer, "No matching actors.\n")
		return err
	}
	rows := make([][]string, 0, len(found.Actors))
	for _, actor := range found.Actors {
		rows = append(rows, []string{
			escapeMarkdownTableProse(actor.Handle),
			markdownCodeTableCell(actor.DID),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Handle", "DID"}, rows)
}

func RenderLatestCommitMarkdown(writer io.Writer, commit *backend.LatestCommitResult) error {
	return RenderMarkdownFields(writer, "Latest commit", []DetailField{
		{"DID", MarkdownCode(commit.DID)},
		{"Host", fmt.Sprintf("%s (%s)", MarkdownCode(commit.Host), EscapeMarkdownInline(commit.HostKind))},
		{"Rev", MarkdownCode(commit.Rev)},
		{"Time", EscapeMarkdownInline(commit.Time)},
		{"CID", MarkdownCode(commit.CID)},
	})
}

//nolint:forbidigo // type-switched Markdown renderer for knot, identity, and record results
func renderInspectMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case *backend.KnotInfoResult:
		return true, RenderKnotInfoMarkdown(writer, v)
	case *backend.KnotMemberListResult:
		return true, renderKnotMembersMarkdown(writer, v)
	case *backend.IdentityResult:
		return true, RenderIdentityMarkdown(writer, v)
	case *backend.RecordResult:
		return true, RenderRecordResultMarkdown(writer, v)
	case *backend.RecordListResult:
		return true, renderRecordListMarkdown(writer, v)
	case *backend.RecordHistoryResult:
		return true, RenderRecordHistoryMarkdown(writer, v)
	case *backend.GitTreeResult:
		return true, RenderGitTreeMarkdown(writer, v)
	case *backend.GitBlobResult:
		return true, RenderGitBlobMarkdown(writer, v)
	case *backend.GitCommitListResult:
		return true, RenderGitCommitsMarkdown(writer, v)
	case *backend.GitBranchListResult:
		return true, RenderGitBranchesMarkdown(writer, v)
	case *backend.GitArchiveResult:
		return true, renderGitArchiveMarkdown(writer, v)
	case *backend.SkillShowResult:
		_, err := io.WriteString(writer, v.Content)
		return true, err
	case *backend.SkillPathResult:
		_, err := io.WriteString(writer, MarkdownCode(v.Path)+"\n")
		return true, err
	case *backend.APIResult:
		return true, RenderAPIResultMarkdown(writer, v)
	default:
		return false, nil
	}
}

func RenderKnotInfoMarkdown(writer io.Writer, info *backend.KnotInfoResult) error {
	healthValue := "unhealthy"
	if info.Healthy {
		healthValue = fmt.Sprintf("ok (HTTP %d, %dms)", info.HealthStatus, info.HealthLatencyMs)
	} else if info.HealthError != "" {
		healthValue = "unhealthy (" + EscapeMarkdownInline(info.HealthError) + ")"
	}
	fields := []DetailField{{"Host", MarkdownCode(info.Host)}}
	if info.DID != "" {
		fields = append(fields, DetailField{"DID", MarkdownCode(info.DID)})
	}
	if info.Version != "" {
		fields = append(fields, DetailField{"Version", EscapeMarkdownInline(info.Version)})
	}
	if len(info.Capabilities) > 0 {
		fields = append(fields, DetailField{"Capabilities", strings.Join(info.Capabilities, ", ")})
	}
	fields = append(fields, DetailField{"Health", healthValue})
	return RenderMarkdownFields(writer, "Knot", fields)
}

func renderKnotMembersMarkdown(writer io.Writer, result *backend.KnotMemberListResult) error {
	if len(result.Items) == 0 {
		_, err := io.WriteString(writer, "No knot members.\n")
		return err
	}
	rows := make([][]string, 0, len(result.Items))
	for _, member := range result.Items {
		handle := member.Handle
		if handle == "" {
			handle = "-"
		}
		rows = append(rows, []string{
			escapeMarkdownTableProse(handle),
			markdownCodeTableCell(member.DID),
			escapeMarkdownTableProse(member.CreatedAt),
		})
	}
	if err := renderMarkdownRawTable(writer, []string{"Handle", "DID", "Created"}, rows); err != nil {
		return err
	}
	if result.Cursor != "" {
		_, err := fmt.Fprintf(writer, "\nNext cursor: %s\n", MarkdownCode(result.Cursor))
		return err
	}
	return nil
}

func RenderIdentityMarkdown(writer io.Writer, ident *backend.IdentityResult) error {
	fields := []DetailField{
		{"DID", MarkdownCode(ident.DID)},
		{"Kind", EscapeMarkdownInline(ident.Kind)},
	}
	if ident.Handle != "" {
		fields = append(fields, DetailField{"Handle", EscapeMarkdownInline(ident.Handle)})
	}
	if ident.PDS != "" {
		fields = append(fields, DetailField{"PDS", MarkdownCode(ident.PDS)})
	}
	if ident.Knot != "" {
		fields = append(fields, DetailField{"Knot", MarkdownCode(ident.Knot)})
	}
	if ident.Spindle != "" {
		fields = append(fields, DetailField{"Spindle", MarkdownCode(ident.Spindle)})
	}
	if err := RenderMarkdownFields(writer, "Identity", fields); err != nil {
		return err
	}
	if len(ident.Services) == 0 {
		return nil
	}
	if _, err := io.WriteString(writer, "\n"); err != nil {
		return err
	}
	rows := make([][]string, 0, len(ident.Services))
	for _, svc := range ident.Services {
		rows = append(rows, []string{
			markdownCodeTableCell(svc.ID),
			escapeMarkdownTableProse(svc.Type),
			markdownCodeTableCell(svc.Endpoint),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Service", "Type", "Endpoint"}, rows)
}

func RenderRecordResultMarkdown(writer io.Writer, record *backend.RecordResult) error {
	fields := []DetailField{
		{"URI", MarkdownCode(record.URI)},
		{"Host", fmt.Sprintf("%s (%s)", MarkdownCode(record.Host), EscapeMarkdownInline(record.HostKind))},
	}
	if record.CID != "" {
		fields = append(fields, DetailField{"CID", MarkdownCode(record.CID)})
	}
	if err := RenderMarkdownFields(writer, "Record", fields); err != nil {
		return err
	}
	if len(record.Value) > 0 {
		_, err := io.WriteString(writer, "\n"+MarkdownCodeBlock("json", string(record.Value)))
		return err
	}
	return nil
}

func renderRecordListMarkdown(writer io.Writer, list *backend.RecordListResult) error {
	if len(list.Items) == 0 {
		_, err := io.WriteString(writer, "No records found.\n")
		return err
	}
	rows := make([][]string, 0, len(list.Items))
	for _, item := range list.Items {
		rows = append(rows, []string{
			markdownCodeTableCell(item.URI),
			markdownCodeTableCell(item.CID),
		})
	}
	return renderMarkdownRawTable(writer, []string{"URI", "CID"}, rows)
}

func RenderRecordHistoryMarkdown(writer io.Writer, history *backend.RecordHistoryResult) error {
	if len(history.Versions) == 0 {
		_, err := io.WriteString(writer, "No recorded versions.\n")
		return err
	}
	rows := make([][]string, 0, len(history.Versions))
	for _, v := range history.Versions {
		status := "unattested"
		if v.Attested {
			status = "attested"
		}
		cidVal := v.CID
		if v.Deleted {
			cidVal = "(deleted)"
		}
		rows = append(rows, []string{
			markdownCodeTableCell(v.ChangeID),
			markdownCodeTableCell(v.Editor),
			escapeMarkdownTableProse(v.CreatedAt),
			markdownCodeTableCell(cidVal),
			status,
		})
	}
	if err := renderMarkdownRawTable(writer, []string{"Change", "Editor", "Created", "CID", "Attestation"}, rows); err != nil {
		return err
	}
	for _, v := range history.Versions {
		if len(v.Value) == 0 {
			continue
		}
		if _, err := fmt.Fprintf(writer, "\n### Change %s\n\n%s", MarkdownCode(v.ChangeID), MarkdownCodeBlock("json", string(v.Value))); err != nil {
			return err
		}
	}
	for _, u := range history.UnreadEditors {
		if _, err := fmt.Fprintf(writer, "\n> warning: could not read attestations for %s: %s\n", MarkdownCode(u.Editor), EscapeMarkdownInline(u.Error)); err != nil {
			return err
		}
	}
	return nil
}

func RenderGitTreeMarkdown(writer io.Writer, tree *backend.GitTreeResult) error {
	if len(tree.Entries) == 0 {
		_, err := io.WriteString(writer, "Empty tree.\n")
		return err
	}
	rows := make([][]string, 0, len(tree.Entries))
	for _, entry := range tree.Entries {
		sizeStr := strconv.FormatInt(entry.Size, 10)
		if entry.Kind == "directory" {
			sizeStr = "-"
		}
		commitCell := ""
		if entry.LastCommit != nil {
			oid := entry.LastCommit.OID
			if len(oid) > 12 {
				oid = oid[:12]
			}
			commitCell = markdownCodeTableCell(oid)
			if entry.LastCommit.Subject != "" {
				commitCell += " " + escapeMarkdownTableProse(entry.LastCommit.Subject)
			}
		}
		rows = append(rows, []string{
			escapeMarkdownTableProse(entry.Kind),
			markdownCodeTableCell(entry.Name),
			sizeStr,
			commitCell,
		})
	}
	return renderMarkdownRawTable(writer, []string{"Kind", "Name", "Size", "Last Commit"}, rows)
}

func RenderGitBlobMarkdown(writer io.Writer, blob *backend.GitBlobResult) error {
	fields := []DetailField{
		{"Path", MarkdownCode(blob.Path)},
		{"Ref", MarkdownCode(blob.Ref)},
		{"Size", strconv.Itoa(blob.Size)},
		{"Encoding", EscapeMarkdownInline(blob.Encoding)},
	}
	if err := RenderMarkdownFields(writer, "Blob", fields); err != nil {
		return err
	}
	_, err := io.WriteString(writer, "\n"+MarkdownCodeBlock("", blob.Content))
	return err
}

func RenderGitCommitsMarkdown(writer io.Writer, list *backend.GitCommitListResult) error {
	if len(list.Commits) == 0 {
		_, err := io.WriteString(writer, "No commits found.\n")
		return err
	}
	rows := make([][]string, 0, len(list.Commits))
	for _, c := range list.Commits {
		oid := c.OID
		if len(oid) > 12 {
			oid = oid[:12]
		}
		rows = append(rows, []string{
			markdownCodeTableCell(oid),
			markdownCodeTableCell(c.ChangeID),
			escapeMarkdownTableProse(c.Author.Name),
			escapeMarkdownTableProse(c.Author.When),
			escapeMarkdownTableProse(c.Subject),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Commit", "Change", "Author", "Date", "Subject"}, rows)
}

func RenderGitBranchesMarkdown(writer io.Writer, list *backend.GitBranchListResult) error {
	if len(list.Branches) == 0 {
		_, err := io.WriteString(writer, "No branches found.\n")
		return err
	}
	rows := make([][]string, 0, len(list.Branches))
	for _, b := range list.Branches {
		oid := b.Head
		if len(oid) > 12 {
			oid = oid[:12]
		}
		def := ""
		if b.Default {
			def = "yes"
		}
		rows = append(rows, []string{
			markdownCodeTableCell(b.Name),
			def,
			markdownCodeTableCell(oid),
			escapeMarkdownTableProse(b.CommittedAt),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Branch", "Default", "Head", "Committed"}, rows)
}

func renderGitArchiveMarkdown(writer io.Writer, res *backend.GitArchiveResult) error {
	return RenderMarkdownFields(writer, "Archive", []DetailField{
		{"Output", MarkdownCode(res.Output)},
		{"Format", EscapeMarkdownInline(res.Format)},
		{"Ref", MarkdownCode(res.Ref)},
		{"Prefix", MarkdownCode(res.Prefix)},
		{"Source", EscapeMarkdownInline(res.Source)},
		{"Bytes", strconv.FormatInt(res.Bytes, 10)},
	})
}

func RenderAPIResultMarkdown(writer io.Writer, res *backend.APIResult) error {
	fields := []DetailField{
		{"NSID", MarkdownCode(res.NSID)},
		{"Method", MarkdownCode(res.Method)},
		{"Status", strconv.Itoa(res.Status)},
	}
	if res.ContentType != "" {
		fields = append(fields, DetailField{"Content Type", MarkdownCode(SanitizeTerminalText(res.ContentType))})
	}
	if res.Encoding != "" {
		fields = append(fields, DetailField{"Encoding", EscapeMarkdownInline(res.Encoding)})
	}
	if err := RenderMarkdownFields(writer, "XRPC Response", fields); err != nil {
		return err
	}
	if len(res.Data) > 0 {
		body := EscapeJSONTerminalControls(FormatBoundedJSON(res.Data))
		_, err := io.WriteString(writer, "\n"+MarkdownCodeBlock("json", body))
		return err
	}
	if res.Body != "" {
		body := EscapeTerminalControls([]byte(res.Body))
		_, err := io.WriteString(writer, "\n"+MarkdownCodeBlock("", body))
		return err
	}
	return nil
}
