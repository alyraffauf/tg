package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

const (
	maxRepoTopics = 50
	maxTopicBytes = 50
)

// EditRepoInput configures repository edits. Pointer fields are nil when the
// corresponding flag was not set. Set Topics to a non-nil empty slice to clear
// all repository topics, or a non-empty slice to replace them.
type EditRepoInput struct {
	ContributionPolicy *string
	Description        *string
	Website            *string
	Spindle            *string
	Visibility         *string
	Topics             *[]string
	AddLabels          []string
	RemoveLabels       []string
}

type publishDeclarationState struct {
	createdAt            string
	hasPublicDeclaration bool
	hasPocketDeclaration bool
}

// EditRepo patches repository fields on the authenticated user's repo t.
func (s *Service) EditRepo(ctx context.Context, t Target, in EditRepoInput) (*RepoEditResult, error) {
	if err := validateAndNormalizeEditRepoInput(&in); err != nil {
		return nil, err
	}
	normalizedSpindle := in.Spindle
	pds, actor, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	wantPublish := in.Visibility != nil && *in.Visibility == "public"
	repo, err := s.resolveEditableRepo(ctx, pds, t, actor, wantPublish)
	if err != nil {
		return nil, err
	}
	if in.Visibility != nil && *in.Visibility == "private" && !repo.IsPrivate() {
		return nil, errors.New("cannot make a public repository private")
	}

	key := strings.ToLower(stringValue(repo.Value.Name))
	repoDID := stringValue(repo.Value.RepoDid)
	publishState, publishing, err := s.preparePublishState(ctx, pds, actor, repo, key, repoDID, wantPublish)
	if err != nil {
		return nil, err
	}

	warnings, err := s.applyAndFinalizeRepoEdit(ctx, pds, actor, repo, key, repoDID, in, normalizedSpindle, publishing, publishState)
	if err != nil {
		return nil, err
	}

	result := &RepoEditResult{URI: repo.URI, Warnings: warnings}
	if in.Description != nil {
		result.Description = *in.Description
	}
	return result, nil
}

func (s *Service) applyAndFinalizeRepoEdit(
	ctx context.Context,
	pds pdsClient,
	actor string,
	repo *tangled.Repo,
	key, repoDID string,
	in EditRepoInput,
	normalizedSpindle *string,
	publishing bool,
	publishState publishDeclarationState,
) ([]string, error) {
	warnings, err := s.applyRepoManifestEdits(ctx, repo, in, normalizedSpindle, publishing)
	var publishAttestErr error
	if err != nil {
		_, rollbackFailed := errors.AsType[*AttestationRollbackFailedError](err)
		if !publishing || !rollbackFailed {
			return nil, err
		}
		// Publication is irreversible on the knot: finish the public
		// declaration transition before surfacing the attestation error.
		publishAttestErr = err
	}

	postWarnings, err := s.finalizeRepoEdit(ctx, pds, actor, repo, key, repoDID, normalizedSpindle, publishing, publishState)
	if err != nil {
		if publishAttestErr != nil {
			return nil, fmt.Errorf("%w; %w", err, publishAttestErr)
		}
		return nil, err
	}
	if publishAttestErr != nil {
		return nil, publishAttestErr
	}
	return append(warnings, postWarnings...), nil
}

func (s *Service) preparePublishState(
	ctx context.Context,
	pds pdsClient,
	actor string,
	repo *tangled.Repo,
	key, repoDID string,
	wantPublish bool,
) (publishDeclarationState, bool, error) {
	if !wantPublish {
		return publishDeclarationState{}, false, nil
	}
	state, err := s.inspectPublishDeclarations(ctx, pds, actor, repo, key, repoDID)
	if err != nil {
		return publishDeclarationState{}, false, err
	}
	publishing := repo.IsPrivate() || state.hasPocketDeclaration || !state.hasPublicDeclaration
	return state, publishing, nil
}

func validateAndNormalizeEditRepoInput(in *EditRepoInput) error {
	if in.ContributionPolicy != nil {
		if err := validateContributionPolicy(*in.ContributionPolicy); err != nil {
			return err
		}
	}
	if in.Visibility != nil {
		if err := validateVisibility(*in.Visibility); err != nil {
			return err
		}
	}
	if in.Spindle != nil {
		value, err := normalizeSpindleValue(*in.Spindle)
		if err != nil {
			return err
		}
		in.Spindle = &value
	}
	return validateAndNormalizeEditRepoTopics(in)
}

