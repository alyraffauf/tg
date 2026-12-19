package termui

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
)

// OutputWithMarkdown dispatches JSON, raw Markdown, template, or human output.
// Use it when Markdown needs command-specific context beyond data itself.
//
//nolint:forbidigo // generic output boundary forwards domain values to JSON/Markdown/template/human renderers
func OutputWithMarkdown[T any](cmd *cobra.Command, data T, markdown func(io.Writer, T) error, human func(T)) error {
	mode, err := ResolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if mode.Kind == OutputJSON {
		return RenderJSON(cmd.OutOrStdout(), data)
	}
	//nolint:forbidigo // generic type assertion checks optional MutationWarnings interface
	if result, ok := any(data).(interface{ MutationWarnings() []string }); ok && !IsQuiet(cmd) {
		RenderWarnings(cmd.ErrOrStderr(), result.MutationWarnings())
	}
	handled, err := maybeRenderTemplate(cmd, mode, data)
	if err != nil {
		return err
	}
	if handled {
		return nil
	}
	if mode.Kind == OutputMarkdown {
		if markdown != nil {
			return markdown(cmd.OutOrStdout(), data)
		}
		return RenderMarkdownValue(cmd.OutOrStdout(), data)
	}
	if human != nil {
		human(data)
	}
	return nil
}

//nolint:forbidigo // type-switched Markdown renderer for domain results
func RenderMarkdownValue(writer io.Writer, data any) error {
	for _, render := range []func(io.Writer, any) (bool, error){ //nolint:forbidigo // dispatches domain values to grouped Markdown renderers
		renderViewMarkdownValue,
		renderAuthMarkdownValue,
		renderConfigMarkdownValue,
		renderRecordMarkdownValue,
		renderReactionMarkdownValue,
		renderRepoMarkdownValue,
		renderPipelineMarkdownValue,
		renderActorMarkdownValue,
		renderInspectMarkdownValue,
	} {
		handled, err := render(writer, data)
		if handled {
			return err
		}
	}
	_, err := fmt.Fprintf(writer, "%v\n", data)
	return err
}

//nolint:forbidigo // type-switched Markdown renderer for view results
func renderViewMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case *backend.ViewResult:
		return true, RenderTicketViewMarkdown(writer, v)
	case *backend.CommentViewResult:
		return true, renderCommentViewMarkdown(writer, v)
	case *backend.StringViewResult:
		return true, renderStringViewMarkdown(writer, v)
	case *backend.PullWatchResult:
		return true, renderPullWatchMarkdown(writer, v)
	case backend.PullDiffResult:
		_, err := io.WriteString(writer, MarkdownCodeBlock("diff", v.Patch))
		return true, err
	case *backend.BrowseResult:
		_, err := fmt.Fprintln(writer, v.URL)
		return true, err
	default:
		return false, nil
	}
}

//nolint:forbidigo // type-switched Markdown renderer for auth and attestation results
func renderAuthMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case []backend.AuthAccountResult:
		return true, renderAuthListMarkdown(writer, v)
	case *backend.AuthAccountResult:
		return true, RenderMarkdownFields(writer, "Active account changed", []DetailField{
			{"Account", EscapeMarkdownInline(v.Handle)},
			{"DID", MarkdownCode(v.DID)},
			{"Method", EscapeMarkdownInline(v.Method)},
		})
	case *backend.AuthDelegationResult:
		return true, RenderAuthDelegationMarkdown(writer, v)
	case *backend.AuthSetupGitResult:
		return true, RenderAuthSetupGitMarkdown(writer, v)
	case *backend.AuthStatusResult:
		return true, RenderAuthStatusMarkdown(writer, v)
	case *backend.AuthLogoutResult:
		return true, renderAuthLogoutMarkdown(writer, v)
	case backend.AccessTokenResult:
		_, err := io.WriteString(writer, MarkdownCode(v.Token)+"\n")
		return true, err
	case *backend.AuthDirResult:
		_, err := io.WriteString(writer, MarkdownCode(v.Path)+"\n")
		return true, err
	case *backend.AttestationListResult:
		return true, renderAttestationListMarkdown(writer, v)
	case *backend.AttestationRetryResult:
		return true, RenderMarkdownFields(writer, "Attestations", []DetailField{
			{"Retried", strconv.Itoa(v.Retried)},
			{"Pending", strconv.Itoa(v.Pending)},
		})
	default:
		return false, nil
	}
}

//nolint:forbidigo // type-switched Markdown renderer for configuration inspection results
func renderConfigMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case backend.ConfigSetting:
		_, err := io.WriteString(writer, MarkdownCode(SanitizeTerminalText(v.Value))+"\n")
		return true, err
	case *backend.ConfigListResult:
		return true, renderConfigListMarkdown(writer, v.Items, false)
	case *backend.ConfigPathResult:
		_, err := io.WriteString(writer, MarkdownCode(SanitizeTerminalText(v.Path))+"\n")
		return true, err
	case *backend.ThemeListResult:
		return true, renderThemeListMarkdown(writer, v)
	default:
		return false, nil
	}
}

func renderConfigListMarkdown(writer io.Writer, items []backend.ConfigSetting, showOrigin bool) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No configured settings._\n")
		return err
	}
	header := []string{"Key", "Value"}
	if showOrigin {
		header = append(header, "Origin")
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		row := []string{markdownCodeTableCell(item.Key), markdownCodeTableCell(SanitizeTerminalText(item.Value))}
		if showOrigin {
			row = append(row, markdownCodeTableCell(SanitizeTerminalText(formatConfigOrigin(item))))
		}
		rows = append(rows, row)
	}
	return renderMarkdownRawTable(writer, header, rows)
}

