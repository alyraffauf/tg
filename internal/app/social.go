package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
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

type socialUndoKind int

const (
	undoNone socialUndoKind = iota
	undoErase
	undoRestore
)

type socialUndo struct {
	kind           socialUndoKind
	collection     string
	rkey           string
	previousRecord map[string]any
}

const knotEditorField = "x-tngl-editor"

func defaultSocialUndo(method string, input map[string]any) socialUndo {
	switch method {
	case "com.atproto.repo.createRecord":
		collection, _ := input["collection"].(string)
		if collection != "" {
			return socialUndo{kind: undoErase, collection: collection}
		}
	case "org.tangled.review.submitPatch":
		return socialUndo{kind: undoErase, collection: "org.tangled.review.patch"}
	}
	return socialUndo{kind: undoNone}
}

func (s *Service) socialProcedure(ctx context.Context, repo *tangled.Repo, method string, input map[string]any) (*knot.Receipt, []string, error) {
	return s.socialProcedureWithUndo(ctx, repo, method, input, defaultSocialUndo(method, input))
}

func (s *Service) socialProcedureWithUndo(ctx context.Context, repo *tangled.Repo, method string, input map[string]any, undo socialUndo) (*knot.Receipt, []string, error) {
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
	input["repo"] = stringValue(repo.Value.RepoDid)
	policy := s.writePolicy()
	var receipt knot.Receipt
	if method == "com.atproto.repo.putRecord" {
		receipt, err = s.putSocialRecord(ctx, repo, pds, actor, input, policy.Attempts)
	} else {
		receipt, err = s.createSocialRecord(ctx, repo, pds, method, input, policy.Attempts)
	}
	if err != nil {
		return nil, nil, err
	}
	warnings, err := s.settleWrite(ctx, pds, actor, repo, receipt, undo)
	if err != nil {
		return nil, nil, err
	}
	return &receipt, warnings, nil
}

func (s *Service) createSocialRecord(ctx context.Context, repo *tangled.Repo, pds pdsClient, method string, input map[string]any, maxAttempts int) (knot.Receipt, error) {
	policy := s.writePolicy()
	repoDID := stringValue(repo.Value.RepoDid)
	var (
		receipt          knot.Receipt
		lastRPC          bool
		lastNeverReached bool
	)
	err := s.retryWrite(
		ctx,
		maxAttempts,
		policy,
		func(_ error, neverReached bool) bool { return neverReached },
		func(int) (string, bool, error) {
			lastRPC = false
			lastNeverReached = true
			attemptTimeoutCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
			defer cancel()
			tokenCtx, tokenMeta := atproto.WithWriteAttemptMeta(attemptTimeoutCtx)
			token, authErr := pds.GetServiceAuth(tokenCtx, repoDID, method)
			if authErr != nil {
				return tokenMeta.RetryAfter(), true, fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, authErr)
			}
			var attemptReceipt knot.Receipt
			attemptCtx, meta := atproto.WithWriteAttemptMeta(attemptTimeoutCtx)
			rpcErr := s.knot.New(repo.Value.Knot, token).Procedure(attemptCtx, method, input, &attemptReceipt)
			if rpcErr != nil {
				lastRPC = true
				lastNeverReached = errorNeverReachedServer(rpcErr, meta)
				return meta.RetryAfter(), lastNeverReached, rpcErr
			}
			if valErr := validateSocialReceipt(method, repoDID, input, attemptReceipt); valErr != nil {
				return "", false, valErr
			}
			receipt = attemptReceipt
			return "", false, nil
		},
	)
	if err != nil {
		if lastRPC && !lastNeverReached && isAmbiguousWriteError(ctx, err) {
			return knot.Receipt{}, &MaybeWrittenError{Method: method, Err: err}
		}
		return knot.Receipt{}, err
	}
	return receipt, nil
}

func (s *Service) putSocialRecord(ctx context.Context, repo *tangled.Repo, pds pdsClient, actor string, input map[string]any, maxAttempts int) (knot.Receipt, error) {
	policy := s.writePolicy()
	var (
		receipt            knot.Receipt
		priorMayHaveLanded bool
	)
	err := s.retryWrite(
		ctx,
		maxAttempts,
		policy,
		func(error, bool) bool { return true },
		func(int) (string, bool, error) {
			attemptReceipt, retryAfter, neverReached, rpcErr := s.putSocialRecordAttempt(ctx, repo, pds, actor, input, &priorMayHaveLanded)
			if rpcErr == nil {
				receipt = attemptReceipt
			}
			return retryAfter, neverReached, rpcErr
		},
	)
	if err != nil {
		return knot.Receipt{}, err
	}
	return receipt, nil
}

