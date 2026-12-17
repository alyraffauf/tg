package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/internal/tangledlex"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

func (s *Service) requireNativeDescription(ctx context.Context, repo *tangled.Repo) (*knot.Description, error) {
	description, err := s.describeOriginKnot(ctx, repo)
	if err != nil {
		return nil, err
	}
	if !description.HasCapability(knot.CapabilitySocialWrites) {
		return nil, errors.New("this operation requires a knot with social writes")
	}
	return description, nil
}

func (s *Service) requireNative(ctx context.Context, repo *tangled.Repo) error {
	_, err := s.requireNativeDescription(ctx, repo)
	return err
}

func (s *Service) socialProcedure(ctx context.Context, repo *tangled.Repo, method string, input map[string]any) (*knot.Receipt, []string, error) {
	// Provisioning can edit policy before publishing a declaration. Resolved
	// existing repositories always have a declaration URI and must verify it.
	if repo.DeclarationURI != "" {
		if err := s.verifyRepositoryClaim(ctx, repo); err != nil {
			return nil, nil, err
		}
	}
	if record, ok := input["record"]; ok {
		collection, _ := input["collection"].(string)
		if err := tangledlex.ValidateRecord(collection, record); err != nil {
			return nil, nil, err
		}
	}
	if err := s.requireNative(ctx, repo); err != nil {
		return nil, nil, err
	}
	pds, actor, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return nil, nil, fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, err)
	}
	input["repo"] = repoDID
	var receipt knot.Receipt
	if err = s.knot.New(repo.Value.Knot, token).Procedure(ctx, method, input, &receipt); err != nil {
		return nil, nil, err
	}
	if err = validateSocialReceipt(method, repoDID, input, receipt); err != nil {
		return nil, nil, err
	}
	warnings := s.finishWrite(ctx, pds, actor, repo, receipt)
	return &receipt, warnings, nil
}

func validateSocialReceipt(method, repoDID string, input map[string]any, receipt knot.Receipt) error {
	if receipt.URI == "" || receipt.CID == "" {
		return fmt.Errorf("knot accepted %s but omitted its record receipt; inspect the repository before retrying", method)
	}
	uri, err := syntax.ParseATURI(receipt.URI)
	collection, _ := input["collection"].(string)
	if method == "org.tangled.review.submitPatch" {
		collection = "org.tangled.review.patch"
	}
	if err != nil || uri.Authority().String() != repoDID || uri.Collection().String() != collection {
		return fmt.Errorf("knot accepted %s but returned an inconsistent receipt; inspect before retrying", method)
	}
	if key, ok := input["rkey"].(string); ok && uri.RecordKey().String() != key {
		return fmt.Errorf("knot accepted %s but returned a different record key; inspect before retrying", method)
	}
	if _, err = syntax.ParseCID(receipt.CID); err != nil {
		return fmt.Errorf("knot accepted %s but returned an invalid CID; inspect before retrying", method)
	}
	return nil
}

const maxChangeLookupPages = 20

func (s *Service) finishWrite(ctx context.Context, pds pdsClient, actor string, repo *tangled.Repo, receipt knot.Receipt) []string {
	// The mutation has succeeded. Bound follow-up work so callers receive its
	// receipt even when the PDS or indexer is unavailable.
	ctx, cancel := context.WithTimeout(ctx, s.requestTimeout())
	defer cancel()
	if receipt.Change == "" && repo != nil && repo.Value.Knot != "" {
		if changeID := s.lookupReceiptChange(ctx, repo, actor, receipt); changeID != "" {
			receipt.Change = changeID
		}
	}
	var warnings []string
	if err := s.queueAttestation(ctx, pds, actor, receipt, repo.IsPrivate()); err != nil {
		warnings = append(warnings, fmt.Sprintf("saved %s (%s), but attestation is pending: %v", receipt.URI, receipt.CID, err))
	}
	if err := s.appview.AwaitRecord(ctx, receipt.URI, receipt.CID); err != nil {
		warnings = append(warnings, fmt.Sprintf("saved %s, but Bobbin has not confirmed indexing: %v", receipt.URI, err))
	}
	return warnings
}