//nolint:forbidigo // type-switched Markdown renderer for record mutation results
func renderRecordMarkdownValue(writer io.Writer, data any) (bool, error) {
	if handled, err := renderDeleteMarkdownValue(writer, data); handled {
		return true, err
	}
	switch v := data.(type) {
	case *backend.CreatedRecordResult:
		return true, renderCreatedRecordMarkdown(writer, v)
	case *backend.UpdatedRecordResult:
		return true, renderUpdatedRecordMarkdown(writer, *v)
	case backend.UpdatedRecordResult:
		return true, renderUpdatedRecordMarkdown(writer, v)
	case *backend.PRUpdateResult:
		return true, renderPRUpdateMarkdown(writer, *v)
	case backend.PRUpdateResult:
		return true, renderPRUpdateMarkdown(writer, v)
	case *backend.StateResult:
		return true, renderStateResultMarkdown(writer, v)
	case *backend.AssignResult:
		return true, renderAssignResultMarkdown(writer, v)
	case *backend.MergePullResult:
		return true, renderMergePullMarkdown(writer, v)
	case *backend.SSHKeyAddResult:
		return true, RenderMarkdownFields(writer, "", []DetailField{
			{"Name", EscapeMarkdownInline(v.Name)},
			{"URI", MarkdownCode(v.URI)},
		})
	case *backend.LabelMutationResult:
		return true, renderLabelMutationMarkdown(writer, v)
	case *backend.ArtifactUploadResult:
		return true, renderArtifactUploadMarkdown(writer, v)
	case *backend.ArtifactDeleteResult:
		return true, renderArtifactDeleteMarkdown(writer, v)
	default:
		return false, nil
	}
}

//nolint:forbidigo // type-switched Markdown renderer for delete mutation results
func renderDeleteMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case *backend.DeletedRecordResult:
		return true, renderDeletedRecordMarkdown(writer, v.Rkey, "")
	case *backend.CommentDeleteResult:
		return true, renderDeletedRecordMarkdown(writer, v.Rkey, v.URI)
	case *backend.TicketDeleteResult:
		return true, renderDeletedRecordMarkdown(writer, v.Rkey, v.URI)
	case *backend.LabelDeleteResult:
		return true, renderLabelDeleteMarkdown(writer, v)
	default:
		return false, nil
	}
}

func renderDeletedRecordMarkdown(writer io.Writer, rkey, uri string) error {
	fields := []DetailField{{"Deleted", MarkdownCode(rkey)}}
	if uri != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(uri)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderMergePullMarkdown(writer io.Writer, result *backend.MergePullResult) error {
	fields := []DetailField{{"Rkey", MarkdownCode(result.Rkey)}}
	if result.Style != "" {
		fields = append(fields, DetailField{"Style", EscapeMarkdownInline(result.Style)})
	}
	fields = append(fields,
		DetailField{"Merged", strconv.FormatBool(result.Merged)},
		DetailField{"Status Recorded", strconv.FormatBool(result.StatusRecorded)},
	)
	return RenderMarkdownFields(writer, "", fields)
}

//nolint:forbidigo // type-switched Markdown renderer for reaction results
func renderReactionMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case *backend.ReactionCreateResult:
		return true, renderReactionCreateMarkdown(writer, v)
	case *backend.ReactionDeleteResult:
		return true, renderReactionDeleteMarkdown(writer, v)
	default:
		return false, nil
	}
}

//nolint:forbidigo // type-switched Markdown renderer for repository and pull request results
func renderRepoMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case *backend.RepoCreateResult:
		return true, renderRepoCreateMarkdown(writer, v)
	case *backend.RepoCloneResult:
		return true, RenderMarkdownFields(writer, "", []DetailField{
			{"Repository", EscapeMarkdownInline(v.Handle + "/" + v.Repo)},
			{"Destination", MarkdownCode(v.Destination)},
		})
	case *backend.RepoEditResult:
		return true, renderRepoEditMarkdown(writer, v)
	case *backend.RepoDeleteResult:
		return true, RenderMarkdownFields(writer, "", []DetailField{{"Deleted", MarkdownCode(v.URI)}})
	case *backend.RepoDefaultBranchResult:
		return true, RenderMarkdownFields(writer, "", []DetailField{
			{"URI", MarkdownCode(v.URI)},
			{"Default Branch", MarkdownCode(v.Branch)},
		})
	case *backend.RepoDefaultRemoteResult:
		return true, renderRepoDefaultRemoteMarkdown(writer, v)
	case *backend.RepoForkResult:
		return true, renderRepoForkMarkdown(writer, v)
	case *backend.RepoPermissionsResult:
		return true, RenderRepoPermissionsMarkdown(writer, v)
	case *backend.CollaboratorChangeResult:
		return true, renderCollaboratorChangeMarkdown(writer, v)
	case *backend.PRCreateResult:
		return true, renderPRCreateMarkdown(writer, v)
	case *backend.PRCheckoutResult:
		return true, RenderMarkdownFields(writer, "", []DetailField{
			{"Rkey", MarkdownCode(v.Rkey)},
			{"Branch", MarkdownCode(v.Branch)},
		})
	default:
		return false, nil
	}
}