func (s *Service) putSocialRecordAttempt(ctx context.Context, repo *tangled.Repo, pds pdsClient, actor string, input map[string]any, priorMayHaveLanded *bool) (knot.Receipt, string, bool, error) {
	const method = "com.atproto.repo.putRecord"
	repoDID := stringValue(repo.Value.RepoDid)
	attemptTimeoutCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
	defer cancel()
	tokenCtx, tokenMeta := atproto.WithWriteAttemptMeta(attemptTimeoutCtx)
	token, authErr := pds.GetServiceAuth(tokenCtx, repoDID, method)
	if authErr != nil {
		return knot.Receipt{}, tokenMeta.RetryAfter(), true, fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, authErr)
	}
	var attemptReceipt knot.Receipt
	attemptCtx, meta := atproto.WithWriteAttemptMeta(attemptTimeoutCtx)
	rpcErr := s.knot.New(repo.Value.Knot, token).Procedure(attemptCtx, method, input, &attemptReceipt)
	if rpcErr == nil {
		if valErr := validateSocialReceipt(method, repoDID, input, attemptReceipt); valErr != nil {
			return knot.Receipt{}, "", false, valErr
		}
		return attemptReceipt, "", false, nil
	}
	if *priorMayHaveLanded && isSwapConflict(rpcErr) {
		if landed, ok := s.verifyLandedPut(attemptTimeoutCtx, repo, actor, input); ok {
			if valErr := validateSocialReceipt(method, repoDID, input, landed); valErr != nil {
				return knot.Receipt{}, "", false, valErr
			}
			return landed, "", false, nil
		}
		return knot.Receipt{}, "", false, rpcErr
	}
	neverReached := errorNeverReachedServer(rpcErr, meta)
	if !neverReached && !isDefiniteRejection(rpcErr) {
		*priorMayHaveLanded = true
	}
	return knot.Receipt{}, meta.RetryAfter(), neverReached, rpcErr
}

func (s *Service) verifyLandedPut(ctx context.Context, repo *tangled.Repo, actor string, input map[string]any) (knot.Receipt, bool) {
	repoDID := stringValue(repo.Value.RepoDid)
	collection, _ := input["collection"].(string)
	rkey, _ := input["rkey"].(string)
	expected, hasRecord := input["record"]
	if repoDID == "" || collection == "" || rkey == "" || !hasRecord {
		return knot.Receipt{}, false
	}
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return knot.Receipt{}, false
	}
	found, err := reader.GetRecord(ctx, repoDID, collection, rkey)
	if err != nil || found == nil || found.CID == nil {
		return knot.Receipt{}, false
	}
	if !recordsEqualIgnoringEditor(found.Value, expected) {
		return knot.Receipt{}, false
	}
	uri := found.URI
	if uri == "" {
		uri = "at://" + repoDID + "/" + collection + "/" + rkey
	}
	cid := found.CID.String()
	if !s.verifyLandedPutEditor(ctx, repo, actor, uri, cid, found.Value) {
		return knot.Receipt{}, false
	}
	return knot.Receipt{URI: uri, CID: cid}, true
}

func (s *Service) verifyLandedPutEditor(ctx context.Context, repo *tangled.Repo, actor, uri, cid string, value any) bool {
	if actor == "" {
		return false
	}
	if editor, ok := recordEditorField(value); ok {
		return editor == actor
	}
	return s.lookupReceiptVersionMatchesEditor(ctx, repo, actor, uri, cid)
}

func recordEditorField(value any) (string, bool) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", false
	}
	var obj map[string]any
	if err = json.Unmarshal(encoded, &obj); err != nil {
		return "", false
	}
	editor, ok := obj[knotEditorField].(string)
	if !ok || editor == "" {
		return "", false
	}
	return editor, true
}