// lookupReceiptChange queries org.tangled.repo.listRecordVersions as a
// best-effort fallback when an older knot omits x-tngl-change from its write
// receipt. ListRecordVersions returns newest-first, so the first matching CID
// attributable to actor wins.
func (s *Service) lookupReceiptChange(ctx context.Context, repo *tangled.Repo, actor string, receipt knot.Receipt) string {
	reader, err := s.knotReaderForHost(ctx, repo.Value.Knot, stringValue(repo.Value.RepoDid), repo.IsPrivate(), "org.tangled.repo.listRecordVersions")
	if err != nil {
		return ""
	}
	seenCursors := make(map[string]bool)
	cursor := ""
	for range maxChangeLookupPages {
		page, pageErr := reader.ListRecordVersions(ctx, receipt.URI, cursor)
		if pageErr != nil || page == nil {
			return ""
		}
		if changeID := matchReceiptVersion(page.Versions, actor, receipt.CID); changeID != "" {
			return changeID
		}
		if page.Cursor == "" || len(page.Versions) == 0 || seenCursors[page.Cursor] {
			return ""
		}
		seenCursors[page.Cursor] = true
		cursor = page.Cursor
	}
	return ""
}

func matchReceiptVersion(versions []knot.RecordVersion, actor, targetCID string) string {
	for _, version := range versions {
		if version.CID != targetCID || version.ChangeID == "" {
			continue
		}
		if version.Editor == "" || actor == "" || version.Editor == actor {
			return version.ChangeID
		}
	}
	return ""
}

type ticketEditInput struct {
	ExpectedCID string
	Target      Target
	Rkey        string
	Title       *string
	Body        *string
	ImageDir    string
	Attachments []string
	State       string
	Labels      LabelEditInput
	Pull        bool
}

func (input ticketEditInput) hasFieldEdits() bool {
	return input.Title != nil || input.Body != nil || len(input.Attachments) > 0 || input.State != ""
}

func (s *Service) editTicket(ctx context.Context, input ticketEditInput) (*UpdatedRecordResult, error) {
	if !input.hasFieldEdits() && input.Labels.isEmpty() {
		return nil, errors.New("nothing to edit")
	}
	if err := checkLabelEditConflicts(input.Labels); err != nil {
		return nil, err
	}
	repo, err := s.resolveNativeSocialRepo(ctx, input.Target)
	if err != nil {
		return nil, err
	}
	record, swapCID, err := s.loadTicketRecordForMutation(ctx, repo, input.Rkey, input.ExpectedCID, input.Pull)
	if err != nil {
		return nil, err
	}
	if err = applyTicketFieldEdits(record, input); err != nil {
		return nil, err
	}
	labelWarnings, unchanged, err := s.applyOptionalTicketLabels(ctx, stringValue(repo.Value.RepoDid), record, input)
	if err != nil {
		return nil, err
	}
	if unchanged {
		uri := "at://" + stringValue(repo.Value.RepoDid) + "/" + tangled.IssueCollection + "/" + input.Rkey
		return &UpdatedRecordResult{Rkey: input.Rkey, URI: uri, CID: swapCID, Warnings: labelWarnings}, nil
	}
	if err = s.applyTicketBodyEdit(ctx, repo, record, input); err != nil {
		return nil, err
	}
	normalizeTicketLabelTokens(record)
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.putRecord", map[string]any{"collection": tangled.IssueCollection, "rkey": input.Rkey, "swapRecord": swapCID, "record": record})
	if err != nil {
		return nil, err
	}
	return &UpdatedRecordResult{Rkey: input.Rkey, URI: receipt.URI, CID: receipt.CID, Warnings: append(labelWarnings, warnings...)}, nil
}

func (s *Service) resolveNativeSocialRepo(ctx context.Context, target Target) (*tangled.Repo, error) {
	repo, err := s.resolveRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	native, err := s.nativeSocial(ctx, repo)
	if err != nil {
		return nil, err
	}
	if !native {
		return nil, errors.New("this operation requires a knot with social writes; legacy PDS ingestion is not verified")
	}
	return repo, nil
}

func (s *Service) applyOptionalTicketLabels(ctx context.Context, repoDID string, record map[string]any, input ticketEditInput) ([]string, bool, error) {
	if input.Labels.isEmpty() {
		return nil, false, nil
	}
	labelsChanged, warnings, err := s.editTicketLabels(ctx, repoDID, record, input.Labels)
	if err != nil {
		return nil, false, err
	}
	return warnings, !labelsChanged && !input.hasFieldEdits(), nil
}