//nolint:forbidigo // type-switched Markdown renderer for pipeline results
func renderPipelineMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case []backend.Pipeline:
		return true, renderPipelineListMarkdown(writer, v)
	case *backend.Pipeline:
		return true, renderPipelineViewMarkdown(writer, v)
	case *backend.PipelineCancelResult:
		return true, renderPipelineCancelMarkdown(writer, v)
	case *backend.PipelineTriggerResult:
		return true, renderPipelineTriggerMarkdown(writer, v)
	case *backend.PipelineApproveResult:
		return true, RenderMarkdownFields(writer, "", []DetailField{
			{"Pipeline", MarkdownCode(v.Pipeline)},
			{"Approval Requested", strconv.FormatBool(v.ApprovalRequested)},
		})
	case *backend.PipelineRetryResult:
		return true, renderPipelineRetryMarkdown(writer, v)
	case *backend.PipelineStatusesResult:
		return true, RenderPipelineStatusesMarkdown(writer, v)
	case *backend.SpindleInfoResult:
		return true, RenderSpindleInfoMarkdown(writer, v)
	case *backend.SecretListResult:
		return true, renderSecretListMarkdown(writer, v.Items)
	case *backend.SecretAddResult:
		return true, RenderMarkdownFields(writer, "", []DetailField{
			{"Key", MarkdownCode(v.Key)},
			{"Added", strconv.FormatBool(v.Added)},
		})
	case *backend.SecretDeleteResult:
		return true, RenderMarkdownFields(writer, "", []DetailField{
			{"Key", MarkdownCode(v.Key)},
			{"Deleted", strconv.FormatBool(v.Deleted)},
		})
	default:
		return false, nil
	}
}