func (s *Service) lookupReceiptVersionMatchesEditor(ctx context.Context, repo *tangled.Repo, actor, uri, targetCID string) bool {
	if repo == nil || repo.Value.Knot == "" {
		return false
	}
	reader, err := s.knotReaderForHost(ctx, repo.Value.Knot, stringValue(repo.Value.RepoDid), repo.IsPrivate(), "org.tangled.repo.listRecordVersions")
	if err != nil {
		return false
	}
	seenCursors := make(map[string]bool)
	cursor := ""
	for range maxChangeLookupPages {
		page, pageErr := reader.ListRecordVersions(ctx, uri, cursor)
		if pageErr != nil || page == nil {
			return false
		}
		for _, version := range page.Versions {
			if version.CID == targetCID {
				return version.Editor == actor
			}
		}
		if page.Cursor == "" || len(page.Versions) == 0 || seenCursors[page.Cursor] {
			return false
		}
		seenCursors[page.Cursor] = true
		cursor = page.Cursor
	}
	return false
}

func recordsEqualIgnoringEditor(a, b any) bool {
	left, ok := normalizeRecordValue(a)
	if !ok {
		return false
	}
	right, ok := normalizeRecordValue(b)
	if !ok {
		return false
	}
	return reflect.DeepEqual(left, right)
}

func normalizeRecordValue(value any) (any, bool) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	var decoded any
	if err = json.Unmarshal(encoded, &decoded); err != nil {
		return nil, false
	}
	if obj, ok := decoded.(map[string]any); ok {
		delete(obj, knotEditorField)
	}
	return decoded, true
}

func cloneRecordWithoutEditor(record map[string]any) (map[string]any, error) {
	encoded, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	var cloned map[string]any
	if err = json.Unmarshal(encoded, &cloned); err != nil {
		return nil, err
	}
	delete(cloned, knotEditorField)
	return cloned, nil
}

func (s *Service) deleteGuardedSocialRecord(ctx context.Context, repo *tangled.Repo, collection, rkey, swapCID string) error {
	if repo.DeclarationURI != "" {
		if err := s.verifyRepositoryClaim(ctx, repo); err != nil {
			return err
		}
	}
	if err := s.requireNative(ctx, repo); err != nil {
		return err
	}
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return err
	}
	const method = "com.atproto.repo.deleteRecord"
	repoDID := stringValue(repo.Value.RepoDid)
	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, err)
	}
	input := map[string]any{
		"repo":       repoDID,
		"collection": collection,
		"rkey":       rkey,
		"swapRecord": swapCID,
	}
	return s.knot.New(repo.Value.Knot, token).Procedure(ctx, method, input, nil)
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
	warnings, _ := s.settleWrite(ctx, pds, actor, repo, receipt, socialUndo{})
	return warnings
}

func (s *Service) settleWrite(ctx context.Context, pds pdsClient, actor string, repo *tangled.Repo, receipt knot.Receipt, undo socialUndo) ([]string, error) {
	policy := s.writePolicy()
	var warnings []string
	switch policy.OnAttestFailure {
	case OnAttestFailureDefer:
		if warning := s.settleDeferredAttestation(ctx, pds, actor, repo, receipt, policy); warning != "" {
			warnings = append(warnings, warning)
		}
	case OnAttestFailureKeep:
		if warning := s.settleKeepAttestation(ctx, pds, actor, repo, receipt, policy); warning != "" {
			warnings = append(warnings, warning)
		}
	case OnAttestFailureRollback:
		if err := s.settleRollbackAttestation(ctx, pds, actor, repo, receipt, undo, policy); err != nil {
			return nil, err
		}
	}
	awaitCtx, cancelAwait := context.WithTimeout(ctx, s.requestTimeout())
	defer cancelAwait()
	if err := s.appview.AwaitRecord(awaitCtx, receipt.URI, receipt.CID); err != nil {
		warnings = append(warnings, fmt.Sprintf("saved %s, but Bobbin has not confirmed indexing: %v", receipt.URI, err))
	}
	return warnings, nil
}

func (s *Service) enrichReceiptChange(ctx context.Context, repo *tangled.Repo, actor string, receipt *knot.Receipt) bool {
	if receipt.Change != "" || repo == nil || repo.Value.Knot == "" {
		return false
	}
	lookupCtx, cancelLookup := context.WithTimeout(ctx, s.requestTimeout())
	defer cancelLookup()
	changeID := s.lookupReceiptChange(lookupCtx, repo, actor, *receipt)
	if changeID == "" {
		return false
	}
	receipt.Change = changeID
	return true
}