func validateAndNormalizeEditRepoTopics(in *EditRepoInput) error {
	if in.Topics != nil && (len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0) {
		return errors.New("cannot combine replacing or clearing topics with adding or removing individual topics")
	}
	if in.Topics != nil {
		topics, err := normalizeReplacementTopics(*in.Topics)
		if err != nil {
			return err
		}
		in.Topics = &topics
	}
	if len(in.AddLabels) > 0 {
		added, err := validateAddedTopics(in.AddLabels)
		if err != nil {
			return err
		}
		in.AddLabels = added
	}
	return nil
}

func (s *Service) inspectPublishDeclarations(
	ctx context.Context,
	pds pdsClient,
	actor string,
	repo *tangled.Repo,
	key, repoDID string,
) (publishDeclarationState, error) {
	var state publishDeclarationState
	hasPublic, err := checkPublicPublishDeclaration(ctx, pds, actor, stringValue(repo.Value.Name), key, repoDID)
	if err != nil {
		return state, err
	}
	state.hasPublicDeclaration = hasPublic

	hasPocket, createdAt, err := s.checkPocketPublishDeclaration(ctx, pds, repo, key, repoDID, hasPublic)
	if err != nil {
		return state, err
	}
	state.hasPocketDeclaration = hasPocket
	if createdAt == "" {
		createdAt = nowString()
	}
	state.createdAt = createdAt
	return state, nil
}

func checkPublicPublishDeclaration(ctx context.Context, pds pdsClient, actor, repoName, key, repoDID string) (bool, error) {
	existingPDS, err := pds.GetRecord(ctx, actor, tangled.DeclarationCollection, key)
	if err != nil {
		if isRecordNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("check public repository declaration: %w", err)
	}
	var declaration struct {
		Repo string `json:"repo"`
	}
	data, err := json.Marshal(existingPDS.Value)
	if err != nil {
		return false, err
	}
	if err = json.Unmarshal(data, &declaration); err != nil {
		return false, err
	}
	if declaration.Repo != repoDID {
		return false, fmt.Errorf("a public repository named %q already exists in your account", repoName)
	}
	return true, nil
}

func (s *Service) checkPocketPublishDeclaration(
	ctx context.Context,
	pds pdsClient,
	repo *tangled.Repo,
	key, repoDID string,
	hasPublicDeclaration bool,
) (bool, string, error) {
	pocketDecl, pocketErr := s.getPocketDeclaration(ctx, pds, key)
	switch {
	case pocketErr == nil:
		var declaration struct {
			Repo      string `json:"repo"`
			CreatedAt string `json:"createdAt"`
		}
		if err := json.Unmarshal(pocketDecl.Value, &declaration); err != nil {
			return false, "", err
		}
		if declaration.Repo == repoDID {
			return true, declaration.CreatedAt, nil
		}
		if repo.IsPrivate() || !hasPublicDeclaration {
			return false, "", fmt.Errorf("private repository declaration no longer matches %s", repoDID)
		}
		return false, "", nil
	case !isRecordNotFound(pocketErr) && (repo.IsPrivate() || !hasPublicDeclaration):
		return false, "", fmt.Errorf("read private repository declaration before publishing: %w", pocketErr)
	case repo.IsPrivate() && !hasPublicDeclaration:
		return false, "", fmt.Errorf("read private repository declaration before publishing: %w", pocketErr)
	default:
		return false, "", nil
	}
}

func (s *Service) applyRepoManifestEdits(
	ctx context.Context,
	repo *tangled.Repo,
	in EditRepoInput,
	normalizedSpindle *string,
	publishing bool,
) ([]string, error) {
	hasMetadataEdits := in.Description != nil || in.Website != nil || normalizedSpindle != nil || in.ContributionPolicy != nil || in.Topics != nil || len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0
	if !hasMetadataEdits && (!publishing || !repo.IsPrivate()) {
		return nil, nil
	}
	// Only pure metadata manifest edits have atomic CAS protection on the knot;
	// publication is irreversible and contributionPolicy/spindle mutate the
	// knot's meta-registry before checking the manifest swap CID.
	allowRollback := !publishing && in.ContributionPolicy == nil && normalizedSpindle == nil
	return s.editManifest(ctx, repo, allowRollback, func(record map[string]any) error {
		return applyRepoManifestFields(record, in, normalizedSpindle, publishing && repo.IsPrivate())
	})
}