func (s *Service) loadTicketRecordForMutation(ctx context.Context, repo *tangled.Repo, rkey, expectedCID string, pull bool) (map[string]any, string, error) {
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, "", err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	found, err := reader.GetRecord(ctx, repoDID, tangled.IssueCollection, rkey)
	if err != nil {
		return nil, "", err
	}
	expectedURI := "at://" + repoDID + "/" + tangled.IssueCollection + "/" + rkey
	if found.URI != expectedURI {
		return nil, "", errors.New("knot returned a missing or mismatched ticket URI")
	}
	if found.CID == nil {
		return nil, "", errors.New("knot response omitted record CID")
	}
	swapCID := found.CID.String()
	if expectedCID != "" && swapCID != expectedCID {
		return nil, "", errors.New("ticket changed since the expected CID; read it before retrying")
	}
	data, err := json.Marshal(found.Value)
	if err != nil {
		return nil, "", err
	}
	var record map[string]any
	if err = json.Unmarshal(data, &record); err != nil {
		return nil, "", err
	}
	if record["$type"] != tangled.IssueCollection {
		return nil, "", errors.New("record is not a ticket")
	}
	var isPull bool
	if rawBranch, ok := record["targetBranch"]; ok && rawBranch != nil {
		branch, ok := rawBranch.(string)
		if !ok {
			return nil, "", errors.New("ticket has invalid targetBranch field")
		}
		isPull = branch != ""
	}
	if isPull != pull {
		return nil, "", errors.New("ticket is not the requested resource kind")
	}
	return record, swapCID, nil
}

func applyTicketFieldEdits(record map[string]any, input ticketEditInput) error {
	if input.Pull && input.State != "" {
		currentState, _ := record["state"].(string)
		if err := checkPullTransition(currentState, input.State); err != nil {
			return err
		}
	}
	if legacyTitle, ok := record["title"].(string); ok {
		record["title"] = tangled.Markdown{Type: "org.tangled.markup.markdown#inline", Text: legacyTitle}
	}
	if input.Title != nil {
		if strings.TrimSpace(*input.Title) == "" {
			return errors.New("title must not be empty")
		}
		record["title"] = tangled.Markdown{Type: "org.tangled.markup.markdown#inline", Text: *input.Title}
	}
	if input.State != "" {
		record["state"] = input.State
	}
	return nil
}

func (s *Service) applyTicketBodyEdit(ctx context.Context, repo *tangled.Repo, record map[string]any, input ticketEditInput) error {
	if input.Body == nil && len(input.Attachments) == 0 {
		return nil
	}
	oldBody, _ := record["body"].(map[string]any)
	baseText := ""
	autoImages := false
	if input.Body != nil {
		baseText = *input.Body
		autoImages = true
	} else if oldBody != nil {
		baseText, _ = oldBody["text"].(string)
	}
	if strings.TrimSpace(baseText) == "" && len(input.Attachments) == 0 {
		delete(record, "body")
		return nil
	}
	processed, err := s.uploadMarkdownMedia(ctx, repo, &tangled.Markdown{
		Type: "org.tangled.markup.markdown",
		Text: baseText,
	}, markdownMediaOptions{
		ImageDir:    input.ImageDir,
		Attachments: input.Attachments,
		AutoImages:  autoImages,
	})
	if err != nil {
		return err
	}
	updatedBody := map[string]any{}
	if isMarkdownBodyMap(oldBody) {
		maps.Copy(updatedBody, oldBody)
	}
	updatedBody["$type"] = "org.tangled.markup.markdown"
	updatedBody["text"] = processed.Text
	if blobs := mergeMarkdownBlobs(oldBody, processed.Text, processed.Blobs); len(blobs) > 0 {
		updatedBody["blobs"] = blobs
	} else {
		delete(updatedBody, "blobs")
	}
	record["body"] = updatedBody
	return nil
}

// editTicketLabels resolves label names against the repository's definitions
// and rewrites the record's tangledLabels. Applied labels without a
// definition are dropped and reported so the knot accepts the updated record.
func (s *Service) editTicketLabels(ctx context.Context, repoDID string, record map[string]any, input LabelEditInput) (bool, []string, error) {
	catalog, err := s.loadCompleteLabelCatalog(ctx, repoDID)
	if err != nil {
		return false, nil, fmt.Errorf("read label definitions: %w", err)
	}
	edit, err := catalog.resolveLabelEdit(input)
	if err != nil {
		return false, nil, err
	}
	var warnings []string
	var unresolvedKeys []string
	for _, key := range recordLabelKeys(record) {
		if _, found := catalog.byKey[key]; !found {
			unresolvedKeys = append(unresolvedKeys, key)
		}
	}
	if len(unresolvedKeys) > 0 {
		warnings = append(warnings, "dropped "+unresolvedLabelMessage(unresolvedKeys))
		edit.remove = append(edit.remove, unresolvedKeys...)
	}
	return applyLabelKeyEdit(record, edit), warnings, nil
}

