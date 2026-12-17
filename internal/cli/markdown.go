package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

// outputWithMarkdown dispatches JSON, raw Markdown, template, or human output.
// Use it when Markdown needs command-specific context beyond data itself.
//
//nolint:forbidigo // generic output boundary forwards domain values to JSON/Markdown/template/human renderers
func outputWithMarkdown[T any](cmd *cobra.Command, data T, markdown func(io.Writer, T) error, human func(T)) error {
	mode, err := resolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if mode.kind == outputJSON {
		return renderJSON(cmd.OutOrStdout(), data)
	}
	//nolint:forbidigo // generic type assertion checks optional MutationWarnings interface
	if result, ok := any(data).(interface{ MutationWarnings() []string }); ok && !isQuiet(cmd) {
		renderWarnings(cmd.ErrOrStderr(), result.MutationWarnings())
	}
	handled, err := maybeRenderTemplate(cmd, mode, data)
	if err != nil {
		return err
	}
	if handled {
		return nil
	}
	if mode.kind == outputMarkdown {
		if markdown != nil {
			return markdown(cmd.OutOrStdout(), data)
		}
		return renderMarkdownValue(cmd.OutOrStdout(), data)
	}
	if human != nil {
		human(data)
	}
	return nil
}

//nolint:forbidigo // type-switched Markdown renderer for domain results
func renderMarkdownValue(writer io.Writer, data any) error {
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
	case *app.ViewResult:
		return true, renderTicketViewMarkdown(writer, v)
	case *app.CommentViewResult:
		return true, renderCommentViewMarkdown(writer, v)
	case *app.StringViewResult:
		return true, renderStringViewMarkdown(writer, v)
	case *app.PullWatchResult:
		return true, renderPullWatchMarkdown(writer, v)
	case app.PullDiffResult:
		_, err := io.WriteString(writer, markdownCodeBlock("diff", v.Patch))
		return true, err
	case *app.BrowseResult:
		_, err := fmt.Fprintln(writer, v.URL)
		return true, err
	default:
		return false, nil
	}
}

//nolint:forbidigo // type-switched Markdown renderer for auth and attestation results
func renderAuthMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case []app.AuthAccountResult:
		return true, renderAuthListMarkdown(writer, v)
	case *app.AuthAccountResult:
		return true, renderMarkdownFields(writer, "Active account changed", []detailField{
			{"Account", escapeMarkdownInline(v.Handle)},
			{"DID", markdownCode(v.DID)},
			{"Method", escapeMarkdownInline(v.Method)},
		})
	case *app.AuthDelegationResult:
		return true, renderAuthDelegationMarkdown(writer, v)
	case *app.AuthSetupGitResult:
		return true, renderAuthSetupGitMarkdown(writer, v)
	case *app.AuthStatusResult:
		return true, renderAuthStatusMarkdown(writer, v)
	case *app.AuthLogoutResult:
		return true, renderAuthLogoutMarkdown(writer, v)
	case app.AccessTokenResult:
		_, err := io.WriteString(writer, markdownCode(v.Token)+"\n")
		return true, err
	case *app.AuthDirResult:
		_, err := io.WriteString(writer, markdownCode(v.Path)+"\n")
		return true, err
	case *app.AttestationListResult:
		return true, renderAttestationListMarkdown(writer, v)
	case *app.AttestationRetryResult:
		return true, renderMarkdownFields(writer, "Attestations", []detailField{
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
	case app.ConfigSetting:
		_, err := io.WriteString(writer, markdownCode(v.Value)+"\n")
		return true, err
	case *app.ConfigListResult:
		return true, renderConfigListMarkdown(writer, v.Items, false)
	case *app.ConfigPathResult:
		_, err := io.WriteString(writer, markdownCode(v.Path)+"\n")
		return true, err
	default:
		return false, nil
	}
}

func renderConfigListMarkdown(writer io.Writer, items []app.ConfigSetting, showOrigin bool) error {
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
		row := []string{markdownCodeTableCell(item.Key), markdownCodeTableCell(item.Value)}
		if showOrigin {
			row = append(row, markdownCodeTableCell(formatConfigOrigin(item)))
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
	case *app.CreatedRecordResult:
		return true, renderCreatedRecordMarkdown(writer, v)
	case *app.UpdatedRecordResult:
		return true, renderUpdatedRecordMarkdown(writer, *v)
	case app.UpdatedRecordResult:
		return true, renderUpdatedRecordMarkdown(writer, v)
	case *app.PRUpdateResult:
		return true, renderPRUpdateMarkdown(writer, *v)
	case app.PRUpdateResult:
		return true, renderPRUpdateMarkdown(writer, v)
	case *app.StateResult:
		return true, renderStateResultMarkdown(writer, v)
	case *app.AssignResult:
		return true, renderAssignResultMarkdown(writer, v)
	case *app.MergePullResult:
		return true, renderMergePullMarkdown(writer, v)
	case *app.SSHKeyAddResult:
		return true, renderMarkdownFields(writer, "", []detailField{
			{"Name", escapeMarkdownInline(v.Name)},
			{"URI", markdownCode(v.URI)},
		})
	case *app.LabelMutationResult:
		return true, renderLabelMutationMarkdown(writer, v)
	case *app.ArtifactUploadResult:
		return true, renderArtifactUploadMarkdown(writer, v)
	case *app.ArtifactDeleteResult:
		return true, renderArtifactDeleteMarkdown(writer, v)
	default:
		return false, nil
	}
}

//nolint:forbidigo // type-switched Markdown renderer for delete mutation results
func renderDeleteMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case *app.DeletedRecordResult:
		return true, renderDeletedRecordMarkdown(writer, v.Rkey, "")
	case *app.CommentDeleteResult:
		return true, renderDeletedRecordMarkdown(writer, v.Rkey, v.URI)
	case *app.TicketDeleteResult:
		return true, renderDeletedRecordMarkdown(writer, v.Rkey, v.URI)
	case *app.LabelDeleteResult:
		return true, renderLabelDeleteMarkdown(writer, v)
	default:
		return false, nil
	}
}