func applyRepoManifestFields(record map[string]any, in EditRepoInput, normalizedSpindle *string, publishPrivate bool) error {
	if in.Description != nil {
		setOrDelete(record, "description", *in.Description)
	}
	if in.Website != nil {
		setOrDelete(record, "website", *in.Website)
	}
	if normalizedSpindle != nil {
		setOrDelete(record, "spindle", *normalizedSpindle)
	}
	if in.ContributionPolicy != nil {
		record["contributionPolicy"] = *in.ContributionPolicy
	}
	if publishPrivate {
		record["visibility"] = "public"
		if in.ContributionPolicy == nil {
			record["contributionPolicy"] = "anyone"
		}
	}
	if err := applyRepoManifestTopics(record, in); err != nil {
		return err
	}
	delete(record, "defaultBranch")
	return nil
}

func applyRepoManifestTopics(record map[string]any, in EditRepoInput) error {
	switch {
	case in.Topics != nil:
		setOrDeleteTopics(record, *in.Topics)
		return nil
	case len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0:
		topics, err := mergeRepoTopics(topicsFromRecord(record["topics"]), in.AddLabels, in.RemoveLabels)
		if err != nil {
			return err
		}
		setOrDeleteTopics(record, topics)
		return nil
	default:
		return nil
	}
}

func setOrDeleteTopics(record map[string]any, topics []string) {
	if len(topics) == 0 {
		delete(record, "topics")
		return
	}
	record["topics"] = append([]string(nil), topics...)
}

func mergeRepoTopics(existing, added, removed []string) ([]string, error) {
	topics := append([]string(nil), existing...)
	seen := make(map[string]bool, len(topics)+len(added))
	for _, topic := range topics {
		seen[topic] = true
	}
	for _, topic := range added {
		if !seen[topic] {
			seen[topic] = true
			topics = append(topics, topic)
		}
	}
	if len(removed) > 0 {
		topics = filterOutTopics(topics, removed)
	}
	if len(topics) > maxRepoTopics {
		return nil, fmt.Errorf("repository cannot have more than %d topics", maxRepoTopics)
	}
	return topics, nil
}

func filterOutTopics(topics, removed []string) []string {
	gone := make(map[string]bool, len(removed))
	for _, topic := range removed {
		gone[topic] = true
	}
	filtered := topics[:0]
	for _, topic := range topics {
		if !gone[topic] {
			filtered = append(filtered, topic)
		}
	}
	return filtered
}

func (s *Service) finalizeRepoEdit(
	ctx context.Context,
	pds pdsClient,
	actor string,
	repo *tangled.Repo,
	key, repoDID string,
	normalizedSpindle *string,
	publishing bool,
	publishState publishDeclarationState,
) ([]string, error) {
	var warnings []string
	if publishing {
		if !publishState.hasPublicDeclaration {
			declRecord := map[string]any{
				"$type":     tangled.DeclarationCollection,
				"repo":      repoDID,
				"createdAt": publishState.createdAt,
			}
			declURI, declCID, err := pds.CreateRecord(ctx, atproto.PutRecordInput{
				Repo: actor, Collection: tangled.DeclarationCollection, Rkey: key, Record: declRecord,
			})
			if err != nil {
				return nil, fmt.Errorf("repository is already public, but creating public declaration failed: %w", err)
			}
			indexCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
			defer cancel()
			if err = s.appview.AwaitRecord(indexCtx, declURI, declCID); err != nil {
				warnings = append(warnings, fmt.Sprintf("repository published, but public listing indexing is pending: %v", err))
			}
		}
		if publishState.hasPocketDeclaration {
			if err := s.deletePocketRecord(ctx, pds, tangled.DeclarationCollection, key); err != nil {
				warnings = append(warnings, fmt.Sprintf("repository published, but removing old private declaration failed: %v", err))
			}
		}
		return warnings, nil
	}
	if repo.IsPrivate() && normalizedSpindle != nil && *normalizedSpindle != "" {
		if err := s.declarePrivateRepoOnSpindle(ctx, pds, *normalizedSpindle, repoDID); err != nil {
			warnings = append(warnings, fmt.Sprintf("repository settings saved. Could not register the repository with Spindle: %v", err))
		}
	}
	return warnings, nil
}

