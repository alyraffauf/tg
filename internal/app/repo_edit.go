package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

// EditRepoInput configures repository edits. Pointer fields are nil when the
// corresponding flag was not set.
type EditRepoInput struct {
	ContributionPolicy *string
	Description        *string
	Website            *string
	Spindle            *string
	Visibility         *string
	AddLabels          []string
	RemoveLabels       []string
}

// EditRepo patches repository fields on the authenticated user's repo t.
func (s *Service) EditRepo(ctx context.Context, t Target, in EditRepoInput) (*RepoEditResult, error) {
	if in.ContributionPolicy != nil {
		if err := validateContributionPolicy(*in.ContributionPolicy); err != nil {
			return nil, err
		}
	}
	if in.Visibility != nil {
		if err := validateVisibility(*in.Visibility); err != nil {
			return nil, err
		}
	}
	var normalizedSpindle *string
	if in.Spindle != nil {
		value, err := normalizeSpindleValue(*in.Spindle)
		if err != nil {
			return nil, err
		}
		normalizedSpindle = &value
	}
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
		return nil, fmt.Errorf("cannot make a public repository private")
	}

	key := strings.ToLower(stringValue(repo.Value.Name))
	repoDID := stringValue(repo.Value.RepoDid)
	var publishCreatedAt string
	var hasPublicDeclaration bool
	var hasPocketDeclaration bool
	if wantPublish {
		existingPDS, pdsErr := pds.GetRecord(ctx, actor, tangled.DeclarationCollection, key)
		if pdsErr == nil {
			var declaration struct {
				Repo string `json:"repo"`
			}
			data, marshalErr := json.Marshal(existingPDS.Value)
			if marshalErr != nil {
				return nil, marshalErr
			}
			if unmarshalErr := json.Unmarshal(data, &declaration); unmarshalErr != nil {
				return nil, unmarshalErr
			}
			if declaration.Repo != repoDID {
				return nil, fmt.Errorf("a public repository named %q already exists in your account", stringValue(repo.Value.Name))
			}
			hasPublicDeclaration = true
		} else if !isRecordNotFound(pdsErr) {
			return nil, fmt.Errorf("check public repository declaration: %w", pdsErr)
		}

		pocketDecl, pocketErr := s.getPocketRecord(ctx, pds, tangled.DeclarationCollection, key)
		if pocketErr == nil {
			var declaration struct {
				Repo      string `json:"repo"`
				CreatedAt string `json:"createdAt"`
			}
			if err := json.Unmarshal(pocketDecl.Value, &declaration); err != nil {
				return nil, err
			}
			if declaration.Repo == repoDID {
				hasPocketDeclaration = true
				publishCreatedAt = declaration.CreatedAt
			} else if repo.IsPrivate() || !hasPublicDeclaration {
				return nil, fmt.Errorf("private repository declaration no longer matches %s", repoDID)
			}
		} else if !isRecordNotFound(pocketErr) && (repo.IsPrivate() || !hasPublicDeclaration) {
			return nil, fmt.Errorf("read private repository declaration before publishing: %w", pocketErr)
		} else if repo.IsPrivate() && !hasPublicDeclaration {
			return nil, fmt.Errorf("read private repository declaration before publishing: %w", pocketErr)
		}
		if publishCreatedAt == "" {
			publishCreatedAt = nowString()
		}
	}

	publishing := wantPublish && (repo.IsPrivate() || hasPocketDeclaration || !hasPublicDeclaration)
	hasMetadataEdits := in.Description != nil || in.Website != nil || normalizedSpindle != nil || in.ContributionPolicy != nil || len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0
	var warnings []string
	if hasMetadataEdits || (publishing && repo.IsPrivate()) {
		manifestWarnings, err := s.editManifest(ctx, repo, func(record map[string]any) error {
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
			if publishing && repo.IsPrivate() {
				record["visibility"] = "public"
				if in.ContributionPolicy == nil {
					record["contributionPolicy"] = "anyone"
				}
			}
			if len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0 {
				topics := labelsFromRecord(record["topics"])
				for _, topic := range in.AddLabels {
					topics[topic] = true
				}
				for _, topic := range in.RemoveLabels {
					delete(topics, topic)
				}
				record["topics"] = labelNames(topics)
			}
			delete(record, "defaultBranch")
			return nil
		})
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, manifestWarnings...)
	}

	if publishing {
		if !hasPublicDeclaration {
			declRecord := map[string]any{
				"$type":     tangled.DeclarationCollection,
				"repo":      repoDID,
				"createdAt": publishCreatedAt,
			}
			declURI, declCID, err := pds.CreateRecord(ctx, atproto.PutRecordInput{
				Repo: actor, Collection: tangled.DeclarationCollection, Rkey: key, Record: declRecord,
			})
			if err != nil {
				return nil, fmt.Errorf("repository is already public, but creating public declaration failed: %w", err)
			}
			indexCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := s.appview.AwaitRecord(indexCtx, declURI, declCID); err != nil {
				warnings = append(warnings, fmt.Sprintf("repository published, but public listing indexing is pending: %v", err))
			}
		}
		if hasPocketDeclaration {
			if err := s.deletePocketRecord(ctx, pds, tangled.DeclarationCollection, key); err != nil {
				warnings = append(warnings, fmt.Sprintf("repository published, but removing old private declaration failed: %v", err))
			}
		}
	} else if repo.IsPrivate() && normalizedSpindle != nil && *normalizedSpindle != "" {
		if err := s.declarePrivateRepoOnSpindle(ctx, pds, *normalizedSpindle, repoDID); err != nil {
			warnings = append(warnings, fmt.Sprintf("repository settings saved. Could not register the repository with Spindle: %v", err))
		}
	}
	result := &RepoEditResult{URI: repo.URI, Warnings: warnings}
	if in.Description != nil {
		result.Description = *in.Description
	}
	return result, nil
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
	claim, pocketErr := s.getPocketRecord(ctx, pds, tangled.DeclarationCollection, key)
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
		return fmt.Errorf("visibility must be public or private")
	}
	return nil
}