func renderDeletedRecordMarkdown(writer io.Writer, rkey, uri string) error {
	fields := []detailField{{"Deleted", markdownCode(rkey)}}
	if uri != "" {
		fields = append(fields, detailField{"URI", markdownCode(uri)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderMergePullMarkdown(writer io.Writer, result *app.MergePullResult) error {
	fields := []detailField{{"Rkey", markdownCode(result.Rkey)}}
	if result.Style != "" {
		fields = append(fields, detailField{"Style", escapeMarkdownInline(result.Style)})
	}
	fields = append(fields,
		detailField{"Merged", strconv.FormatBool(result.Merged)},
		detailField{"Status Recorded", strconv.FormatBool(result.StatusRecorded)},
	)
	return renderMarkdownFields(writer, "", fields)
}

//nolint:forbidigo // type-switched Markdown renderer for reaction results
func renderReactionMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case *app.ReactionCreateResult:
		return true, renderReactionCreateMarkdown(writer, v)
	case *app.ReactionDeleteResult:
		return true, renderReactionDeleteMarkdown(writer, v)
	default:
		return false, nil
	}
}

//nolint:forbidigo // type-switched Markdown renderer for repository and pull request results
func renderRepoMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case *app.RepoCreateResult:
		return true, renderRepoCreateMarkdown(writer, v)
	case *app.RepoCloneResult:
		return true, renderMarkdownFields(writer, "", []detailField{
			{"Repository", escapeMarkdownInline(v.Handle + "/" + v.Repo)},
			{"Destination", markdownCode(v.Destination)},
		})
	case *app.RepoEditResult:
		return true, renderRepoEditMarkdown(writer, v)
	case *app.RepoDeleteResult:
		return true, renderMarkdownFields(writer, "", []detailField{{"Deleted", markdownCode(v.URI)}})
	case *app.RepoDefaultBranchResult:
		return true, renderMarkdownFields(writer, "", []detailField{
			{"URI", markdownCode(v.URI)},
			{"Default Branch", markdownCode(v.Branch)},
		})
	case *app.RepoDefaultRemoteResult:
		return true, renderRepoDefaultRemoteMarkdown(writer, v)
	case *app.RepoForkResult:
		return true, renderRepoForkMarkdown(writer, v)
	case *app.RepoPermissionsResult:
		return true, renderRepoPermissionsMarkdown(writer, v)
	case *app.CollaboratorChangeResult:
		return true, renderCollaboratorChangeMarkdown(writer, v)
	case *app.PRCreateResult:
		return true, renderPRCreateMarkdown(writer, v)
	case *app.PRCheckoutResult:
		return true, renderMarkdownFields(writer, "", []detailField{
			{"Rkey", markdownCode(v.Rkey)},
			{"Branch", markdownCode(v.Branch)},
		})
	default:
		return false, nil
	}
}

//nolint:forbidigo // type-switched Markdown renderer for pipeline results
func renderPipelineMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case []app.Pipeline:
		return true, renderPipelineListMarkdown(writer, v)
	case *app.Pipeline:
		return true, renderPipelineViewMarkdown(writer, v)
	case *app.PipelineCancelResult:
		return true, renderPipelineCancelMarkdown(writer, v)
	case *app.PipelineTriggerResult:
		return true, renderPipelineTriggerMarkdown(writer, v)
	case *app.PipelineApproveResult:
		return true, renderMarkdownFields(writer, "", []detailField{
			{"Pipeline", markdownCode(v.Pipeline)},
			{"Approval Requested", strconv.FormatBool(v.ApprovalRequested)},
		})
	case *app.PipelineRetryResult:
		return true, renderPipelineRetryMarkdown(writer, v)
	case *app.PipelineStatusesResult:
		return true, renderPipelineStatusesMarkdown(writer, v)
	case *app.SpindleInfoResult:
		return true, renderSpindleInfoMarkdown(writer, v)
	case *app.SecretListResult:
		return true, renderSecretListMarkdown(writer, v.Items)
	case *app.SecretAddResult:
		return true, renderMarkdownFields(writer, "", []detailField{
			{"Key", markdownCode(v.Key)},
			{"Added", strconv.FormatBool(v.Added)},
		})
	case *app.SecretDeleteResult:
		return true, renderMarkdownFields(writer, "", []detailField{
			{"Key", markdownCode(v.Key)},
			{"Deleted", strconv.FormatBool(v.Deleted)},
		})
	default:
		return false, nil
	}
}