func ticketRecord(title, body, target string) tangled.Ticket {
	record := tangled.Ticket{Type: tangled.IssueCollection, Title: tangled.Markdown{Type: "org.tangled.markup.markdown#inline", Text: title}, State: "open", TargetBranch: target, CreatedAt: nowString()}
	if strings.TrimSpace(body) != "" {
		record.Body = &tangled.Markdown{Type: "org.tangled.markup.markdown", Text: body}
	}
	return record
}

type ticketDeleteInput struct {
	ExpectedCID string
	Target      Target
	Rkey        string
	Pull        bool
	Force       bool
}

const deleteAwaitTimeout = 5 * time.Second

func (s *Service) deleteTicket(ctx context.Context, input ticketDeleteInput) (*TicketDeleteResult, error) {
	if _, err := syntax.ParseRecordKey(input.Rkey); err != nil {
		return nil, fmt.Errorf("invalid record key %q: %w", input.Rkey, err)
	}
	repo, err := s.resolveNativeSocialRepo(ctx, input.Target)
	if err != nil {
		return nil, err
	}
	if repo.DeclarationURI != "" {
		if err = s.verifyRepositoryClaim(ctx, repo); err != nil {
			return nil, err
		}
	}
	record, swapCID, err := s.loadTicketRecordForMutation(ctx, repo, input.Rkey, input.ExpectedCID, input.Pull)
	if err != nil {
		return nil, err
	}
	if input.Pull && !input.Force {
		if state, _ := record["state"].(string); state == pullStateCompleted {
			return nil, errPullDeleteMerged
		}
	}
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	method := "com.atproto.repo.deleteRecord"
	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return nil, fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, err)
	}
	deleteInput := map[string]any{
		"repo":       repoDID,
		"collection": tangled.IssueCollection,
		"rkey":       input.Rkey,
		"swapRecord": swapCID,
	}
	if err = s.knot.New(repo.Value.Knot, token).Procedure(ctx, method, deleteInput, nil); err != nil {
		return nil, explainTicketDeleteError(err, input.Pull)
	}
	uri := "at://" + repoDID + "/" + tangled.IssueCollection + "/" + input.Rkey
	warnings := s.awaitDelete(ctx, repo, uri)
	return &TicketDeleteResult{Rkey: input.Rkey, URI: uri, Warnings: warnings}, nil
}

func explainTicketDeleteError(err error, pull bool) error {
	if apiErr, ok := errors.AsType[*atclient.APIError](err); ok && apiErr.StatusCode == http.StatusForbidden {
		kind := "an issue"
		if pull {
			kind = "a pull request"
		}
		return fmt.Errorf("only a repository owner or collaborator can delete %s: %w", kind, err)
	}
	if pull && !isDefiniteRejection(err) {
		return fmt.Errorf("pull request deletion was not confirmed: %w; inspect the pull request before retrying", err)
	}
	return err
}

func (s *Service) awaitDelete(ctx context.Context, repo *tangled.Repo, uri string) []string {
	if s.appview == nil || s.readVia == "knot" || (repo != nil && repo.IsPrivate()) {
		return nil
	}
	// The deletion has succeeded. Bound follow-up indexing wait tightly so
	// callers (including MCP with its 30s command timeout) still receive the
	// confirmed deletion and warning when Bobbin is slow or unavailable.
	timeout := min(s.requestTimeout(), deleteAwaitTimeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := s.appview.AwaitRecord(ctx, uri, ""); err != nil {
		return []string{fmt.Sprintf("deleted %s, but Bobbin has not confirmed indexing: %v", uri, err)}
	}
	return nil
}

func (s *Service) eraseSocial(ctx context.Context, repo *tangled.Repo, receipt knot.Receipt) error {
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return err
	}
	method := "com.atproto.repo.deleteRecord"
	token, err := pds.GetServiceAuth(ctx, stringValue(repo.Value.RepoDid), method)
	if err != nil {
		return err
	}
	return s.knot.New(repo.Value.Knot, token).Procedure(ctx, method, map[string]any{"repo": stringValue(repo.Value.RepoDid), "collection": tangled.IssueCollection, "rkey": extractRKey(receipt.URI), "swapRecord": receipt.CID}, nil)
}

func isDefiniteRejection(err error) bool {
	var e *atclient.APIError
	return errors.As(err, &e) && e.StatusCode >= 400 && e.StatusCode < 500 && e.StatusCode != http.StatusRequestTimeout && e.StatusCode != http.StatusTooManyRequests
}

func firstCID(values []string) string {
	if len(values) > 0 {
		return values[0]
	}
	return ""
}