func (s *Service) settleDeferredAttestation(ctx context.Context, pds pdsClient, actor string, repo *tangled.Repo, receipt knot.Receipt, policy WritePolicy) string {
	entry, err := newAttestationEntry(receipt, repo.IsPrivate())
	if err != nil {
		return fmt.Sprintf("saved %s (%s), and could not prepare attestation entry: %v", receipt.URI, receipt.CID, err)
	}
	// Persist the receipt before optional history lookup so a timeout during
	// enrichment still leaves a recoverable pending attestation on disk.
	path, queueErr := s.writePendingAttestation(actor, entry)
	if s.enrichReceiptChange(ctx, repo, actor, &receipt) {
		entry.Change = receipt.Change
		if queueErr == nil {
			if updatedPath, updateErr := s.replacePendingAttestation(actor, entry); updateErr == nil {
				path = updatedPath
			}
		}
	}
	_, attestErr := s.putAttestationWithOutcome(ctx, pds, actor, entry, policy)
	if attestErr == nil {
		if queueErr == nil {
			_ = os.Remove(path)
		}
		return ""
	}
	if queueErr != nil {
		return fmt.Sprintf("saved %s (%s), attestation failed (%v), and pending attestation could not be queued (%v)", receipt.URI, receipt.CID, attestErr, queueErr)
	}
	return fmt.Sprintf("saved %s (%s), but attestation is pending: %v", receipt.URI, receipt.CID, attestErr)
}

func (s *Service) settleKeepAttestation(ctx context.Context, pds pdsClient, actor string, repo *tangled.Repo, receipt knot.Receipt, policy WritePolicy) string {
	s.enrichReceiptChange(ctx, repo, actor, &receipt)
	entry, err := newAttestationEntry(receipt, repo.IsPrivate())
	if err != nil {
		return fmt.Sprintf("saved %s (%s) without an attestation: %v", receipt.URI, receipt.CID, err)
	}
	if _, attestErr := s.putAttestationWithOutcome(ctx, pds, actor, entry, policy); attestErr != nil {
		return fmt.Sprintf("saved %s (%s) without an attestation: %v", receipt.URI, receipt.CID, attestErr)
	}
	return ""
}

func (s *Service) settleRollbackAttestation(ctx context.Context, pds pdsClient, actor string, repo *tangled.Repo, receipt knot.Receipt, undo socialUndo, policy WritePolicy) error {
	s.enrichReceiptChange(ctx, repo, actor, &receipt)
	entry, err := newAttestationEntry(receipt, repo.IsPrivate())
	if err != nil {
		return s.rollbackSocial(ctx, pds, actor, repo, receipt, AttestationEntry{}, undo, err, policy)
	}
	allNeverReached, attestErr := s.putAttestationWithOutcome(ctx, pds, actor, entry, policy)
	if attestErr == nil {
		return nil
	}
	if !allNeverReached {
		landed, absent := s.verifyAttestationLanded(ctx, pds, actor, entry)
		if landed {
			return nil
		}
		if !absent {
			rollbackErr := errors.New("attestation outcome could not be verified; skipped rollback and queued pending attestation")
			if _, queueErr := s.replacePendingAttestation(actor, entry); queueErr != nil {
				rollbackErr = fmt.Errorf("attestation outcome could not be verified; skipped rollback, and queuing pending attestation failed: %w", queueErr)
			}
			return &AttestationRollbackFailedError{
				URI:         receipt.URI,
				CID:         receipt.CID,
				Cause:       attestErr,
				RollbackErr: rollbackErr,
			}
		}
	}
	return s.rollbackSocial(ctx, pds, actor, repo, receipt, entry, undo, attestErr, policy)
}