func renderSecretListMarkdown(writer io.Writer, items []app.SecretItem) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No secrets found._\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			markdownCodeTableCell(item.Key),
			escapeMarkdownTableProse(secretCreator(item.CreatedBy)),
			escapeMarkdownTableProse(shortDate(item.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Key", "Added By", "Created"}, rows)
}

func renderAuthLogoutMarkdown(writer io.Writer, result *app.AuthLogoutResult) error {
	if result.WasLoggedIn {
		_, err := io.WriteString(writer, "Logged out.\n")
		return err
	}
	_, err := io.WriteString(writer, "Not logged in.\n")
	return err
}

func renderCreatedRecordMarkdown(writer io.Writer, result *app.CreatedRecordResult) error {
	fields := []detailField{{"Rkey", markdownCode(result.Rkey)}}
	if result.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, detailField{"CID", markdownCode(result.CID)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderReactionCreateMarkdown(writer io.Writer, result *app.ReactionCreateResult) error {
	fields := []detailField{
		{"Reaction", result.Reaction},
		{"Subject", markdownCode(result.Subject)},
		{"Rkey", markdownCode(result.Rkey)},
	}
	if result.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, detailField{"CID", markdownCode(result.CID)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderReactionDeleteMarkdown(writer io.Writer, result *app.ReactionDeleteResult) error {
	fields := []detailField{{"Deleted", markdownCode(result.Rkey)}}
	if result.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(result.URI)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderStateResultMarkdown(writer io.Writer, result *app.StateResult) error {
	fields := []detailField{
		{"Rkey", markdownCode(result.Rkey)},
		{"State", escapeMarkdownInline(result.State)},
	}
	if result.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(result.URI)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderAssignResultMarkdown(writer io.Writer, result *app.AssignResult) error {
	assignees := "none"
	if names := assigneeNames(result.Assignees); names != "" {
		assignees = escapeMarkdownInline(names)
	}
	fields := []detailField{
		{"Rkey", markdownCode(result.Rkey)},
		{"Assignees", assignees},
	}
	if result.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, detailField{"CID", markdownCode(result.CID)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderRepoEditMarkdown(writer io.Writer, result *app.RepoEditResult) error {
	fields := []detailField{{"URI", markdownCode(result.URI)}}
	if result.Description != "" {
		fields = append(fields, detailField{"Description", escapeMarkdownInline(result.Description)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderRepoDefaultRemoteMarkdown(writer io.Writer, result *app.RepoDefaultRemoteResult) error {
	switch result.Action {
	case app.DefaultRemoteActionSet:
		fields := []detailField{{"Remote", markdownCode(result.Remote)}}
		if result.Target != "" {
			fields = append(fields, detailField{"Repository", escapeMarkdownInline(result.Target)})
		}
		if result.Host != "" {
			fields = append(fields, detailField{"Host", markdownCode(result.Host)})
		}
		if result.URL != "" {
			fields = append(fields, detailField{"URL", markdownCode(result.URL)})
		}
		if len(result.Cleared) > 0 {
			fields = append(fields, detailField{"Cleared", joinMarkdownCodeList(result.Cleared)})
		}
		return renderMarkdownFields(writer, "", fields)
	case app.DefaultRemoteActionUnset:
		if len(result.Cleared) == 0 {
			_, err := io.WriteString(writer, "No preferred Git remote was set.\n")
			return err
		}
		return renderMarkdownFields(writer, "", []detailField{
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

func renderPipelineCancelMarkdown(writer io.Writer, result *app.PipelineCancelResult) error {
	fields := []detailField{
		{"Pipeline", markdownCode(result.Pipeline)},
		{"Cancellation Requested", strconv.FormatBool(result.CancellationRequested)},
	}
	if len(result.Workflows) > 0 {
		fields = append(fields, detailField{"Workflows", joinMarkdownCodeList(result.Workflows)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderPipelineTriggerMarkdown(writer io.Writer, result *app.PipelineTriggerResult) error {
	fields := []detailField{{"Commit", markdownCode(result.Commit)}}
	if result.Ref != "" {
		fields = append(fields, detailField{"Ref", markdownCode(result.Ref)})
	}
	if result.Pipeline != "" {
		fields = append(fields, detailField{"Pipeline", markdownCode(result.Pipeline)})
	}
	if len(result.Pipelines) > 0 {
		fields = append(fields, detailField{"Pipelines", joinMarkdownCodeList(result.Pipelines)})
	}
	if len(result.Workflows) > 0 {
		fields = append(fields, detailField{"Workflows", joinMarkdownCodeList(result.Workflows)})
	}
	if len(result.Inputs) > 0 {
		pairs := make([]string, 0, len(result.Inputs))
		for _, input := range result.Inputs {
			pairs = append(pairs, input.Key+"="+input.Value)
		}
		fields = append(fields, detailField{"Inputs", joinMarkdownCodeList(pairs)})
	}
	if result.Message != "" {
		fields = append(fields, detailField{"Message", escapeMarkdownInline(result.Message)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderPipelineRetryMarkdown(writer io.Writer, result *app.PipelineRetryResult) error {
	fields := []detailField{
		{"Pipeline", markdownCode(result.Pipeline)},
		{"Original Pipeline", markdownCode(result.OriginalPipeline)},
	}
	if len(result.Workflows) > 0 {
		fields = append(fields, detailField{"Workflows", joinMarkdownCodeList(result.Workflows)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderPipelineStatusesMarkdown(writer io.Writer, result *app.PipelineStatusesResult) error {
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
			summary = escapeMarkdownTableProse(pipelineStatusSummaryWithTheme(uiTheme{}, item.Pipeline.Workflows))
			created = escapeMarkdownTableProse(shortDate(item.Pipeline.CreatedAt))
		}
		rows = append(rows, []string{
			markdownCodeTableCell(shortCommit(item.Commit)),
			pipelineID,
			escapeMarkdownTableProse(item.State),
			summary,
			created,
		})
	}
	return renderMarkdownRawTable(writer, []string{"Commit", "Pipeline", "State", "Status", "Created"}, rows)
}

func renderSpindleInfoMarkdown(writer io.Writer, info *app.SpindleInfoResult) error {
	fields := []detailField{{"Host", markdownCode(info.Host)}}
	if info.DID != "" {
		fields = append(fields, detailField{"DID", markdownCode(info.DID)})
	}
	if info.Version != "" {
		fields = append(fields, detailField{"Version", escapeMarkdownInline(info.Version)})
	}
	if len(info.Capabilities) > 0 {
		fields = append(fields, detailField{"Capabilities", joinMarkdownCodeList(info.Capabilities)})
	}
	if info.ContactEmail != "" {
		fields = append(fields, detailField{"Contact", escapeMarkdownInline(info.ContactEmail)})
	}
	if info.PrivacyPolicy != "" {
		fields = append(fields, detailField{"Privacy Policy", escapeMarkdownInline(info.PrivacyPolicy)})
	}
	if info.TermsOfService != "" {
		fields = append(fields, detailField{"Terms of Service", escapeMarkdownInline(info.TermsOfService)})
	}
	healthValue := "unhealthy"
	if info.Healthy {
		healthValue = fmt.Sprintf("ok (HTTP %d, %dms)", info.HealthStatus, info.HealthLatencyMs)
	} else if info.HealthError != "" {
		healthValue = "unhealthy (" + escapeMarkdownInline(info.HealthError) + ")"
	}
	fields = append(fields, detailField{"Health", healthValue})
	return renderMarkdownFields(writer, "Spindle", fields)
}

func renderRepoCreateMarkdown(writer io.Writer, repo *app.RepoCreateResult) error {
	fields := []detailField{
		{"Repository", escapeMarkdownInline(repo.Handle + "/" + repo.Name)},
		{"Knot", markdownCode(repo.Knot)},
	}
	if repo.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(repo.URI)})
	}
	if repo.RepoDID != "" {
		fields = append(fields, detailField{"Repo DID", markdownCode(repo.RepoDID)})
	}
	if repo.Private {
		fields = append(fields, detailField{"Visibility", "private"})
	}
	if repo.DefaultBranch != "" {
		fields = append(fields, detailField{"Default Branch", markdownCode(repo.DefaultBranch)})
	}
	if !repo.Declared && repo.RepoDID != "" {
		fields = append(fields, detailField{"Declared", "false"})
		if repo.Private {
			fields = append(fields, detailField{"Note", fmt.Sprintf("Could not confirm setup for private repository %s/%s; check repository DID %s before retrying.", escapeMarkdownInline(repo.Handle), escapeMarkdownInline(repo.Name), markdownCode(repo.RepoDID))})
		} else {
			fields = append(fields, detailField{"Note", fmt.Sprintf("Repository %s has no confirmed owner declaration; inspect it before retrying.", markdownCode(repo.RepoDID))})
		}
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderRepoForkMarkdown(writer io.Writer, fork *app.RepoForkResult) error {
	fields := []detailField{
		{"Repository", escapeMarkdownInline(fork.Handle + "/" + fork.Name)},
		{"Knot", markdownCode(fork.Knot)},
	}
	if fork.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(fork.URI)})
	}
	if fork.RepoDID != "" {
		fields = append(fields, detailField{"Repo DID", markdownCode(fork.RepoDID)})
	}
	if fork.Private {
		fields = append(fields, detailField{"Visibility", "private"})
	}
	if fork.ImportStatus != "" {
		fields = append(fields, detailField{"Import Status", escapeMarkdownInline(fork.ImportStatus)})
	}
	if !fork.Declared && fork.RepoDID != "" {
		fields = append(fields, detailField{"Declared", "false"})
		if fork.Private {
			fields = append(fields, detailField{"Note", fmt.Sprintf("Could not confirm setup for private repository %s/%s; check repository DID %s before retrying.", escapeMarkdownInline(fork.Handle), escapeMarkdownInline(fork.Name), markdownCode(fork.RepoDID))})
		} else {
			fields = append(fields, detailField{"Note", fmt.Sprintf("Repository %s has no confirmed owner declaration; inspect it before retrying.", markdownCode(fork.RepoDID))})
		}
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderPRCreateMarkdown(writer io.Writer, created *app.PRCreateResult) error {
	fields := []detailField{
		{"Title", escapeMarkdownInline(created.Title)},
		{"URI", markdownCode(created.URI)},
		{"Patch Status", escapeMarkdownInline(created.PatchStatus)},
	}
	if created.Base != "" || created.Head != "" {
		fields = append(fields, detailField{"Commits", markdownCode(created.Base) + " .. " + markdownCode(created.Head)})
	}
	switch created.PatchStatus {
	case app.PatchRejected:
		fields = append(fields, detailField{"Note", fmt.Sprintf("Created ticket %s, but its patch was rejected; remove or reuse the ticket before retrying.", markdownCode(created.URI))})
	case app.PatchUnknown:
		fields = append(fields, detailField{"Note", fmt.Sprintf("Created ticket %s, but could not confirm whether its patch was saved; inspect it before retrying.", markdownCode(created.URI))})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderUpdatedRecordMarkdown(writer io.Writer, result app.UpdatedRecordResult) error {
	fields := []detailField{{"Rkey", markdownCode(result.Rkey)}}
	if result.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, detailField{"CID", markdownCode(result.CID)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderPRUpdateMarkdown(writer io.Writer, result app.PRUpdateResult) error {
	fields := []detailField{
		{"Rkey", markdownCode(result.Rkey)},
		{"Version", strconv.Itoa(result.Version)},
	}
	if result.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, detailField{"CID", markdownCode(result.CID)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderItemListMarkdown(writer io.Writer, items []app.Item, columns []listColumn, emptyMessage string) error {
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

func (column listColumn) markdownHeader() string {
	switch column {
	case columnRkey:
		return "Rkey"
	case columnState:
		return "State"
	case columnTitle:
		return "Title"
	case columnAuthor:
		return "Author"
	case columnAssignees:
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

func (column listColumn) markdownTableCell(item app.Item) string {
	switch column {
	case columnRkey:
		return markdownCodeTableCell(item.Rkey)
	case columnLabels:
		return markdownLabelTableCell(item.Labels)
	case columnBranch:
		return markdownBranchTableCell(item.SourceBranch, item.TargetBranch)
	case columnState, columnTitle, columnAuthor, columnAssignees, columnUpdated, columnCreated, columnComments:
		return escapeMarkdownTableProse(column.plainValue(item))
	default:
		return escapeMarkdownTableProse(column.plainValue(item))
	}
}

func markdownBranchInline(sourceBranch, targetBranch string) string {
	switch {
	case sourceBranch != "" && targetBranch != "":
		return markdownCode(sourceBranch) + " -> " + markdownCode(targetBranch)
	case sourceBranch != "":
		return markdownCode(sourceBranch)
	case targetBranch != "":
		return markdownCode(targetBranch)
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

func renderTicketViewMarkdown(writer io.Writer, view *app.ViewResult) error {
	var out strings.Builder
	title := strings.TrimSpace(escapeMarkdownInline(view.Title))
	switch {
	case title != "" && view.Rkey != "":
		fmt.Fprintf(&out, "# %s (%s)\n\n", title, markdownCode("#"+view.Rkey))
	case title != "":
		fmt.Fprintf(&out, "# %s\n\n", title)
	case view.Rkey != "":
		fmt.Fprintf(&out, "# %s\n\n", markdownCode("#"+view.Rkey))
	}

	fields := []detailField{
		{"Status", escapeMarkdownInline(view.State)},
		{"Author", escapeMarkdownInline(view.Author.Handle)},
		{"Created", escapeMarkdownInline(localTimestamp(view.CreatedAt))},
	}
	if branch := markdownBranchInline(view.SourceBranch, view.TargetBranch); branch != "" {
		fields = append(fields, detailField{"Branch", branch})
	}
	if view.RoundCount > 0 || view.Head != "" {
		round := strconv.Itoa(view.RoundCount)
		if view.Head != "" {
			round += fmt.Sprintf(" (head %s)", markdownCode(shortCommit(view.Head)))
		}
		fields = append(fields, detailField{"Round", round})
	}
	if assignees := assigneeNames(view.Assignees); assignees != "" {
		fields = append(fields, detailField{"Assignees", escapeMarkdownInline(assignees)})
	}
	if len(view.Labels) > 0 {
		fields = append(fields, detailField{"Labels", markdownLabelList(view.Labels)})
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

func renderCommentViewMarkdown(writer io.Writer, view *app.CommentViewResult) error {
	var out strings.Builder
	fmt.Fprintf(&out, "# Comment (%s)\n\n", markdownCode("#"+view.Rkey))
	fields := []detailField{
		{"Author", escapeMarkdownInline(view.Author.Handle)},
		{"Created", escapeMarkdownInline(localTimestamp(view.CreatedAt))},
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
		fields = append(fields, detailField{subjectLabel, markdownCode("#"+view.SubjectRkey) + " " + escapeMarkdownInline(view.SubjectTitle)})
	case view.SubjectRkey != "":
		fields = append(fields, detailField{subjectLabel, markdownCode("#" + view.SubjectRkey)})
	case view.SubjectURI != "":
		fields = append(fields, detailField{subjectLabel, markdownCode(view.SubjectURI)})
	}
	if view.ReplyTo != "" {
		fields = append(fields, detailField{"Reply To", markdownCode(shortRecordKey(view.ReplyTo))})
	}
	if view.Commit != "" {
		fields = append(fields, detailField{"Commit", markdownCode(shortCommit(view.Commit))})
	}
	if view.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(view.URI)})
	}
	if view.CID != "" {
		fields = append(fields, detailField{"CID", markdownCode(view.CID)})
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

func appendTicketRoundsMarkdown(out *strings.Builder, rounds []app.PatchRound) error {
	if len(rounds) <= 1 {
		return nil
	}
	out.WriteString("\n## Rounds\n\n")
	rows := make([][]string, 0, len(rounds))
	for i, round := range rounds {
		rows = append(rows, []string{
			strconv.Itoa(i + 1),
			markdownCodeTableCell(shortCommit(round.Base)),
			markdownCodeTableCell(shortCommit(round.Head)),
			markdownCodeTableCell(round.SourceBranch),
			escapeMarkdownTableProse(shortDate(round.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(out, []string{"Round", "Base", "Head", "Branch", "Created"}, rows)
}

func appendTicketChecksMarkdown(out *strings.Builder, pipelines []app.Pipeline) error {
	if pipelines == nil {
		return nil
	}
	out.WriteString("\n## Checks\n\n")
	return renderPipelineListMarkdown(out, pipelines)
}

func appendTicketCommentsMarkdown(out *strings.Builder, comments []app.Comment) {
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
		fmt.Fprintf(out, "### %s (%s, %s)\n\n", escapeMarkdownInline(comment.Author.Handle), escapeMarkdownInline(localTimestamp(comment.CreatedAt)), markdownCode(comment.Rkey))
		if comment.ReplyTo != "" {
			fmt.Fprintf(out, "> Replying to %s\n\n", markdownCode(shortRecordKey(comment.ReplyTo)))
		}
		if comment.Commit != nil && comment.Commit.OID != "" {
			fmt.Fprintf(out, "> Pinned to commit %s\n\n", markdownCode(shortCommit(comment.Commit.OID)))
		}
		out.WriteString(comment.Body)
		if !strings.HasSuffix(comment.Body, "\n") {
			out.WriteByte('\n')
		}
	}
}

func renderRepoListMarkdown(writer io.Writer, items []app.RepoItem, includeStars bool) error {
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
		last := shortDate(repo.CreatedAt)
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

func renderRepoViewMarkdown(writer io.Writer, item *app.RepoItem, readme string) error {
	var out strings.Builder
	heading := escapeMarkdownInline(item.Name)
	if item.Author != "" {
		heading = fmt.Sprintf("%s (%s)", heading, markdownCode(item.Author))
	}
	fmt.Fprintf(&out, "# %s\n\n", heading)
	if item.Description != "" {
		fmt.Fprintf(&out, "%s\n\n", escapeMarkdownInline(item.Description))
	}

	fields := []detailField{
		{"Knot", markdownCode(item.Knot)},
		{"URI", markdownCode(item.URI)},
		{"Created", escapeMarkdownInline(localTimestamp(item.CreatedAt))},
	}
	if item.Private {
		fields = append(fields, detailField{"Visibility", "private"})
	}
	if item.Website != "" {
		fields = append(fields, detailField{"Website", escapeMarkdownInline(item.Website)})
	}
	if item.Spindle != "" {
		fields = append(fields, detailField{"Spindle", markdownCode(item.Spindle)})
	}
	if item.ContributionPolicy != "" {
		fields = append(fields, detailField{"Contributions", escapeMarkdownInline(item.ContributionPolicy)})
	}
	if len(item.Topics) > 0 {
		fields = append(fields, detailField{"Topics", joinMarkdownCodeList(item.Topics)})
	}
	if source := formatRepoSource(item.Source); source != "" {
		fields = append(fields, detailField{"Source", markdownCode(source)})
	}
	if len(item.Labels) > 0 {
		fields = append(fields, detailField{"Labels", markdownLabelList(item.Labels)})
	}
	if item.RepoDid != "" {
		fields = append(fields, detailField{"Repo DID", markdownCode(item.RepoDid)})
	}
	if item.Pipeline != nil {
		fields = append(fields, detailField{"Pipeline", escapeMarkdownInline(pipelineStatusSummaryWithTheme(uiTheme{}, item.Pipeline.Workflows))})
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

func renderCollaboratorListMarkdown(writer io.Writer, items []app.Collaborator) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No collaborators found._\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		verified := ""
		if item.VerifiedAt != "" {
			verified = shortDate(item.VerifiedAt)
		}
		rows = append(rows, []string{
			escapeMarkdownTableProse(item.Subject.Handle),
			escapeMarkdownTableProse(item.AddedBy.Handle),
			escapeMarkdownTableProse(shortDate(item.EffectiveSince)),
			escapeMarkdownTableProse(verified),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Collaborator", "Added By", "Effective", "Verified"}, rows)
}

func renderCollaboratorChangeMarkdown(writer io.Writer, res *app.CollaboratorChangeResult) error {
	fields := []detailField{
		{"Action", escapeMarkdownInline(res.Action)},
		{"Repository", escapeMarkdownInline(res.Repo)},
		{"Repo DID", markdownCode(res.RepoDID)},
		{"Collaborator", escapeMarkdownInline(res.Subject.Handle)},
		{"Collaborator DID", markdownCode(res.Subject.DID)},
		{"URI", markdownCode(res.URI)},
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderLabelListMarkdown(writer io.Writer, items []app.LabelDefinition) error {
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
			escapeMarkdownTableProse(shortDate(item.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Name", "Key", "Color", "Created"}, rows)
}

func renderLabelMutationMarkdown(writer io.Writer, result *app.LabelMutationResult) error {
	fields := []detailField{
		{"Name", escapeMarkdownInline(result.Name)},
		{"Key", markdownCode(result.Key)},
	}
	if result.Color != "" {
		fields = append(fields, detailField{"Color", markdownCode(result.Color)})
	}
	if result.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(result.URI)})
	}
	if result.CID != "" {
		fields = append(fields, detailField{"CID", markdownCode(result.CID)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderLabelDeleteMarkdown(writer io.Writer, result *app.LabelDeleteResult) error {
	fields := []detailField{{"Deleted", markdownCode(result.Key)}}
	if result.Name != "" {
		fields = append(fields, detailField{"Name", escapeMarkdownInline(result.Name)})
	}
	if result.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(result.URI)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderRepoPermissionsMarkdown(writer io.Writer, perms *app.RepoPermissionsResult) error {
	fields := []detailField{{"Repo DID", markdownCode(perms.RepoDID)}}
	if perms.Viewer != "" {
		fields = append(fields, detailField{"Viewer", markdownCode(perms.Viewer)})
	}
	fields = append(fields,
		detailField{"Role", escapeMarkdownInline(perms.Role)},
		detailField{"Can Push", strconv.FormatBool(perms.CanPush)},
		detailField{"Can Contribute", formatOptionalBool(perms.CanContribute)},
	)
	if perms.ContributionPolicy != "" {
		fields = append(fields, detailField{"Policy", escapeMarkdownInline(perms.ContributionPolicy)})
	}
	return renderMarkdownFields(writer, "Permissions", fields)
}

func renderPipelineListMarkdown(writer io.Writer, pipelines []app.Pipeline) error {
	if len(pipelines) == 0 {
		_, err := io.WriteString(writer, "_No pipelines found._\n")
		return err
	}
	rows := make([][]string, 0, len(pipelines))
	for _, pipeline := range pipelines {
		rows = append(rows, []string{
			markdownCodeTableCell(pipeline.ID),
			markdownCodeTableCell(shortCommit(pipeline.Commit)),
			escapeMarkdownTableProse(pipelineTrigger(pipeline.Trigger)),
			escapeMarkdownTableProse(pipelineStatusSummaryWithTheme(uiTheme{}, pipeline.Workflows)),
			escapeMarkdownTableProse(shortDate(pipeline.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"ID", "Commit", "Trigger", "Status", "Created"}, rows)
}

func renderPipelineViewMarkdown(writer io.Writer, pipeline *app.Pipeline) error {
	var out strings.Builder
	fmt.Fprintf(&out, "# Pipeline %s\n\n", markdownCode(pipeline.ID))
	fields := []detailField{
		{"Commit", markdownCode(pipeline.Commit)},
		{"Trigger", escapeMarkdownInline(pipelineTrigger(pipeline.Trigger))},
		{"Status", escapeMarkdownInline(pipelineStatusSummaryWithTheme(uiTheme{}, pipeline.Workflows))},
		{"Created", escapeMarkdownInline(localTimestamp(pipeline.CreatedAt))},
	}
	if pipeline.SourceRepo != "" {
		fields = append(fields, detailField{"Source Repo", markdownCode(pipeline.SourceRepo)})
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
			escapeMarkdownTableProse(workflowStatusLabel(workflow.Status)),
			escapeMarkdownTableProse(localTimestamp(workflow.StartedAt)),
			escapeMarkdownTableProse(localTimestamp(workflow.FinishedAt)),
			escapeMarkdownTableProse(workflow.Error),
		})
	}
	if _, err := io.WriteString(writer, out.String()); err != nil {
		return err
	}
	return renderMarkdownRawTable(writer, []string{"Workflow", "Status", "Started", "Finished", "Error"}, rows)
}

func renderStringListMarkdown(writer io.Writer, items []app.StringItem) error {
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
			escapeMarkdownTableProse(shortDate(item.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Rkey", "Filename", "Description", "Created"}, rows)
}

func renderStringViewMarkdown(writer io.Writer, view *app.StringViewResult) error {
	var out strings.Builder
	heading := markdownCode(view.Filename)
	if view.Rkey != "" {
		heading += " (" + markdownCode(view.Rkey) + ")"
	}
	fmt.Fprintf(&out, "# %s\n\n", heading)
	if view.Description != "" {
		fmt.Fprintf(&out, "%s\n\n", escapeMarkdownInline(view.Description))
	}
	writeMarkdownBulletFields(&out, []detailField{
		{"Author", escapeMarkdownInline(view.Author.Handle)},
		{"Created", escapeMarkdownInline(localTimestamp(view.CreatedAt))},
	})
	out.WriteByte('\n')
	out.WriteString(markdownCodeBlock(markdownFenceLang(view.Filename), view.Contents))
	_, err := io.WriteString(writer, out.String())
	return err
}

func renderSSHKeyListMarkdown(writer io.Writer, items []app.SSHKeyItem) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No SSH keys found._\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, key := range items {
		rows = append(rows, []string{
			escapeMarkdownTableProse(key.Name),
			markdownCodeTableCell(key.Key),
			escapeMarkdownTableProse(shortDate(key.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Name", "Key", "Added"}, rows)
}

func renderArtifactListMarkdown(writer io.Writer, items []app.Artifact, emptyMessage string) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_"+emptyMessage+"_\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			markdownCodeTableCell(item.Rkey),
			escapeMarkdownTableProse(item.Name),
			escapeMarkdownTableProse(artifactTagDisplay(item.Tags)),
			markdownCodeTableCell(shortCommit(item.Commit)),
			escapeMarkdownTableProse(formatByteSize(item.Size)),
			escapeMarkdownTableProse(artifactAuthorDisplay(item.Author)),
			escapeMarkdownTableProse(shortDate(item.CreatedAt)),
		})
	}
	return renderMarkdownRawTable(writer, []string{"ID", "Name", "Tag", "Commit", "Size", "Author", "Created"}, rows)
}

func renderArtifactUploadMarkdown(writer io.Writer, result *app.ArtifactUploadResult) error {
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
			escapeMarkdownTableProse(formatByteSize(item.Size)),
			markdownCodeTableCell(item.URI),
		})
	}
	return renderMarkdownRawTable(writer, []string{"ID", "Name", "Tag", "Size", "URI"}, rows)
}

func renderArtifactDeleteMarkdown(writer io.Writer, result *app.ArtifactDeleteResult) error {
	fields := []detailField{{"Deleted", markdownCode(result.Rkey)}}
	if result.Name != "" {
		fields = append(fields, detailField{"Name", escapeMarkdownInline(result.Name)})
	}
	if result.Tag != "" {
		fields = append(fields, detailField{"Tag", markdownCode(result.Tag)})
	}
	if result.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(result.URI)})
	}
	return renderMarkdownFields(writer, "", fields)
}

func renderAuthListMarkdown(writer io.Writer, items []app.AuthAccountResult) error {
	if len(items) == 0 {
		_, err := io.WriteString(writer, "_No accounts._\n")
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			formatAuthAccountActive(item),
			escapeMarkdownTableProse(item.Handle),
			markdownCodeTableCell(item.DID),
			escapeMarkdownTableProse(item.Method),
		})
	}
	return renderMarkdownRawTable(writer, []string{"Active", "Handle", "DID", "Method"}, rows)
}

func renderAuthStatusMarkdown(writer io.Writer, result *app.AuthStatusResult) error {
	if !result.Authenticated {
		return renderMarkdownFields(writer, "Not logged in", []detailField{
			{"Action", markdownCode("tg auth login <handle>")},
		})
	}
	fields := make([]detailField, 0, 6)
	if result.Handle != "" {
		fields = append(fields, detailField{"Account", escapeMarkdownInline(result.Handle)})
	}
	if result.DID != "" {
		fields = append(fields, detailField{"DID", markdownCode(result.DID)})
	}
	if result.Pinned {
		fields = append(fields, detailField{"Pinned", markdownCode("tangled.user")})
	}
	if result.ControllerHandle != "" {
		fields = append(fields, detailField{"Controller", escapeMarkdownInline(result.ControllerHandle)})
	}
	if result.ControllerDID != "" {
		fields = append(fields, detailField{"Controller DID", markdownCode(result.ControllerDID)})
	}
	switch result.Status {
	case app.SessionStatusActive:
		fields = append(fields, detailField{"Session", "Active"})
		return renderMarkdownFields(writer, "Authenticated", fields)
	case app.SessionStatusExpired:
		fields = append(fields, detailField{"Action", markdownCode("tg auth login " + result.Handle)})
		return renderMarkdownFields(writer, "Session expired", fields)
	default:
		fields = append(fields,
			detailField{"Reason", "Network error"},
			detailField{"Retry", markdownCode("tg auth status")},
		)
		return renderMarkdownFields(writer, "Could not verify session", fields)
	}
}

func renderAuthDelegationMarkdown(writer io.Writer, result *app.AuthDelegationResult) error {
	if result.ExitedOrgDID != "" {
		return renderMarkdownFields(writer, "Returned to controller account", []detailField{
			{"Account", escapeMarkdownInline(result.Handle)},
			{"DID", markdownCode(result.DID)},
			{"Exited", markdownCode(result.ExitedOrgDID)},
		})
	}
	fields := []detailField{
		{"Account", escapeMarkdownInline(result.Handle)},
		{"DID", markdownCode(result.DID)},
	}
	if result.ControllerHandle != "" {
		fields = append(fields, detailField{"Controller", escapeMarkdownInline(result.ControllerHandle)})
	}
	if result.ControllerDID != "" {
		fields = append(fields, detailField{"Controller DID", markdownCode(result.ControllerDID)})
	}
	return renderMarkdownFields(writer, "Acting as organization", fields)
}

func renderAuthSetupGitMarkdown(writer io.Writer, result *app.AuthSetupGitResult) error {
	fields := []detailField{
		{"Repository", escapeMarkdownInline(result.Repo)},
		{"Knot", markdownCode(result.Knot)},
	}
	configs := result.CredentialConfigs
	if len(configs) == 0 && result.CredentialConfig != "" {
		configs = []string{result.CredentialConfig}
	}
	for _, cfg := range configs {
		fields = append(fields, detailField{"Config", markdownCode(cfg)})
	}
	usePathConfigs := result.UseHTTPPathConfigs
	if len(usePathConfigs) == 0 && result.UseHTTPPathConfig != "" {
		usePathConfigs = []string{result.UseHTTPPathConfig}
	}
	for _, cfg := range usePathConfigs {
		fields = append(fields, detailField{"HTTP Path", markdownCode(cfg + " = true")})
	}
	fields = append(fields, detailField{"Helper", markdownCode(result.Helper)})
	if result.PinnedDID != "" {
		if result.PinnedHandle != "" {
			fields = append(fields, detailField{"Pinned", escapeMarkdownInline(result.PinnedHandle)})
		}
		fields = append(fields,
			detailField{"Pinned DID", markdownCode(result.PinnedDID)},
			detailField{"Pin Scope", markdownCode("tangled.user")},
		)
	}
	return renderMarkdownFields(writer, "Configured Git HTTPS credentials", fields)
}

func renderAttestationListMarkdown(writer io.Writer, result *app.AttestationListResult) error {
	if len(result.Items) == 0 {
		_, err := io.WriteString(writer, "_No pending attestations._\n")
		return err
	}
	var out strings.Builder
	for _, item := range result.Items {
		fmt.Fprintf(&out, "- %s\n", markdownCode(item.Subject.URI))
	}
	_, err := io.WriteString(writer, out.String())
	return err
}

func renderPullWatchMarkdown(writer io.Writer, result *app.PullWatchResult) error {
	var out strings.Builder
	for _, event := range result.Events {
		fmt.Fprintf(&out, "- %s **%s** (%s)\n", markdownCode(event.ObservedAt), escapeMarkdownInline(event.Type), markdownCode(event.Source))
	}
	if len(result.Events) > 0 {
		out.WriteByte('\n')
	}

	fields := []detailField{{"Cursor", markdownCode(result.Cursor)}}
	if result.StopReason != "" {
		fields = append(fields, detailField{"Stop Reason", escapeMarkdownInline(result.StopReason)})
	}
	if len(result.Coverage) > 0 {
		sources := make([]string, 0, len(result.Coverage))
		for source := range result.Coverage {
			sources = append(sources, source)
		}
		slices.Sort(sources)
		parts := make([]string, 0, len(sources))
		for _, source := range sources {
			parts = append(parts, fmt.Sprintf("%s=%s", markdownCode(source), escapeMarkdownInline(result.Coverage[source])))
		}
		fields = append(fields, detailField{"Coverage", strings.Join(parts, ", ")})
	}
	writeMarkdownBulletFields(&out, fields)

	if len(result.Errors) > 0 {
		out.WriteString("\n## Errors\n\n")
		for _, failure := range result.Errors {
			entry := fmt.Sprintf("%s (%s): %s", markdownCode(failure.Code), markdownCode(failure.Source), escapeMarkdownInline(failure.Message))
			if failure.EventID != "" {
				entry += " (" + markdownCode(failure.EventID) + ")"
			}
			fmt.Fprintf(&out, "- %s\n", entry)
		}
	}
	_, err := io.WriteString(writer, out.String())
	return err
}

func renderMarkdownFields(writer io.Writer, heading string, fields []detailField) error {
	var out strings.Builder
	if heading != "" {
		fmt.Fprintf(&out, "# %s\n\n", heading)
	}
	writeMarkdownBulletFields(&out, fields)
	_, err := io.WriteString(writer, out.String())
	return err
}

func writeMarkdownBulletFields(out *strings.Builder, fields []detailField) {
	for _, field := range fields {
		fmt.Fprintf(out, "- **%s:** %s\n", field.label, field.value)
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

// escapeMarkdownInline neutralizes line breaks and Markdown/HTML metacharacters
// in literal single-line metadata so untrusted values cannot break headings,
// list items, or swallow the rest of a document.
func escapeMarkdownInline(text string) string {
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
	escaped := escapeMarkdownInline(text)
	return strings.ReplaceAll(escaped, "|", `\|`)
}

// markdownCodeTableCell renders text as inline code inside a GFM table cell.
// GFM unescapes \| inside code spans during table parsing without unescaping
// other backslashes, so only | is escaped after wrapping in backticks.
func markdownCodeTableCell(text string) string {
	return strings.ReplaceAll(markdownCode(text), "|", `\|`)
}

func markdownLabelList(labels []app.Label) string {
	parts := make([]string, 0, len(labels))
	for _, label := range labels {
		parts = append(parts, markdownCode(labelDisplayName(label)))
	}
	return strings.Join(parts, ", ")
}

func markdownLabelTableCell(labels []app.Label) string {
	parts := make([]string, 0, len(labels))
	for _, label := range labels {
		parts = append(parts, markdownCodeTableCell(labelDisplayName(label)))
	}
	return strings.Join(parts, ", ")
}

func joinMarkdownCodeList(values []string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, markdownCode(value))
	}
	return strings.Join(parts, ", ")
}

// markdownCode formats text as a CommonMark inline code span using a backtick
// delimiter longer than any backtick run inside text.
func markdownCode(text string) string {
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

// markdownCodeBlock formats text as a CommonMark fenced code block using a
// fence longer than any backtick run in text.
func markdownCodeBlock(lang, content string) string {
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
	case *app.ActorProfileResult:
		return true, renderActorProfileMarkdown(writer, v)
	case *app.ActorActivityResult:
		return true, renderActorActivityMarkdown(writer, v)
	case *app.ActorSearchResult:
		return true, renderActorSearchMarkdown(writer, v)
	case *app.LatestCommitResult:
		return true, renderLatestCommitMarkdown(writer, v)
	default:
		return false, nil
	}
}

func renderActorProfileMarkdown(writer io.Writer, profile *app.ActorProfileResult) error {
	title := profile.Handle
	if title == "" {
		title = profile.DID
	}
	fields := []detailField{
		{"DID", markdownCode(profile.DID)},
	}
	if !profile.HasProfile {
		fields = append(fields, detailField{"Profile", "none"})
		return renderMarkdownFields(writer, escapeMarkdownInline(title), fields)
	}
	if profile.PreferredHandle != "" {
		fields = append(fields, detailField{"Preferred Handle", escapeMarkdownInline(profile.PreferredHandle)})
	}
	if profile.IsOrganization {
		fields = append(fields, detailField{"Type", "organization"})
	}
	if profile.Pronouns != "" {
		fields = append(fields, detailField{"Pronouns", escapeMarkdownInline(profile.Pronouns)})
	}
	if profile.Location != "" {
		fields = append(fields, detailField{"Location", escapeMarkdownInline(profile.Location)})
	}
	if len(profile.Links) > 0 {
		fields = append(fields, detailField{"Links", strings.Join(profile.Links, ", ")})
	}
	if profile.URI != "" {
		fields = append(fields, detailField{"URI", markdownCode(profile.URI)})
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\n", escapeMarkdownInline(title))
	for _, field := range fields {
		if field.value != "" {
			fmt.Fprintf(&out, "- **%s:** %s\n", field.label, field.value)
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

func renderActorActivityMarkdown(writer io.Writer, activity *app.ActorActivityResult) error {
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

func renderActorSearchMarkdown(writer io.Writer, found *app.ActorSearchResult) error {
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

func renderLatestCommitMarkdown(writer io.Writer, commit *app.LatestCommitResult) error {
	return renderMarkdownFields(writer, "Latest commit", []detailField{
		{"DID", markdownCode(commit.DID)},
		{"Host", fmt.Sprintf("%s (%s)", markdownCode(commit.Host), escapeMarkdownInline(commit.HostKind))},
		{"Rev", markdownCode(commit.Rev)},
		{"Time", escapeMarkdownInline(commit.Time)},
		{"CID", markdownCode(commit.CID)},
	})
}

//nolint:forbidigo // type-switched Markdown renderer for knot, identity, and record results
func renderInspectMarkdownValue(writer io.Writer, data any) (bool, error) {
	switch v := data.(type) {
	case *app.KnotInfoResult:
		return true, renderKnotInfoMarkdown(writer, v)
	case *app.KnotMemberListResult:
		return true, renderKnotMembersMarkdown(writer, v)
	case *app.IdentityResult:
		return true, renderIdentityMarkdown(writer, v)
	case *app.RecordResult:
		return true, renderRecordResultMarkdown(writer, v)
	case *app.RecordListResult:
		return true, renderRecordListMarkdown(writer, v)
	case *app.RecordHistoryResult:
		return true, renderRecordHistoryMarkdown(writer, v)
	case *app.GitTreeResult:
		return true, renderGitTreeMarkdown(writer, v)
	case *app.GitBlobResult:
		return true, renderGitBlobMarkdown(writer, v)
	case *app.GitCommitListResult:
		return true, renderGitCommitsMarkdown(writer, v)
	case *app.GitBranchListResult:
		return true, renderGitBranchesMarkdown(writer, v)
	case *app.GitArchiveResult:
		return true, renderGitArchiveMarkdown(writer, v)
	case *app.SkillShowResult:
		_, err := io.WriteString(writer, v.Content)
		return true, err
	case *app.SkillPathResult:
		_, err := io.WriteString(writer, markdownCode(v.Path)+"\n")
		return true, err
	case *app.APIResult:
		return true, renderAPIResultMarkdown(writer, v)
	default:
		return false, nil
	}
}

func renderKnotInfoMarkdown(writer io.Writer, info *app.KnotInfoResult) error {
	healthValue := "unhealthy"
	if info.Healthy {
		healthValue = fmt.Sprintf("ok (HTTP %d, %dms)", info.HealthStatus, info.HealthLatencyMs)
	} else if info.HealthError != "" {
		healthValue = "unhealthy (" + escapeMarkdownInline(info.HealthError) + ")"
	}
	fields := []detailField{{"Host", markdownCode(info.Host)}}
	if info.DID != "" {
		fields = append(fields, detailField{"DID", markdownCode(info.DID)})
	}
	if info.Version != "" {
		fields = append(fields, detailField{"Version", escapeMarkdownInline(info.Version)})
	}
	if len(info.Capabilities) > 0 {
		fields = append(fields, detailField{"Capabilities", strings.Join(info.Capabilities, ", ")})
	}
	fields = append(fields, detailField{"Health", healthValue})
	return renderMarkdownFields(writer, "Knot", fields)
}

func renderKnotMembersMarkdown(writer io.Writer, result *app.KnotMemberListResult) error {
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
		_, err := fmt.Fprintf(writer, "\nNext cursor: %s\n", markdownCode(result.Cursor))
		return err
	}
	return nil
}

func renderIdentityMarkdown(writer io.Writer, ident *app.IdentityResult) error {
	fields := []detailField{
		{"DID", markdownCode(ident.DID)},
		{"Kind", escapeMarkdownInline(ident.Kind)},
	}
	if ident.Handle != "" {
		fields = append(fields, detailField{"Handle", escapeMarkdownInline(ident.Handle)})
	}
	if ident.PDS != "" {
		fields = append(fields, detailField{"PDS", markdownCode(ident.PDS)})
	}
	if ident.Knot != "" {
		fields = append(fields, detailField{"Knot", markdownCode(ident.Knot)})
	}
	if ident.Spindle != "" {
		fields = append(fields, detailField{"Spindle", markdownCode(ident.Spindle)})
	}
	if err := renderMarkdownFields(writer, "Identity", fields); err != nil {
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

func renderRecordResultMarkdown(writer io.Writer, record *app.RecordResult) error {
	fields := []detailField{
		{"URI", markdownCode(record.URI)},
		{"Host", fmt.Sprintf("%s (%s)", markdownCode(record.Host), escapeMarkdownInline(record.HostKind))},
	}
	if record.CID != "" {
		fields = append(fields, detailField{"CID", markdownCode(record.CID)})
	}
	if err := renderMarkdownFields(writer, "Record", fields); err != nil {
		return err
	}
	if len(record.Value) > 0 {
		_, err := io.WriteString(writer, "\n"+markdownCodeBlock("json", string(record.Value)))
		return err
	}
	return nil
}

func renderRecordListMarkdown(writer io.Writer, list *app.RecordListResult) error {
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

func renderRecordHistoryMarkdown(writer io.Writer, history *app.RecordHistoryResult) error {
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
		if _, err := fmt.Fprintf(writer, "\n### Change %s\n\n%s", markdownCode(v.ChangeID), markdownCodeBlock("json", string(v.Value))); err != nil {
			return err
		}
	}
	for _, u := range history.UnreadEditors {
		if _, err := fmt.Fprintf(writer, "\n> warning: could not read attestations for %s: %s\n", markdownCode(u.Editor), escapeMarkdownInline(u.Error)); err != nil {
			return err
		}
	}
	return nil
}

func renderGitTreeMarkdown(writer io.Writer, tree *app.GitTreeResult) error {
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

func renderGitBlobMarkdown(writer io.Writer, blob *app.GitBlobResult) error {
	fields := []detailField{
		{"Path", markdownCode(blob.Path)},
		{"Ref", markdownCode(blob.Ref)},
		{"Size", strconv.Itoa(blob.Size)},
		{"Encoding", escapeMarkdownInline(blob.Encoding)},
	}
	if err := renderMarkdownFields(writer, "Blob", fields); err != nil {
		return err
	}
	_, err := io.WriteString(writer, "\n"+markdownCodeBlock("", blob.Content))
	return err
}

func renderGitCommitsMarkdown(writer io.Writer, list *app.GitCommitListResult) error {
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

func renderGitBranchesMarkdown(writer io.Writer, list *app.GitBranchListResult) error {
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

func renderGitArchiveMarkdown(writer io.Writer, res *app.GitArchiveResult) error {
	return renderMarkdownFields(writer, "Archive", []detailField{
		{"Output", markdownCode(res.Output)},
		{"Format", escapeMarkdownInline(res.Format)},
		{"Ref", markdownCode(res.Ref)},
		{"Prefix", markdownCode(res.Prefix)},
		{"Source", escapeMarkdownInline(res.Source)},
		{"Bytes", strconv.FormatInt(res.Bytes, 10)},
	})
}

func renderAPIResultMarkdown(writer io.Writer, res *app.APIResult) error {
	fields := []detailField{
		{"NSID", markdownCode(res.NSID)},
		{"Method", markdownCode(res.Method)},
		{"Status", strconv.Itoa(res.Status)},
	}
	if res.ContentType != "" {
		fields = append(fields, detailField{"Content Type", markdownCode(sanitizeTerminalText(res.ContentType))})
	}
	if res.Encoding != "" {
		fields = append(fields, detailField{"Encoding", escapeMarkdownInline(res.Encoding)})
	}
	if err := renderMarkdownFields(writer, "XRPC Response", fields); err != nil {
		return err
	}
	if len(res.Data) > 0 {
		body := escapeJSONTerminalControls(formatBoundedJSON(res.Data))
		_, err := io.WriteString(writer, "\n"+markdownCodeBlock("json", body))
		return err
	}
	if res.Body != "" {
		body := escapeTerminalControls([]byte(res.Body))
		_, err := io.WriteString(writer, "\n"+markdownCodeBlock("", body))
		return err
	}
	return nil
}