func validateContributionPolicy(policy string) error {
	if policy != "" && policy != "anyone" && policy != "members" && policy != "collaborators" {
		return fmt.Errorf("contribution policy must be anyone, members or collaborators")
	}
	return nil
}

func (s *Service) editManifest(ctx context.Context, repo *tangled.Repo, mutate func(map[string]any) error) ([]string, error) {
	reader, err := s.knotReader(ctx, repo, "com.atproto.repo.getRecord")
	if err != nil {
		return nil, err
	}
	found, err := reader.GetRecord(ctx, stringValue(repo.Value.RepoDid), tangled.RepoCollection, "self")
	if err != nil {
		return nil, err
	}
	if found.CID == nil {
		return nil, fmt.Errorf("manifest response omitted CID")
	}
	record, err := repoRecordMap(found.Value)
	if err != nil {
		return nil, err
	}
	if err := mutate(record); err != nil {
		return nil, err
	}
	_, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.putRecord", map[string]any{"collection": tangled.RepoCollection, "rkey": "self", "swapRecord": found.CID.String(), "record": record})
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
		return nil, fmt.Errorf("repository record is not an object")
	}
	return record, nil
}

func labelsFromRecord(value any) map[string]bool {
	labels := make(map[string]bool)
	values, ok := value.([]any)
	if !ok {
		return labels
	}
	for _, value := range values {
		if label, ok := value.(string); ok {
			labels[label] = true
		}
	}
	return labels
}

func labelNames(labels map[string]bool) []string {
	names := make([]string, 0, len(labels))
	for label := range labels {
		names = append(names, label)
	}
	sort.Strings(names)
	return names
}