func renderSecretListMarkdown(writer io.Writer, items []backend.SecretItem) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No secrets found._\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			markdownCodeTableCell(item.Key),
			escapeMarkdownTableProse(SecretCreator(item.CreatedBy)),
			escapeMarkdownTableProse(ShortDate(item.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Key", "Added By", "Created"}, rows)
}

func renderAuthLogoutMarkdown(writer io.Writer, result *backend.AuthLogoutResult) error {
	if result.WasLoggedIn {
		_, err := io.WriteString(writer, "Logged out.\n")
		return err
	}
	_, err := io.WriteString(writer, "Not logged in.\n")
	return err
}

func renderCreatedRecordMarkdown(writer io.Writer, result *backend.CreatedRecordResult) error {
	fields := []DetailField{{"Rkey", MarkdownCode(result.Rkey)}}
	if result.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, DetailField{"CID", MarkdownCode(result.CID)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderReactionCreateMarkdown(writer io.Writer, result *backend.ReactionCreateResult) error {
	fields := []DetailField{
		{"Reaction", result.Reaction},
		{"Subject", MarkdownCode(result.Subject)},
		{"Rkey", MarkdownCode(result.Rkey)},
	}
	if result.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, DetailField{"CID", MarkdownCode(result.CID)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderReactionDeleteMarkdown(writer io.Writer, result *backend.ReactionDeleteResult) error {
	fields := []DetailField{{"Deleted", MarkdownCode(result.Rkey)}}
	if result.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(result.URI)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderStateResultMarkdown(writer io.Writer, result *backend.StateResult) error {
	fields := []DetailField{
		{"Rkey", MarkdownCode(result.Rkey)},
		{"State", EscapeMarkdownInline(result.State)},
	}
	if result.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(result.URI)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderAssignResultMarkdown(writer io.Writer, result *backend.AssignResult) error {
	assignees := "none"
	if names := AssigneeNames(result.Assignees); names != "" {
		assignees = EscapeMarkdownInline(names)
	}
	fields := []DetailField{
		{"Rkey", MarkdownCode(result.Rkey)},
		{"Assignees", assignees},
	}
	if result.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, DetailField{"CID", MarkdownCode(result.CID)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderRepoEditMarkdown(writer io.Writer, result *backend.RepoEditResult) error {
	fields := []DetailField{{"URI", MarkdownCode(result.URI)}}
	if result.Description != "" {
		fields = append(fields, DetailField{"Description", EscapeMarkdownInline(result.Description)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderRepoDefaultRemoteMarkdown(writer io.Writer, result *backend.RepoDefaultRemoteResult) error {
	switch result.Action {
	case app.DefaultRemoteActionSet:
		fields := []DetailField{{"Remote", MarkdownCode(result.Remote)}}
		if result.Target != "" {
			fields = append(fields, DetailField{"Repository", EscapeMarkdownInline(result.Target)})
		}
		if result.Host != "" {
			fields = append(fields, DetailField{"Host", MarkdownCode(result.Host)})
		}
		if result.URL != "" {
			fields = append(fields, DetailField{"URL", MarkdownCode(result.URL)})
		}
		if len(result.Cleared) > 0 {
			fields = append(fields, DetailField{"Cleared", joinMarkdownCodeList(result.Cleared)})
		}
		return RenderMarkdownFields(writer, "", fields)
	case app.DefaultRemoteActionUnset:
		if len(result.Cleared) == 0 {
			_, err := io.WriteString(writer, "No preferred Git remote was set.\n")
			return err
		}
		return RenderMarkdownFields(writer, "", []DetailField{
			{"Unset", joinMarkdownCodeList(result.Cleared)},
		})
	default:
		if len(result.Candidates) == 0 {
			_, err := io.WriteString(writer, "_No Git remotes point to a Tangled repository._\n")
			return err
		}
		rows := make([][]string, 0, len(result.Candidates))
		for _, candidate := range result.Candidates {
			preferred := ""
			if candidate.Preferred {
				preferred = "✓"
			}
			rows = append(rows, []string{
				preferred,
				markdownCodeTableCell(candidate.Remote),
				escapeMarkdownTableProse(candidate.Target),
				markdownCodeTableCell(candidate.Host),
			})
		}
		return renderMarkdownRawTable(writer, []string{"Default", "Remote", "Repository", "Host"}, rows)
	}
}

func renderPipelineCancelMarkdown(writer io.Writer, result *backend.PipelineCancelResult) error {
	fields := []DetailField{
		{"Pipeline", MarkdownCode(result.Pipeline)},
		{"Cancellation Requested", strconv.FormatBool(result.CancellationRequested)},
	}
	if len(result.Workflows) > 0 {
		fields = append(fields, DetailField{"Workflows", joinMarkdownCodeList(result.Workflows)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderPipelineTriggerMarkdown(writer io.Writer, result *backend.PipelineTriggerResult) error {
	fields := []DetailField{{"Commit", MarkdownCode(result.Commit)}}
	if result.Ref != "" {
		fields = append(fields, DetailField{"Ref", MarkdownCode(result.Ref)})
	}
	if result.Pipeline != "" {
		fields = append(fields, DetailField{"Pipeline", MarkdownCode(result.Pipeline)})
	}
	if len(result.Pipelines) > 0 {
		fields = append(fields, DetailField{"Pipelines", joinMarkdownCodeList(result.Pipelines)})
	}
	if len(result.Workflows) > 0 {
		fields = append(fields, DetailField{"Workflows", joinMarkdownCodeList(result.Workflows)})
	}
	if len(result.Inputs) > 0 {
		pairs := make([]string, 0, len(result.Inputs))
		for _, input := range result.Inputs {
			pairs = append(pairs, input.Key+"="+input.Value)
		}
		fields = append(fields, DetailField{"Inputs", joinMarkdownCodeList(pairs)})
	}
	if result.Message != "" {
		fields = append(fields, DetailField{"Message", EscapeMarkdownInline(result.Message)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderPipelineRetryMarkdown(writer io.Writer, result *backend.PipelineRetryResult) error {
	fields := []DetailField{
		{"Pipeline", MarkdownCode(result.Pipeline)},
		{"Original Pipeline", MarkdownCode(result.OriginalPipeline)},
	}
	if len(result.Workflows) > 0 {
		fields = append(fields, DetailField{"Workflows", joinMarkdownCodeList(result.Workflows)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func RenderPipelineStatusesMarkdown(writer io.Writer, result *backend.PipelineStatusesResult) error {
	if result == nil || len(result.Items) == 0 {
		_, err := io.WriteString(writer, "_No pipelines found for the requested commits._\n")
		return err
	}
	rows := make([][]string, 0, len(result.Items))
	for _, item := range result.Items {
		pipelineID := ""
		summary := ""
		created := ""
		if item.Pipeline != nil {
			pipelineID = markdownCodeTableCell(item.Pipeline.ID)
			summary = escapeMarkdownTableProse(PipelineStatusSummaryWithTheme(UITheme{}, item.Pipeline.Workflows))
			created = escapeMarkdownTableProse(ShortDate(item.Pipeline.CreatedAt))
		}
		rows = append(rows, []string{
			markdownCodeTableCell(ShortCommit(item.Commit)),
			pipelineID,
			escapeMarkdownTableProse(item.State),
			summary,
			created,
		})
	}
	return renderMarkdownRawTable(writer, []string{"Commit", "Pipeline", "Status", "Workflows", "Created"}, rows)
}

func RenderSpindleInfoMarkdown(writer io.Writer, info *backend.SpindleInfoResult) error {
	fields := []DetailField{{"Host", MarkdownCode(info.Host)}}
	if info.DID != "" {
		fields = append(fields, DetailField{"DID", MarkdownCode(info.DID)})
	}
	if info.Version != "" {
		fields = append(fields, DetailField{"Version", EscapeMarkdownInline(info.Version)})
	}
	if len(info.Capabilities) > 0 {
		fields = append(fields, DetailField{"Capabilities", joinMarkdownCodeList(info.Capabilities)})
	}
	if info.ContactEmail != "" {
		fields = append(fields, DetailField{"Contact", EscapeMarkdownInline(info.ContactEmail)})
	}
	if info.PrivacyPolicy != "" {
		fields = append(fields, DetailField{"Privacy Policy", EscapeMarkdownInline(info.PrivacyPolicy)})
	}
	if info.TermsOfService != "" {
		fields = append(fields, DetailField{"Terms of Service", EscapeMarkdownInline(info.TermsOfService)})
	}
	healthValue := "unhealthy"
	if info.Healthy {
		healthValue = fmt.Sprintf("ok (HTTP %d, %dms)", info.HealthStatus, info.HealthLatencyMs)
	} else if info.HealthError != "" {
		healthValue = "unhealthy (" + EscapeMarkdownInline(info.HealthError) + ")"
	}
	fields = append(fields, DetailField{"Health", healthValue})
	return RenderMarkdownFields(writer, "Spindle", fields)
}

func renderRepoCreateMarkdown(writer io.Writer, repo *backend.RepoCreateResult) error {
	fields := []DetailField{
		{"Repository", EscapeMarkdownInline(repo.Handle + "/" + repo.Name)},
		{"Knot", MarkdownCode(repo.Knot)},
	}
	if repo.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(repo.URI)})
	}
	if repo.RepoDID != "" {
		fields = append(fields, DetailField{"Repo DID", MarkdownCode(repo.RepoDID)})
	}
	if repo.Private {
		fields = append(fields, DetailField{"Visibility", "private"})
	}
	if repo.DefaultBranch != "" {
		fields = append(fields, DetailField{"Default Branch", MarkdownCode(repo.DefaultBranch)})
	}
	if !repo.Declared && repo.RepoDID != "" {
		fields = append(fields, DetailField{"Declared", "false"})
		if repo.Private {
			fields = append(fields, DetailField{"Note", fmt.Sprintf("Could not confirm setup for private repository %s/%s; check repository DID %s before retrying.", EscapeMarkdownInline(repo.Handle), EscapeMarkdownInline(repo.Name), MarkdownCode(repo.RepoDID))})
		} else {
			fields = append(fields, DetailField{"Note", fmt.Sprintf("Repository %s has no confirmed owner declaration; inspect it before retrying.", MarkdownCode(repo.RepoDID))})
		}
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderRepoForkMarkdown(writer io.Writer, fork *backend.RepoForkResult) error {
	fields := []DetailField{
		{"Repository", EscapeMarkdownInline(fork.Handle + "/" + fork.Name)},
		{"Knot", MarkdownCode(fork.Knot)},
	}
	if fork.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(fork.URI)})
	}
	if fork.RepoDID != "" {
		fields = append(fields, DetailField{"Repo DID", MarkdownCode(fork.RepoDID)})
	}
	if fork.Private {
		fields = append(fields, DetailField{"Visibility", "private"})
	}
	if fork.ImportStatus != "" {
		fields = append(fields, DetailField{"Import Status", EscapeMarkdownInline(fork.ImportStatus)})
	}
	if !fork.Declared && fork.RepoDID != "" {
		fields = append(fields, DetailField{"Declared", "false"})
		if fork.Private {
			fields = append(fields, DetailField{"Note", fmt.Sprintf("Could not confirm setup for private repository %s/%s; check repository DID %s before retrying.", EscapeMarkdownInline(fork.Handle), EscapeMarkdownInline(fork.Name), MarkdownCode(fork.RepoDID))})
		} else {
			fields = append(fields, DetailField{"Note", fmt.Sprintf("Repository %s has no confirmed owner declaration; inspect it before retrying.", MarkdownCode(fork.RepoDID))})
		}
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderPRCreateMarkdown(writer io.Writer, created *backend.PRCreateResult) error {
	fields := []DetailField{
		{"Title", EscapeMarkdownInline(created.Title)},
		{"URI", MarkdownCode(created.URI)},
		{"Patch Status", EscapeMarkdownInline(created.PatchStatus)},
	}
	if created.Base != "" || created.Head != "" {
		fields = append(fields, DetailField{"Commits", MarkdownCode(created.Base) + " .. " + MarkdownCode(created.Head)})
	}
	switch created.PatchStatus {
	case backend.PatchRejected:
		fields = append(fields, DetailField{"Note", fmt.Sprintf("Created ticket %s, but its patch was rejected; remove or reuse the ticket before retrying.", MarkdownCode(created.URI))})
	case backend.PatchUnknown:
		fields = append(fields, DetailField{"Note", fmt.Sprintf("Created ticket %s, but could not confirm whether its patch was saved; inspect it before retrying.", MarkdownCode(created.URI))})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderUpdatedRecordMarkdown(writer io.Writer, result backend.UpdatedRecordResult) error {
	fields := []DetailField{{"Rkey", MarkdownCode(result.Rkey)}}
	if result.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, DetailField{"CID", MarkdownCode(result.CID)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderPRUpdateMarkdown(writer io.Writer, result backend.PRUpdateResult) error {
	fields := []DetailField{
		{"Rkey", MarkdownCode(result.Rkey)},
		{"Version", strconv.Itoa(result.Version)},
	}
	if result.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, DetailField{"CID", MarkdownCode(result.CID)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func RenderItemListMarkdown(writer io.Writer, items []backend.Item, columns []ListColumn, emptyMessage string) error {
	if len(items) == 0 {
		_, err := fmt.Fprintf(writer, "_%s_\n", emptyMessage)
		return err
	}
	if len(columns) == 0 {
		columns = defaultPipedListColumns
	}
	header := make([]string, len(columns))
	for i, column := range columns {
		header[i] = column.markdownHeader()
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		row := make([]string, len(columns))
		for i, column := range columns {
			row[i] = column.markdownTableCell(item)
		}
		rows = append(rows, row)
	}
	return renderMarkdownRawTable(writer, header, rows)
}

func (column ListColumn) markdownHeader() string {
	switch column {
	case ColumnRkey:
		return "Rkey"
	case columnState:
		return "State"
	case ColumnTitle:
		return "Title"
	case ColumnAuthor:
		return "Author"
	case ColumnAssignees:
		return "Assignees"
	case columnUpdated:
		return "Updated"
	case columnCreated:
		return "Created"
	case columnLabels:
		return "Labels"
	case columnComments:
		return "Comments"
	case columnBranch:
		return "Branch"
	default:
		return string(column)
	}
}

func (column ListColumn) markdownTableCell(item backend.Item) string {
	switch column {
	case ColumnRkey:
		return markdownCodeTableCell(item.Rkey)
	case columnLabels:
		return markdownLabelTableCell(item.Labels)
	case columnBranch:
		return markdownBranchTableCell(item.SourceBranch, item.TargetBranch)
	case columnState, ColumnTitle, ColumnAuthor, ColumnAssignees, columnUpdated, columnCreated, columnComments:
		return escapeMarkdownTableProse(column.plainValue(item))
	default:
		return escapeMarkdownTableProse(column.plainValue(item))
	}
}

func markdownBranchInline(sourceBranch, targetBranch string) string {
	switch {
	case sourceBranch != "" && targetBranch != "":
		return MarkdownCode(sourceBranch) + " -> " + MarkdownCode(targetBranch)
	case sourceBranch != "":
		return MarkdownCode(sourceBranch)
	case targetBranch != "":
		return MarkdownCode(targetBranch)
	default:
		return ""
	}
}

func markdownBranchTableCell(sourceBranch, targetBranch string) string {
	switch {
	case sourceBranch != "" && targetBranch != "":
		return markdownCodeTableCell(sourceBranch) + " -> " + markdownCodeTableCell(targetBranch)
	case sourceBranch != "":
		return markdownCodeTableCell(sourceBranch)
	case targetBranch != "":
		return markdownCodeTableCell(targetBranch)
	default:
		return ""
	}
}

func RenderTicketViewMarkdown(writer io.Writer, view *backend.ViewResult) error {
	var out strings.Builder
	title := strings.TrimSpace(EscapeMarkdownInline(view.Title))
	switch {
	case title != "" && view.Rkey != "":
		fmt.Fprintf(&out, "# %s (%s)\n\n", title, MarkdownCode("#"+view.Rkey))
	case title != "":
		fmt.Fprintf(&out, "# %s\n\n", title)
	case view.Rkey != "":
		fmt.Fprintf(&out, "# %s\n\n", MarkdownCode("#"+view.Rkey))
	}

	fields := []DetailField{
		{"State", EscapeMarkdownInline(view.State)},
		{"Author", EscapeMarkdownInline(view.Author.Handle)},
		{"Created", EscapeMarkdownInline(LocalTimestamp(view.CreatedAt))},
	}
	if branch := markdownBranchInline(view.SourceBranch, view.TargetBranch); branch != "" {
		fields = append(fields, DetailField{"Branch", branch})
	}
	if view.RoundCount > 0 || view.Head != "" {
		round := strconv.Itoa(view.RoundCount)
		if view.Head != "" {
			round += fmt.Sprintf(" (head %s)", MarkdownCode(ShortCommit(view.Head)))
		}
		fields = append(fields, DetailField{"Round", round})
	}
	if assignees := AssigneeNames(view.Assignees); assignees != "" {
		fields = append(fields, DetailField{"Assignees", EscapeMarkdownInline(assignees)})
	}
	if len(view.Labels) > 0 {
		fields = append(fields, DetailField{"Labels", markdownLabelList(view.Labels)})
	}
	writeMarkdownBulletFields(&out, fields)

	if view.Body != "" {
		out.WriteByte('\n')
		out.WriteString(view.Body)
		if !strings.HasSuffix(view.Body, "\n") {
			out.WriteByte('\n')
		}
	}
	if err := appendTicketRoundsMarkdown(&out, view.Rounds); err != nil {
		return err
	}
	if err := appendTicketChecksMarkdown(&out, view.Pipelines); err != nil {
		return err
	}
	appendTicketCommentsMarkdown(&out, view.Comments)
	_, err := io.WriteString(writer, out.String())
	return err
}

func renderCommentViewMarkdown(writer io.Writer, view *backend.CommentViewResult) error {
	var out strings.Builder
	fmt.Fprintf(&out, "# Comment (%s)\n\n", MarkdownCode("#"+view.Rkey))
	fields := []DetailField{
		{"Author", EscapeMarkdownInline(view.Author.Handle)},
		{"Created", EscapeMarkdownInline(LocalTimestamp(view.CreatedAt))},
	}
	subjectLabel := "Subject"
	switch view.SubjectKind {
	case "issue":
		subjectLabel = "Issue"
	case "pull":
		subjectLabel = "Pull Request"
	}
	switch {
	case view.SubjectRkey != "" && view.SubjectTitle != "":
		fields = append(fields, DetailField{subjectLabel, MarkdownCode("#"+view.SubjectRkey) + " " + EscapeMarkdownInline(view.SubjectTitle)})
	case view.SubjectRkey != "":
		fields = append(fields, DetailField{subjectLabel, MarkdownCode("#" + view.SubjectRkey)})
	case view.SubjectURI != "":
		fields = append(fields, DetailField{subjectLabel, MarkdownCode(view.SubjectURI)})
	}
	if view.ReplyTo != "" {
		fields = append(fields, DetailField{"Reply To", MarkdownCode(ShortRecordKey(view.ReplyTo))})
	}
	if view.Commit != "" {
		fields = append(fields, DetailField{"Commit", MarkdownCode(ShortCommit(view.Commit))})
	}
	if view.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(view.URI)})
	}
	if view.CID != "" {
		fields = append(fields, DetailField{"CID", MarkdownCode(view.CID)})
	}
	writeMarkdownBulletFields(&out, fields)
	if view.Body != "" {
		out.WriteByte('\n')
		out.WriteString(view.Body)
		if !strings.HasSuffix(view.Body, "\n") {
			out.WriteByte('\n')
		}
	}
	_, err := io.WriteString(writer, out.String())
	return err
}

func appendTicketRoundsMarkdown(out *strings.Builder, rounds []backend.PatchRound) error {
	if len(rounds) <= 1 {
		return nil
	}
	out.WriteString("\n## Rounds\n\n")
	rows := make([][]string, 0, len(rounds))
	for i, round := range rounds {
		rows = append(rows, []string{
			strconv.Itoa(i + 1),
			markdownCodeTableCell(ShortCommit(round.Base)),
			markdownCodeTableCell(ShortCommit(round.Head)),
			markdownCodeTableCell(round.SourceBranch),
			escapeMarkdownTableProse(ShortDate(round.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(out, []string{"Round", "Base", "Head", "Branch", "Created"}, rows)
}

func appendTicketChecksMarkdown(out *strings.Builder, pipelines []backend.Pipeline) error {
	if pipelines == nil {
		return nil
	}
	out.WriteString("\n## Checks\n\n")
	return renderPipelineListMarkdown(out, pipelines)
}

func appendTicketCommentsMarkdown(out *strings.Builder, comments []backend.Comment) {
	if comments == nil {
		return
	}
	out.WriteString("\n## Comments\n\n")
	if len(comments) == 0 {
		out.WriteString("_No comments._\n")
		return
	}
	for i, comment := range comments {
		if i > 0 {
			out.WriteByte('\n')
		}
		fmt.Fprintf(out, "### %s (%s, %s)\n\n", EscapeMarkdownInline(comment.Author.Handle), EscapeMarkdownInline(LocalTimestamp(comment.CreatedAt)), MarkdownCode(comment.Rkey))
		if comment.ReplyTo != "" {
			fmt.Fprintf(out, "> Replying to %s\n\n", MarkdownCode(ShortRecordKey(comment.ReplyTo)))
		}
		if comment.Commit != nil && comment.Commit.OID != "" {
			fmt.Fprintf(out, "> Pinned to commit %s\n\n", MarkdownCode(ShortCommit(comment.Commit.OID)))
		}
		out.WriteString(comment.Body)
		if !strings.HasSuffix(comment.Body, "\n") {
			out.WriteByte('\n')
		}
	}
}

func RenderRepoListMarkdown(writer io.Writer, items []backend.RepoItem, includeStars bool) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No repositories found._\n")
		return err
	}
	header := []string{"Name", "Knot", "Description", "Created"}
	if includeStars {
		header[3] = "Stars"
	}
	rows := make([][]string, 0, len(items))
	for _, repo := range items {
		name := repo.Name
		if includeStars && repo.Author != "" {
			name = repo.Author + "/" + repo.Name
		}
		if repo.Private {
			name += " (private)"
		}
		last := ShortDate(repo.CreatedAt)
		if includeStars {
			last = strconv.FormatInt(repo.Stars, 10)
		}
		rows = append(rows, []string{
			escapeMarkdownTableProse(name),
			markdownCodeTableCell(repo.Knot),
			escapeMarkdownTableProse(repo.Description),
			escapeMarkdownTableProse(last),
		})
	}
	return renderMarkdownRawTable(writer, header, rows)
}

func RenderRepoViewMarkdown(writer io.Writer, item *backend.RepoItem, readme string) error {
	var out strings.Builder
	heading := EscapeMarkdownInline(item.Name)
	if item.Author != "" {
		heading = fmt.Sprintf("%s (%s)", heading, MarkdownCode(item.Author))
	}
	fmt.Fprintf(&out, "# %s\n\n", heading)
	if item.Description != "" {
		fmt.Fprintf(&out, "%s\n\n", EscapeMarkdownInline(item.Description))
	}

	fields := []DetailField{
		{"Knot", MarkdownCode(item.Knot)},
		{"URI", MarkdownCode(item.URI)},
		{"Created", EscapeMarkdownInline(LocalTimestamp(item.CreatedAt))},
	}
	if item.Private {
		fields = append(fields, DetailField{"Visibility", "private"})
	}
	if item.Website != "" {
		fields = append(fields, DetailField{"Website", EscapeMarkdownInline(item.Website)})
	}
	if item.Spindle != "" {
		fields = append(fields, DetailField{"Spindle", MarkdownCode(item.Spindle)})
	}
	if item.ContributionPolicy != "" {
		fields = append(fields, DetailField{"Contributions", EscapeMarkdownInline(item.ContributionPolicy)})
	}
	if len(item.Topics) > 0 {
		fields = append(fields, DetailField{"Topics", joinMarkdownCodeList(item.Topics)})
	}
	if source := FormatRepoSource(item.Source); source != "" {
		fields = append(fields, DetailField{"Source", MarkdownCode(source)})
	}
	if len(item.Labels) > 0 {
		fields = append(fields, DetailField{"Labels", markdownLabelList(item.Labels)})
	}
	if item.RepoDid != "" {
		fields = append(fields, DetailField{"Repo DID", MarkdownCode(item.RepoDid)})
	}
	if item.Pipeline != nil {
		fields = append(fields, DetailField{"Pipeline", EscapeMarkdownInline(PipelineStatusSummaryWithTheme(UITheme{}, item.Pipeline.Workflows))})
	}
	writeMarkdownBulletFields(&out, fields)

	if readme != "" {
		out.WriteByte('\n')
		out.WriteString(readme)
		if !strings.HasSuffix(readme, "\n") {
			out.WriteByte('\n')
		}
	}
	_, err := io.WriteString(writer, out.String())
	return err
}

func RenderCollaboratorListMarkdown(writer io.Writer, items []backend.Collaborator) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No collaborators found._\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		verified := ""
		if item.VerifiedAt != "" {
			verified = ShortDate(item.VerifiedAt)
		}
		rows = append(rows, []string{
			escapeMarkdownTableProse(item.Subject.Handle),
			escapeMarkdownTableProse(item.AddedBy.Handle),
			escapeMarkdownTableProse(ShortDate(item.EffectiveSince)),
			escapeMarkdownTableProse(verified),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Collaborator", "Added By", "Effective", "Verified"}, rows)
}

func renderCollaboratorChangeMarkdown(writer io.Writer, res *backend.CollaboratorChangeResult) error {
	fields := []DetailField{
		{"Action", EscapeMarkdownInline(res.Action)},
		{"Repository", EscapeMarkdownInline(res.Repo)},
		{"Repo DID", MarkdownCode(res.RepoDID)},
		{"Collaborator", EscapeMarkdownInline(res.Subject.Handle)},
		{"Collaborator DID", MarkdownCode(res.Subject.DID)},
		{"URI", MarkdownCode(res.URI)},
	}
	return RenderMarkdownFields(writer, "", fields)
}

func RenderLabelListMarkdown(writer io.Writer, items []backend.LabelDefinition) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No labels found._\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		colorCell := ""
		if item.Color != "" {
			colorCell = markdownCodeTableCell(item.Color)
		}
		rows = append(rows, []string{
			escapeMarkdownTableProse(item.Name),
			markdownCodeTableCell(item.Key),
			colorCell,
			escapeMarkdownTableProse(ShortDate(item.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Name", "Key", "Color", "Created"}, rows)
}

func renderLabelMutationMarkdown(writer io.Writer, result *backend.LabelMutationResult) error {
	fields := []DetailField{
		{"Name", EscapeMarkdownInline(result.Name)},
		{"Key", MarkdownCode(result.Key)},
	}
	if result.Color != "" {
		fields = append(fields, DetailField{"Color", MarkdownCode(result.Color)})
	}
	if result.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, DetailField{"CID", MarkdownCode(result.CID)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func renderLabelDeleteMarkdown(writer io.Writer, result *backend.LabelDeleteResult) error {
	fields := []DetailField{{"Deleted", MarkdownCode(result.Key)}}
	if result.Name != "" {
		fields = append(fields, DetailField{"Name", EscapeMarkdownInline(result.Name)})
	}
	if result.URI != "" {
		fields = append(fields, DetailField{"URI", MarkdownCode(result.URI)})
	}
	return RenderMarkdownFields(writer, "", fields)
}

func RenderRepoPermissionsMarkdown(writer io.Writer, perms *backend.RepoPermissionsResult) error {
	fields := []DetailField{{"Repo DID", MarkdownCode(perms.RepoDID)}}
	if perms.Viewer != "" {
		fields = append(fields, DetailField{"Viewer", MarkdownCode(perms.Viewer)})
	}
	fields = append(fields,
		DetailField{"Role", EscapeMarkdownInline(perms.Role)},
		DetailField{"Can Push", strconv.FormatBool(perms.CanPush)},
		DetailField{"Can Contribute", FormatOptionalBool(perms.CanContribute)},
	)
	if perms.ContributionPolicy != "" {
		fields = append(fields, DetailField{"Policy", EscapeMarkdownInline(perms.ContributionPolicy)})
	}
	return RenderMarkdownFields(writer, "Permissions", fields)
}

func renderPipelineListMarkdown(writer io.Writer, pipelines []backend.Pipeline) error {
	if len(pipelines) == 0 {
		_, err := io.WriteString(writer, "_No pipelines found._\n")
		return err
	}
	rows := make([][]string, 0, len(pipelines))
	for _, pipeline := range pipelines {
		rows = append(rows, []string{
			markdownCodeTableCell(pipeline.ID),
			markdownCodeTableCell(ShortCommit(pipeline.Commit)),
			escapeMarkdownTableProse(PipelineTrigger(pipeline.Trigger)),
			escapeMarkdownTableProse(PipelineStatusSummaryWithTheme(UITheme{}, pipeline.Workflows)),
			escapeMarkdownTableProse(ShortDate(pipeline.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"ID", "Commit", "Trigger", "Status", "Created"}, rows)
}

func renderPipelineViewMarkdown(writer io.Writer, pipeline *backend.Pipeline) error {
	var out strings.Builder
	fmt.Fprintf(&out, "# Pipeline %s\n\n", MarkdownCode(pipeline.ID))
	fields := []DetailField{
		{"Commit", MarkdownCode(pipeline.Commit)},
		{"Trigger", EscapeMarkdownInline(PipelineTrigger(pipeline.Trigger))},
		{"Status", EscapeMarkdownInline(PipelineStatusSummaryWithTheme(UITheme{}, pipeline.Workflows))},
		{"Created", EscapeMarkdownInline(LocalTimestamp(pipeline.CreatedAt))},
	}
	if pipeline.SourceRepo != "" {
		fields = append(fields, DetailField{"Source Repo", MarkdownCode(pipeline.SourceRepo)})
	}
	writeMarkdownBulletFields(&out, fields)
	out.WriteByte('\n')

	if len(pipeline.Workflows) == 0 {
		out.WriteString("_No workflows found._\n")
		_, err := io.WriteString(writer, out.String())
		return err
	}
	rows := make([][]string, 0, len(pipeline.Workflows))
	for _, workflow := range pipeline.Workflows {
		rows = append(rows, []string{
			markdownCodeTableCell(workflow.Name),
			escapeMarkdownTableProse(WorkflowStatusLabel(workflow.Status)),
			escapeMarkdownTableProse(LocalTimestamp(workflow.StartedAt)),
			escapeMarkdownTableProse(LocalTimestamp(workflow.FinishedAt)),
			escapeMarkdownTableProse(workflow.Error),
		})
	}
	if _, err := io.WriteString(writer, out.String()); err != nil {
		return err
	}
	return renderMarkdownRawTable(writer, []string{"Workflow", "Status", "Started", "Finished", "Error"}, rows)
}