func (s *Service) rollbackSocial(ctx context.Context, pds pdsClient, actor string, repo *tangled.Repo, receipt knot.Receipt, entry AttestationEntry, undo socialUndo, cause error, policy WritePolicy) error {
	undoAttempts := max(policy.Attempts, 2)
	var undoErr error
	switch undo.kind {
	case undoErase:
		undoErr = s.deleteSocialRecord(ctx, repo, pds, undo.collection, extractRKey(receipt.URI), receipt.CID, undoAttempts)
	case undoRestore:
		if undo.previousRecord == nil {
			undoErr = errors.New("previous record snapshot unavailable for rollback")
		} else {
			restoreInput := map[string]any{
				"repo":       stringValue(repo.Value.RepoDid),
				"collection": undo.collection,
				"rkey":       undo.rkey,
				"swapRecord": receipt.CID,
				"record":     undo.previousRecord,
			}
			_, undoErr = s.putSocialRecord(ctx, repo, pds, actor, restoreInput, undoAttempts)
		}
	case undoNone:
		undoErr = errors.New("rollback is not safe for this operation")
	}
	if undoErr != nil {
		if entry.Rkey != "" {
			if _, queueErr := s.replacePendingAttestation(actor, entry); queueErr != nil {
				undoErr = fmt.Errorf("%w; queuing pending attestation failed: %w", undoErr, queueErr)
			}
		}
		return &AttestationRollbackFailedError{URI: receipt.URI, CID: receipt.CID, Cause: cause, RollbackErr: undoErr}
	}
	return &AttestationRolledBackError{URI: receipt.URI, Cause: cause}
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
	previousRecord, err := cloneRecordWithoutEditor(record)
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
	undo := socialUndo{kind: undoRestore, collection: tangled.IssueCollection, rkey: input.Rkey, previousRecord: previousRecord}
	receipt, warnings, err := s.socialProcedureWithUndo(ctx, repo, "com.atproto.repo.putRecord", map[string]any{"collection": tangled.IssueCollection, "rkey": input.Rkey, "swapRecord": swapCID, "record": record}, undo)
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

// editTicketLabels resolves label names, keys, or definition AT-URIs against
// the repository's definitions and rewrites the record's tangledLabels.
// Non-clear edits drop applied labels without a definition and report a
// warning so the knot accepts the updated record.
func (s *Service) editTicketLabels(ctx context.Context, repoDID string, record map[string]any, input LabelEditInput) (bool, []string, error) {
	if input.ClearLabels && len(input.AddLabels) == 0 {
		changed, err := applyLabelKeyEdit(record, labelKeyEdit{clear: true})
		return changed, nil, err
	}
	catalog, err := s.loadCompleteLabelCatalog(ctx, repoDID)
	if err != nil {
		return false, nil, fmt.Errorf("read label definitions: %w", err)
	}
	edit, err := catalog.resolveLabelEdit(input)
	if err != nil {
		return false, nil, err
	}
	var warnings []string
	if !edit.clear {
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
	}
	changed, err := applyLabelKeyEdit(record, edit)
	return changed, warnings, err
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
	policy := s.writePolicy()
	return s.deleteSocialRecord(ctx, repo, pds, tangled.IssueCollection, extractRKey(receipt.URI), receipt.CID, max(policy.Attempts, 2))
}

func (s *Service) deleteSocialRecord(ctx context.Context, repo *tangled.Repo, pds pdsClient, collection, rkey, swapCID string, maxAttempts int) error {
	const method = "com.atproto.repo.deleteRecord"
	policy := s.writePolicy()
	repoDID := stringValue(repo.Value.RepoDid)
	payload := map[string]any{"repo": repoDID, "collection": collection, "rkey": rkey, "swapRecord": swapCID}
	priorMayHaveLanded := false
	return s.retryWrite(
		ctx,
		maxAttempts,
		policy,
		func(error, bool) bool { return true },
		func(int) (string, bool, error) {
			attemptTimeoutCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
			defer cancel()
			tokenCtx, tokenMeta := atproto.WithWriteAttemptMeta(attemptTimeoutCtx)
			token, authErr := pds.GetServiceAuth(tokenCtx, repoDID, method)
			if authErr != nil {
				return tokenMeta.RetryAfter(), true, authErr
			}
			attemptCtx, meta := atproto.WithWriteAttemptMeta(attemptTimeoutCtx)
			rpcErr := s.knot.New(repo.Value.Knot, token).Procedure(attemptCtx, method, payload, nil)
			if rpcErr == nil {
				return "", false, nil
			}
			if priorMayHaveLanded && isSpecificRecordNotFound(rpcErr) {
				if s.confirmRecordAbsent(attemptTimeoutCtx, repo, collection, rkey) {
					return "", false, nil
				}
				return "", false, rpcErr
			}
			neverReached := errorNeverReachedServer(rpcErr, meta)
			if !neverReached && !isDefiniteRejection(rpcErr) {
				priorMayHaveLanded = true
			}
			return meta.RetryAfter(), neverReached, rpcErr
		},
	)
}

func isSpecificRecordNotFound(err error) bool {
	apiErr, ok := errors.AsType[*atclient.APIError](err)
	if !ok {
		return false
	}
	return apiErr.Name == "RecordNotFound" && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound)
}

func (s *Service) confirmRecordAbsent(ctx context.Context, repo *tangled.Repo, collection, rkey string) bool {
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return false
	}
	_, err = reader.GetRecord(ctx, stringValue(repo.Value.RepoDid), collection, rkey)
	return isSpecificRecordNotFound(err)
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