// resolveEditableRepo verifies ownership, allowing a resumed `--visibility public`
// call to recover when the Knot manifest is already public but the declaration
// still lives in Pocket.
func (s *Service) resolveEditableRepo(ctx context.Context, pds pdsClient, t Target, actor string, resumingPublish bool) (*tangled.Repo, error) {
	repo, err := s.requireOwnedRepo(ctx, t, actor)
	if err == nil || !resumingPublish {
		return repo, err
	}
	resolved, resolveErr := s.resolveRepo(ctx, t)
	if resolveErr != nil || resolved.OwnerDID != actor {
		return nil, err
	}
	key := strings.ToLower(stringValue(resolved.Value.Name))
	claim, pocketErr := s.getPocketDeclaration(ctx, pds, key)
	if pocketErr != nil {
		return nil, err
	}
	var declaration struct {
		Repo string `json:"repo"`
	}
	if unmarshalErr := json.Unmarshal(claim.Value, &declaration); unmarshalErr != nil || declaration.Repo != stringValue(resolved.Value.RepoDid) {
		return nil, err
	}
	return resolved, nil
}

func normalizeSpindleValue(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if !strings.HasPrefix(value, "did:") {
		did, err := spindle.ServiceDID(value)
		if err != nil {
			return "", err
		}
		value = did
	}
	if _, err := syntax.ParseDID(value); err != nil {
		return "", err
	}
	return value, nil
}

func validateVisibility(visibility string) error {
	if visibility != "public" && visibility != "private" {
		return errors.New("visibility must be public or private")
	}
	return nil
}

func validateContributionPolicy(policy string) error {
	if policy != "" && policy != "anyone" && policy != "members" && policy != "collaborators" {
		return errors.New("contribution policy must be anyone, members or collaborators")
	}
	return nil
}

func (s *Service) editManifest(ctx context.Context, repo *tangled.Repo, allowRollback bool, mutate func(map[string]any) error) ([]string, error) {
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	found, err := reader.GetRecord(ctx, stringValue(repo.Value.RepoDid), tangled.RepoCollection, "self")
	if err != nil {
		return nil, err
	}
	if found.CID == nil {
		return nil, errors.New("manifest response omitted CID")
	}
	record, err := repoRecordMap(found.Value)
	if err != nil {
		return nil, err
	}
	var undo socialUndo
	if allowRollback {
		previousRecord, cloneErr := cloneRecordWithoutEditor(record)
		if cloneErr != nil {
			return nil, cloneErr
		}
		undo = socialUndo{kind: undoRestore, collection: tangled.RepoCollection, rkey: "self", previousRecord: previousRecord}
	}
	if err = mutate(record); err != nil {
		return nil, err
	}
	_, warnings, err := s.socialProcedureWithUndo(ctx, repo, "com.atproto.repo.putRecord", map[string]any{"collection": tangled.RepoCollection, "rkey": "self", "swapRecord": found.CID.String(), "record": record}, undo)
	return warnings, err
}

func setOrDelete(record map[string]any, field, value string) {
	if value == "" {
		delete(record, field)
		return
	}
	record[field] = value
}

func repoRecordMap(value any) (map[string]any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode repository record: %w", err)
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("decode repository record: %w", err)
	}
	if record == nil {
		return nil, errors.New("repository record is not an object")
	}
	return record, nil
}

func validateTopicValue(topic string) error {
	if strings.TrimSpace(topic) == "" {
		return errors.New("topic cannot be empty")
	}
	if !utf8.ValidString(topic) {
		return errors.New("topic must be valid UTF-8")
	}
	if len(topic) > maxTopicBytes {
		return fmt.Errorf("topic %q exceeds %d bytes", topic, maxTopicBytes)
	}
	return nil
}

func normalizeReplacementTopics(values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, raw := range values {
		topic := strings.TrimSpace(raw)
		if err := validateTopicValue(topic); err != nil {
			return nil, err
		}
		if seen[topic] {
			continue
		}
		seen[topic] = true
		out = append(out, topic)
	}
	if len(out) > maxRepoTopics {
		return nil, fmt.Errorf("repository cannot have more than %d topics", maxRepoTopics)
	}
	return out, nil
}

func validateAddedTopics(values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, topic := range values {
		if err := validateTopicValue(topic); err != nil {
			return nil, err
		}
		if seen[topic] {
			continue
		}
		seen[topic] = true
		out = append(out, topic)
	}
	return out, nil
}

func topicsFromRecord(value any) []string {
	values, ok := value.([]any)
	if !ok {
		return nil
	}
	topics := make([]string, 0, len(values))
	for _, item := range values {
		if topic, ok := item.(string); ok {
			topics = append(topics, topic)
		}
	}
	return topics
}
