package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

const (
	// maxArtifactBytes matches org.tangled.repo.artifact maxSize (50 MiB).
	maxArtifactBytes     = 52_428_800
	maxArtifactNameBytes = 255
	maxArtifactListLimit = 1000
	artifactTagsPerPage  = 100
	maxArtifactTagPages  = 1000
)

// ArtifactListOptions configures release artifact listings.
type ArtifactListOptions struct {
	Tag   string
	Limit int64
	Order string
}

// ArtifactUploadOptions configures uploading one or more release artifacts to a tag.
type ArtifactUploadOptions struct {
	Tag   string
	Name  string
	Files []string
}

// ArtifactDeleteOptions configures deleting a release artifact by rkey, AT URI,
// or by filename on a tag.
type ArtifactDeleteOptions struct {
	Artifact string
	Tag      string
}

type repoTag struct {
	name          string
	oid           string
	annotationOID string
	artifacts     []tangled.ArtifactListItem
}

type preparedArtifactFile struct {
	path string
	name string
}

// ListArtifacts lists release artifacts for a repository, optionally filtered to one tag.
func (s *Service) ListArtifacts(ctx context.Context, t backend.Target, options ArtifactListOptions) (*backend.ArtifactListResult, error) {
	order, err := normalizeArtifactOrder(options.Order)
	if err != nil {
		return nil, err
	}
	if options.Limit < 0 || options.Limit > maxArtifactListLimit {
		return nil, fmt.Errorf("artifact list limit must be between 1 and %d", maxArtifactListLimit)
	}
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	return s.listArtifactsForRepo(ctx, t, repo, options, order)
}

func (s *Service) listArtifactsForRepo(
	ctx context.Context,
	t backend.Target,
	repo *tangled.Repo,
	options ArtifactListOptions,
	order string,
) (*backend.ArtifactListResult, error) {
	tagFilter := normalizeTagName(options.Tag)
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return nil, errors.New("repository record is missing a repository DID")
	}

	tags, matchedTag, warnings, err := s.resolveArtifactListTags(ctx, t, repo, tagFilter)
	if err != nil {
		return nil, err
	}

	rawItems, total, listErr := s.fetchArtifactItems(ctx, repo, tags, matchedTag, order, options.Limit)
	if listErr != nil {
		return nil, fmt.Errorf("list artifacts for %q: %w", repoDisplayLabel(t, repo), listErr)
	}

	items, itemWarnings := s.buildArtifactItems(ctx, t, repo, repoDID, rawItems, tags, matchedTag, options.Limit)
	warnings = append(warnings, itemWarnings...)
	if matchedTag != nil {
		total = nil
	}
	return &backend.ArtifactListResult{
		Items:    items,
		Total:    total,
		Warnings: warnings,
	}, nil
}

func (s *Service) resolveArtifactListTags(
	ctx context.Context,
	t backend.Target,
	repo *tangled.Repo,
	tagFilter string,
) ([]repoTag, *repoTag, []backend.RecordWarning, error) {
	tags, tagErr := s.listRepoTags(ctx, repo)
	if tagFilter == "" {
		if tagErr != nil {
			return nil, nil, []backend.RecordWarning{{Error: fmt.Sprintf("failed to list tags; showing commit OIDs only: %v", tagErr)}}, nil
		}
		return tags, nil, nil, nil
	}
	if tagErr != nil {
		return nil, nil, nil, fmt.Errorf("list tags for %q: %w", repoDisplayLabel(t, repo), tagErr)
	}
	matchedTag := findTagByName(tags, tagFilter)
	if matchedTag == nil {
		return nil, nil, nil, fmt.Errorf("tag %q not found in %s", tagFilter, repoDisplayLabel(t, repo))
	}
	return tags, matchedTag, nil, nil
}

func (s *Service) buildArtifactItems(
	ctx context.Context,
	t backend.Target,
	repo *tangled.Repo,
	repoDID string,
	rawItems []tangled.ArtifactListItem,
	tags []repoTag,
	matchedTag *repoTag,
	limit int64,
) ([]backend.Artifact, []backend.RecordWarning) {
	tagsByOID := indexTagsByOID(tags)
	ownerSlug := s.repoDownloadOwnerSlug(ctx, t, repo)
	repoName := backend.StringValue(repo.Value.Name)
	authorCache := make(map[string]backend.Author)

	items := make([]backend.Artifact, 0, len(rawItems))
	var warnings []backend.RecordWarning
	for _, rawItem := range rawItems {
		artifact, decodeErr := decodeArtifactRecord(rawItem.Value)
		if decodeErr != nil {
			warnings = append(warnings, backend.RecordWarning{URI: rawItem.URI, Error: fmt.Sprintf("decode artifact record: %v", decodeErr)})
			continue
		}
		commitOID := artifact.Subject.OID
		if matchedTag != nil && !tagMatchesOID(*matchedTag, commitOID) {
			continue
		}
		itemTags := resolveItemTags(matchedTag, tagsByOID, commitOID)
		blobCID, size, mimeType := artifactBlobFields(artifact.Artifact)
		rkey := backend.ExtractRKey(rawItem.URI)
		items = append(items, backend.Artifact{
			Rkey:        rkey,
			URI:         rawItem.URI,
			CID:         rawItem.CID,
			Name:        artifact.Name,
			Commit:      commitOID,
			Tags:        itemTags,
			BlobCID:     blobCID,
			Size:        size,
			MimeType:    mimeType,
			Author:      s.resolveCachedAuthor(ctx, artifact.Editor, authorCache),
			CreatedAt:   artifact.CreatedAt,
			DownloadURL: s.ArtifactDownloadURL(repo, ownerSlug, repoName, repoDID, rkey, blobCID),
		})
		if limit > 0 && int64(len(items)) >= limit {
			break
		}
	}
	return items, warnings
}

func resolveItemTags(matchedTag *repoTag, tagsByOID map[string][]string, commitOID string) []string {
	if matchedTag != nil {
		return []string{matchedTag.name}
	}
	if found := tagsByOID[commitOID]; len(found) > 0 {
		return slices.Clone(found)
	}
	return nil
}

func artifactBlobFields(blob *atproto.Blob) (cid string, size int64, mimeType string) {
	if blob == nil {
		return "", 0, ""
	}
	return artifactBlobCID(blob), blob.Size, blob.MimeType
}

// UploadArtifacts uploads one or more local files to a repository's knot and
// writes org.tangled.repo.artifact records attached to the specified tag.
func (s *Service) UploadArtifacts(ctx context.Context, t backend.Target, options ArtifactUploadOptions) (*backend.ArtifactUploadResult, error) {
	tagName := normalizeTagName(options.Tag)
	if tagName == "" {
		return nil, errors.New("--tag is required")
	}
	prepared, err := prepareArtifactFiles(options.Files, options.Name)
	if err != nil {
		return nil, err
	}

	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	if err = s.verifyArtifactWriteRepo(ctx, repo); err != nil {
		return nil, err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return nil, errors.New("repository record is missing a repository DID")
	}

	tags, err := s.listRepoTags(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("list tags for %q: %w", repoDisplayLabel(t, repo), err)
	}
	matchedTag := findTagByName(tags, tagName)
	if matchedTag == nil {
		return nil, fmt.Errorf("tag %q not found in %s", tagName, repoDisplayLabel(t, repo))
	}
	if !isValidGitOID(matchedTag.oid) {
		return nil, fmt.Errorf("tag %q points to invalid commit OID %q", matchedTag.name, matchedTag.oid)
	}

	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}

	ownerSlug := s.repoDownloadOwnerSlug(ctx, t, repo)
	repoName := backend.StringValue(repo.Value.Name)
	result := &backend.ArtifactUploadResult{
		Tag:    matchedTag.name,
		Commit: matchedTag.oid,
		Items:  make([]backend.ArtifactUploadItem, 0, len(prepared)),
	}

	for i, file := range prepared {
		item, uploadErr := s.uploadSingleArtifact(ctx, pds, repo, repoDID, ownerSlug, repoName, *matchedTag, file)
		if uploadErr != nil {
			if i > 0 {
				return result, fmt.Errorf("upload artifact %q (%d of %d already uploaded): %w", file.name, i, len(prepared), uploadErr)
			}
			return nil, fmt.Errorf("upload artifact %q: %w", file.name, uploadErr)
		}
		result.Items = append(result.Items, item)
		result.Warnings = append(result.Warnings, item.Warnings...)
	}

	return result, nil
}

func (s *Service) uploadSingleArtifact(
	ctx context.Context,
	pds backend.PDSClient,
	repo *tangled.Repo,
	repoDID, ownerSlug, repoName string,
	tag repoTag,
	file preparedArtifactFile,
) (backend.ArtifactUploadItem, error) {
	data, mimeType, err := readArtifactFile(file.path, file.name)
	if err != nil {
		return backend.ArtifactUploadItem{}, err
	}
	uploadToken, err := pds.GetServiceAuth(ctx, repoDID, "com.atproto.repo.uploadBlob")
	if err != nil {
		return backend.ArtifactUploadItem{}, fmt.Errorf("authorize blob upload; renew OAuth grants with tg auth login if needed: %w", err)
	}
	blob, err := s.Knot.New(repo.Value.Knot, uploadToken).UploadBlob(ctx, data, mimeType)
	if err != nil {
		return backend.ArtifactUploadItem{}, err
	}
	blobCID, err := validateUploadedArtifactBlob(blob, len(data))
	if err != nil {
		return backend.ArtifactUploadItem{}, err
	}

	record := tangled.Artifact{
		Type:      tangled.ArtifactCollection,
		Subject:   tangled.GitOID{Type: tangled.GitOIDType, OID: tag.oid},
		Name:      file.name,
		Artifact:  blob,
		CreatedAt: backend.NowString(),
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.createRecord", map[string]any{
		"collection": tangled.ArtifactCollection,
		"record":     record,
	})
	if err != nil {
		return backend.ArtifactUploadItem{}, err
	}
	rkey := backend.ExtractRKey(receipt.URI)
	return backend.ArtifactUploadItem{
		Rkey:        rkey,
		URI:         receipt.URI,
		CID:         receipt.CID,
		Name:        file.name,
		Tag:         tag.name,
		Commit:      tag.oid,
		BlobCID:     blobCID,
		Size:        blob.Size,
		MimeType:    blob.MimeType,
		DownloadURL: s.ArtifactDownloadURL(repo, ownerSlug, repoName, repoDID, rkey, blobCID),
		Warnings:    warnings,
	}, nil
}

type resolvedArtifactDelete struct {
	repo    *tangled.Repo
	rkey    string
	swapCID string
	name    string
	tag     string
}

// DeleteArtifact deletes a release artifact record by rkey, AT URI, or by name on a tag.
func (s *Service) DeleteArtifact(ctx context.Context, t backend.Target, options ArtifactDeleteOptions) (*backend.ArtifactDeleteResult, error) {
	rawArtifact := strings.TrimSpace(options.Artifact)
	if rawArtifact == "" {
		return nil, errors.New("artifact ID, AT URI, or filename is required")
	}
	resolved, err := s.resolveArtifactDeleteTarget(ctx, t, rawArtifact, normalizeTagName(options.Tag))
	if err != nil {
		return nil, err
	}
	if err = s.verifyArtifactWriteRepo(ctx, resolved.repo); err != nil {
		return nil, err
	}
	repoDID := backend.StringValue(resolved.repo.Value.RepoDid)
	if repoDID == "" {
		return nil, errors.New("repository record is missing a repository DID")
	}

	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	token, err := pds.GetServiceAuth(ctx, repoDID, "com.atproto.repo.deleteRecord")
	if err != nil {
		return nil, fmt.Errorf("authorize com.atproto.repo.deleteRecord; renew OAuth grants with tg auth login if needed: %w", err)
	}
	if resolved.swapCID == "" {
		return nil, fmt.Errorf("artifact %q is missing a record CID", resolved.rkey)
	}
	input := map[string]any{
		"repo":       repoDID,
		"collection": tangled.ArtifactCollection,
		"rkey":       resolved.rkey,
		"swapRecord": resolved.swapCID,
	}
	if err = s.Knot.New(resolved.repo.Value.Knot, token).Procedure(ctx, "com.atproto.repo.deleteRecord", input, nil); err != nil {
		return nil, err
	}

	uri := "at://" + repoDID + "/" + tangled.ArtifactCollection + "/" + resolved.rkey
	warnings := s.awaitArtifactDeletion(ctx, uri)
	return &backend.ArtifactDeleteResult{
		Rkey:     resolved.rkey,
		URI:      uri,
		Name:     resolved.name,
		Tag:      resolved.tag,
		Warnings: warnings,
	}, nil
}

func (s *Service) verifyArtifactWriteRepo(ctx context.Context, repo *tangled.Repo) error {
	if repo.DeclarationURI != "" {
		if err := s.VerifyRepositoryClaim(ctx, repo); err != nil {
			return err
		}
	}
	return s.requireNative(ctx, repo)
}

func (s *Service) awaitArtifactDeletion(ctx context.Context, uri string) []string {
	if s.ReadVia == "knot" {
		return nil
	}
	awaitCtx, cancel := context.WithTimeout(ctx, s.RequestTimeout())
	defer cancel()
	if awaitErr := s.Appview.AwaitRecord(awaitCtx, uri, ""); awaitErr != nil {
		return []string{fmt.Sprintf("deleted %s, but Bobbin has not confirmed indexing: %v", uri, awaitErr)}
	}
	return nil
}

func (s *Service) resolveArtifactDeleteTarget(ctx context.Context, t backend.Target, rawArtifact, tagName string) (resolvedArtifactDelete, error) {
	if tagName != "" {
		return s.resolveArtifactDeleteByTag(ctx, t, rawArtifact, tagName)
	}
	return s.resolveArtifactDeleteByIDOrURI(ctx, t, rawArtifact)
}

func (s *Service) resolveArtifactDeleteByTag(ctx context.Context, t backend.Target, name, tagName string) (resolvedArtifactDelete, error) {
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return resolvedArtifactDelete{}, err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return resolvedArtifactDelete{}, errors.New("repository record is missing a repository DID")
	}
	listed, err := s.listArtifactsForRepo(ctx, t, repo, ArtifactListOptions{Tag: tagName}, "desc")
	if err != nil {
		return resolvedArtifactDelete{}, err
	}
	var matches []backend.Artifact
	for _, item := range listed.Items {
		if item.Name == name {
			matches = append(matches, item)
		}
	}
	switch len(matches) {
	case 0:
		return resolvedArtifactDelete{}, fmt.Errorf("tag %q has no artifact %q", tagName, name)
	case 1:
		match := matches[0]
		rkey, uriRepoDID, parseErr := parseArtifactIDOrURI(match.URI)
		if parseErr != nil {
			return resolvedArtifactDelete{}, fmt.Errorf("matched artifact has invalid URI: %w", parseErr)
		}
		if uriRepoDID != repoDID {
			return resolvedArtifactDelete{}, fmt.Errorf("matched artifact URI targets %s, not %s", uriRepoDID, repoDID)
		}
		swapCID, cidErr := s.resolveArtifactSwapCID(ctx, repo, repoDID, rkey, match.CID)
		if cidErr != nil {
			return resolvedArtifactDelete{}, cidErr
		}
		return resolvedArtifactDelete{
			repo:    repo,
			rkey:    rkey,
			swapCID: swapCID,
			name:    match.Name,
			tag:     tagName,
		}, nil
	default:
		ids := make([]string, len(matches))
		for i, match := range matches {
			ids[i] = match.Rkey
		}
		return resolvedArtifactDelete{}, fmt.Errorf("tag %q has %d artifacts named %q; delete by ID or AT URI instead (%s)", tagName, len(matches), name, strings.Join(ids, ", "))
	}
}

func (s *Service) resolveArtifactDeleteByIDOrURI(ctx context.Context, t backend.Target, rawArtifact string) (resolvedArtifactDelete, error) {
	rkey, uriRepoDID, err := parseArtifactIDOrURI(rawArtifact)
	if err != nil {
		return resolvedArtifactDelete{}, err
	}
	if uriRepoDID != "" && t.Handle == "" && t.Repo == "" && t.RepoDID == "" {
		t = backend.Target{RepoDID: uriRepoDID}
	}
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return resolvedArtifactDelete{}, err
	}
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if uriRepoDID != "" && repoDID != uriRepoDID {
		return resolvedArtifactDelete{}, fmt.Errorf("artifact AT URI targets %s, not %s", uriRepoDID, repoDID)
	}
	if repoDID == "" {
		return resolvedArtifactDelete{}, errors.New("repository record is missing a repository DID")
	}
	swapCID, name, err := s.readArtifactDeleteMetadata(ctx, repo, repoDID, rkey)
	if err != nil {
		return resolvedArtifactDelete{}, err
	}
	return resolvedArtifactDelete{repo: repo, rkey: rkey, swapCID: swapCID, name: name}, nil
}

func (s *Service) resolveArtifactSwapCID(ctx context.Context, repo *tangled.Repo, repoDID, rkey, listedCID string) (string, error) {
	if listedCID != "" {
		if _, err := syntax.ParseCID(listedCID); err != nil {
			return "", fmt.Errorf("matched artifact has invalid CID %q: %w", listedCID, err)
		}
		return listedCID, nil
	}
	swapCID, _, err := s.readArtifactDeleteMetadata(ctx, repo, repoDID, rkey)
	return swapCID, err
}

func (s *Service) readArtifactDeleteMetadata(ctx context.Context, repo *tangled.Repo, repoDID, rkey string) (string, string, error) {
	reader, err := s.KnotReader(ctx, repo)
	if err != nil {
		return "", "", err
	}
	existing, err := reader.GetRecord(ctx, repoDID, tangled.ArtifactCollection, rkey)
	if err != nil {
		return "", "", fmt.Errorf("read artifact %q: %w", rkey, err)
	}
	if existing == nil || existing.CID == nil || existing.CID.String() == "" {
		return "", "", fmt.Errorf("artifact %q is missing a record CID", rkey)
	}
	var artifactMeta struct {
		Name string `json:"name"`
	}
	if existing.Value != nil {
		if raw, marshalErr := json.Marshal(existing.Value); marshalErr == nil {
			_ = json.Unmarshal(raw, &artifactMeta)
		}
	}
	return existing.CID.String(), artifactMeta.Name, nil
}

func parseArtifactIDOrURI(raw string) (string, string, error) {
	if !strings.HasPrefix(raw, "at://") {
		if _, err := syntax.ParseRecordKey(raw); err != nil {
			return "", "", fmt.Errorf("invalid artifact ID %q: %w", raw, err)
		}
		return raw, "", nil
	}
	parsedURI, err := syntax.ParseATURI(raw)
	if err != nil {
		return "", "", fmt.Errorf("invalid artifact AT URI %q: %w", raw, err)
	}
	if parsedURI.Collection().String() != tangled.ArtifactCollection {
		return "", "", fmt.Errorf("%q is not an %s AT URI", raw, tangled.ArtifactCollection)
	}
	authority := parsedURI.Authority().String()
	if !strings.HasPrefix(authority, "did:") {
		return "", "", fmt.Errorf("artifact AT URI %q must target a repository DID", raw)
	}
	key := parsedURI.RecordKey().String()
	if key == "" {
		return "", "", fmt.Errorf("artifact AT URI %q is missing a record key", raw)
	}
	return key, authority, nil
}

func (s *Service) listRepoTags(ctx context.Context, repo *tangled.Repo) ([]repoTag, error) {
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if s.ReadVia == "knot" {
		reader, err := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.listTags")
		if err != nil {
			return nil, err
		}
		return paginateRepoTags("knot tag", func(cursor string) ([]repoTag, string, error) {
			page, err := reader.ListTags(ctx, repoDID, artifactTagsPerPage, cursor)
			if err != nil {
				return nil, "", err
			}
			return convertKnotTags(page.Tags), page.Cursor, nil
		})
	}
	return paginateRepoTags("tag", func(cursor string) ([]repoTag, string, error) {
		page, err := s.Appview.ListTags(ctx, repoDID, artifactTagsPerPage, cursor)
		if err != nil {
			return nil, "", err
		}
		return convertAppviewTags(page.Tags), page.Cursor, nil
	})
}

func paginateRepoTags(label string, fetch func(cursor string) ([]repoTag, string, error)) ([]repoTag, error) {
	var all []repoTag
	seen := make(map[string]bool)
	cursor := ""
	for range maxArtifactTagPages {
		batch, next, err := fetch(cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
		var nextPtr *string
		if next != "" {
			nextPtr = &next
		}
		nextCursor, done, cursorErr := backend.NextPaginationCursor(nextPtr, len(batch), seen, label)
		if cursorErr != nil {
			return nil, cursorErr
		}
		if done {
			return all, nil
		}
		cursor = nextCursor
	}
	return nil, fmt.Errorf("%s list exceeded %d pages", label, maxArtifactTagPages)
}

func convertKnotTags(tags []knot.GitTag) []repoTag {
	out := make([]repoTag, 0, len(tags))
	for _, tag := range tags {
		annOID := ""
		if tag.Annotation != nil {
			annOID = tag.Annotation.OID
		}
		out = append(out, repoTag{name: tag.Name, oid: tag.OID, annotationOID: annOID})
	}
	return out
}

func convertAppviewTags(tags []tangled.GitTag) []repoTag {
	out := make([]repoTag, 0, len(tags))
	for _, tag := range tags {
		annOID := ""
		if tag.Annotation != nil {
			annOID = tag.Annotation.OID
		}
		out = append(out, repoTag{
			name:          tag.Name,
			oid:           tag.OID,
			annotationOID: annOID,
			artifacts:     tag.Artifacts,
		})
	}
	return out
}

func (s *Service) fetchArtifactItems(
	ctx context.Context,
	repo *tangled.Repo,
	tags []repoTag,
	matchedTag *repoTag,
	order string,
	limit int64,
) ([]tangled.ArtifactListItem, *int64, error) {
	repoDID := backend.StringValue(repo.Value.RepoDid)
	if s.ReadVia == "knot" {
		return s.listArtifactsDirectViaKnot(ctx, repo, order, limit, matchedTag != nil)
	}
	if matchedTag != nil {
		return bobbinTagArtifacts(tags, *matchedTag, order), nil, nil
	}
	opts := tangled.ArtifactListOpts{
		Limit: backend.DefaultListLimit,
		Order: order,
	}
	if limit > 0 {
		opts.MaxItems = limit
	}
	list, err := s.Appview.ListArtifacts(ctx, repoDID, opts)
	if err != nil {
		return nil, nil, err
	}
	return list.Items, list.Total, nil
}

// bobbinTagArtifacts collects the artifacts embedded by Bobbin on matchedTag.
// When multiple tags share a commit or tag-object OID, Bobbin's listTags
// handler attaches each OID's artifacts to the first matching tag, so we also
// inspect sibling tags sharing matched's commit or annotation OID and
// deduplicate by URI.
func bobbinTagArtifacts(tags []repoTag, matched repoTag, order string) []tangled.ArtifactListItem {
	seen := make(map[string]bool)
	var items []tangled.ArtifactListItem
	appendUnique := func(batch []tangled.ArtifactListItem) {
		for _, item := range batch {
			if item.URI != "" && seen[item.URI] {
				continue
			}
			if item.URI != "" {
				seen[item.URI] = true
			}
			items = append(items, item)
		}
	}
	appendUnique(matched.artifacts)
	for _, candidate := range tags {
		if len(candidate.artifacts) == 0 {
			continue
		}
		if tagMatchesOID(matched, candidate.oid) || tagMatchesOID(matched, candidate.annotationOID) {
			appendUnique(candidate.artifacts)
		}
	}
	if order == "asc" {
		slices.Reverse(items)
	}
	return items
}

type directArtifactEntry struct {
	item      tangled.ArtifactListItem
	createdAt time.Time
	hasTime   bool
}

func (s *Service) listArtifactsDirectViaKnot(
	ctx context.Context,
	repo *tangled.Repo,
	order string,
	limit int64,
	filtered bool,
) ([]tangled.ArtifactListItem, *int64, error) {
	repoDID := backend.StringValue(repo.Value.RepoDid)
	reader, err := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "com.atproto.repo.listRecords")
	if err != nil {
		return nil, nil, err
	}
	entries, err := collectDirectKnotArtifacts(ctx, reader, repoDID)
	if err != nil {
		return nil, nil, err
	}
	sortDirectKnotArtifacts(entries, order)

	total := int64(len(entries))
	items := make([]tangled.ArtifactListItem, 0, len(entries))
	for _, entry := range entries {
		items = append(items, entry.item)
		if !filtered && limit > 0 && int64(len(items)) >= limit {
			break
		}
	}
	return items, &total, nil
}

func collectDirectKnotArtifacts(ctx context.Context, reader backend.KnotClient, repoDID string) ([]directArtifactEntry, error) {
	var entries []directArtifactEntry
	seen := make(map[string]bool)
	cursor := ""
	for range backend.MaxRecordHistoryPages {
		page, pageErr := reader.ListRecords(ctx, repoDID, tangled.ArtifactCollection, atproto.ListRecordsOpts{
			Limit:  100,
			Cursor: cursor,
		})
		if pageErr != nil {
			return nil, pageErr
		}
		for _, rec := range page.Records {
			if entry, ok := makeDirectArtifactEntry(rec); ok {
				entries = append(entries, entry)
			}
		}
		nextCursor, done, cursorErr := backend.NextPaginationCursor(page.Cursor, len(page.Records), seen, "knot artifact")
		if cursorErr != nil {
			return nil, cursorErr
		}
		if done {
			return entries, nil
		}
		cursor = nextCursor
	}
	return nil, fmt.Errorf("knot artifact list exceeded %d pages", backend.MaxRecordHistoryPages)
}

func makeDirectArtifactEntry(rec atproto.RecordItem) (directArtifactEntry, bool) {
	rawVal, err := json.Marshal(rec.Value)
	if err != nil {
		return directArtifactEntry{}, false
	}
	var envelope struct {
		CreatedAt string `json:"createdAt"`
	}
	_ = json.Unmarshal(rawVal, &envelope)
	parsedTime, timeErr := time.Parse(time.RFC3339Nano, envelope.CreatedAt)
	return directArtifactEntry{
		item: tangled.ArtifactListItem{
			URI:   rec.URI,
			CID:   rec.CID,
			Value: rawVal,
		},
		createdAt: parsedTime,
		hasTime:   timeErr == nil,
	}, true
}

func sortDirectKnotArtifacts(entries []directArtifactEntry, order string) {
	asc := order == "asc"
	slices.SortStableFunc(entries, func(a, b directArtifactEntry) int {
		if a.hasTime && b.hasTime {
			if c := a.createdAt.Compare(b.createdAt); c != 0 {
				if asc {
					return c
				}
				return -c
			}
		} else if a.hasTime != b.hasTime {
			if a.hasTime {
				return -1
			}
			return 1
		}
		if asc {
			return cmp.Compare(a.item.URI, b.item.URI)
		}
		return cmp.Compare(b.item.URI, a.item.URI)
	})
}

func normalizeArtifactOrder(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "desc", "newest":
		return "desc", nil
	case "asc", "oldest":
		return "asc", nil
	default:
		return "", fmt.Errorf("invalid artifact list order %q (valid: desc, asc, newest, oldest)", raw)
	}
}

func normalizeTagName(raw string) string {
	return strings.TrimPrefix(strings.TrimSpace(raw), "refs/tags/")
}

func findTagByName(tags []repoTag, name string) *repoTag {
	for i := range tags {
		if tags[i].name == name {
			return &tags[i]
		}
	}
	return nil
}

func tagMatchesOID(tag repoTag, oid string) bool {
	if oid == "" {
		return false
	}
	return tag.oid == oid || (tag.annotationOID != "" && tag.annotationOID == oid)
}

func indexTagsByOID(tags []repoTag) map[string][]string {
	byOID := make(map[string][]string, len(tags))
	for _, tag := range tags {
		if tag.oid != "" && !slices.Contains(byOID[tag.oid], tag.name) {
			byOID[tag.oid] = append(byOID[tag.oid], tag.name)
		}
		if tag.annotationOID != "" && !slices.Contains(byOID[tag.annotationOID], tag.name) {
			byOID[tag.annotationOID] = append(byOID[tag.annotationOID], tag.name)
		}
	}
	return byOID
}

func decodeArtifactRecord(raw json.RawMessage) (tangled.Artifact, error) {
	var record tangled.Artifact
	if err := json.Unmarshal(raw, &record); err != nil {
		return tangled.Artifact{}, err
	}
	if record.Name == "" {
		return tangled.Artifact{}, errors.New("missing artifact name")
	}
	return record, nil
}

func artifactBlobCID(blob *atproto.Blob) string {
	if blob == nil || blob.Ref == nil {
		return ""
	}
	raw, err := json.Marshal(blob.Ref)
	if err != nil {
		return ""
	}
	var ref struct {
		Link string `json:"$link"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		return ""
	}
	return ref.Link
}

func (s *Service) resolveCachedAuthor(ctx context.Context, did string, cache map[string]backend.Author) backend.Author {
	if did == "" {
		return backend.Author{}
	}
	if author, ok := cache[did]; ok {
		return author
	}
	author := s.ResolveAuthor(ctx, did)
	cache[did] = author
	return author
}

func (s *Service) repoDownloadOwnerSlug(ctx context.Context, t backend.Target, repo *tangled.Repo) string {
	if t.Handle != "" {
		return t.Handle
	}
	if repo.OwnerDID != "" {
		return s.OwnerHandle(ctx, repo.OwnerDID)
	}
	return ""
}

func repoDisplayLabel(t backend.Target, repo *tangled.Repo) string {
	if label := t.String(); label != "" {
		return label
	}
	if repo != nil {
		if name := backend.StringValue(repo.Value.Name); name != "" && repo.OwnerDID != "" {
			return repo.OwnerDID + "/" + name
		}
		if repoDID := backend.StringValue(repo.Value.RepoDid); repoDID != "" {
			return repoDID
		}
	}
	return "repository"
}

func (s *Service) ArtifactDownloadURL(repo *tangled.Repo, ownerSlug, repoName, repoDID, rkey, blobCID string) string {
	if repo != nil && repo.IsPrivate() {
		return ""
	}
	if ownerSlug != "" && repoName != "" && rkey != "" {
		return s.RepoWebURL(ownerSlug, repoName) + "/artifacts/" + url.PathEscape(rkey)
	}
	if repo != nil && repo.Value.Knot != "" && repoDID != "" && blobCID != "" {
		query := url.Values{}
		query.Set("did", repoDID)
		query.Set("cid", blobCID)
		return fmt.Sprintf("https://%s/xrpc/com.atproto.sync.getBlob?%s", repo.Value.Knot, query.Encode())
	}
	return ""
}

func prepareArtifactFiles(files []string, nameOverride string) ([]preparedArtifactFile, error) {
	if len(files) == 0 {
		return nil, errors.New("at least one file is required")
	}
	if nameOverride != "" && len(files) > 1 {
		return nil, errors.New("--name can only be used when uploading a single file")
	}
	if nameOverride != "" {
		if err := validateArtifactName(nameOverride); err != nil {
			return nil, fmt.Errorf("invalid --name %q: %w", nameOverride, err)
		}
	}

	prepared := make([]preparedArtifactFile, 0, len(files))
	for _, path := range files {
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("read %q: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%q is not a regular file", path)
		}
		if info.Size() == 0 {
			return nil, fmt.Errorf("%q is empty; release artifacts must be non-empty", path)
		}
		if info.Size() > maxArtifactBytes {
			return nil, fmt.Errorf("%q is %d bytes, exceeding the %d-byte (50 MiB) artifact limit", path, info.Size(), maxArtifactBytes)
		}
		name := nameOverride
		if name == "" {
			name = filepath.Base(path)
			if err = validateArtifactName(name); err != nil {
				return nil, fmt.Errorf("invalid artifact filename for %q: %w", path, err)
			}
		}
		prepared = append(prepared, preparedArtifactFile{path: path, name: name})
	}
	return prepared, nil
}

func validateArtifactName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("name must not be empty")
	}
	if name == "." || name == ".." {
		return errors.New("name must be a file name")
	}
	if !utf8.ValidString(name) {
		return errors.New("name must be valid UTF-8")
	}
	if len(name) > maxArtifactNameBytes {
		return fmt.Errorf("name exceeds %d bytes", maxArtifactNameBytes)
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return errors.New("name must not contain path separators or NUL bytes")
	}
	return nil
}

func readArtifactFile(path, name string) ([]byte, string, error) {
	//nolint:gosec // path is a user-supplied local file validated as a regular file.
	file, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxArtifactBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", errors.New("file is empty; release artifacts must be non-empty")
	}
	if len(data) > maxArtifactBytes {
		return nil, "", fmt.Errorf("file exceeds the %d-byte (50 MiB) artifact limit", maxArtifactBytes)
	}
	return data, detectArtifactMimeType(name, data), nil
}

func detectArtifactMimeType(name string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".gz", ".tgz":
		return "application/gzip"
	case ".tar":
		return "application/x-tar"
	case ".zip":
		return "application/zip"
	case ".zst", ".zstd":
		return "application/zstd"
	case ".xz":
		return "application/x-xz"
	case ".bz2":
		return "application/x-bzip2"
	case ".sha256", ".sha512", ".sig", ".asc":
		return "application/octet-stream"
	}
	if ext != "" {
		if detected := mime.TypeByExtension(ext); detected != "" {
			if mediaType, _, err := mime.ParseMediaType(detected); err == nil && mediaType != "" {
				return sanitizeArtifactMimeType(mediaType)
			}
		}
	}
	sniffed := http.DetectContentType(data)
	if mediaType, _, err := mime.ParseMediaType(sniffed); err == nil && mediaType != "" {
		return sanitizeArtifactMimeType(mediaType)
	}
	return "application/octet-stream"
}

func sanitizeArtifactMimeType(mimeType string) string {
	lower := strings.ToLower(strings.TrimSpace(mimeType))
	if lower == "" || lower == "*/*" || strings.HasPrefix(lower, "text/html") || strings.HasPrefix(lower, "application/xhtml") {
		return "application/octet-stream"
	}
	return lower
}

func validateUploadedArtifactBlob(blob *atproto.Blob, expectedSize int) (string, error) {
	if blob == nil {
		return "", errors.New("artifact upload omitted blob")
	}
	cid := artifactBlobCID(blob)
	if _, err := syntax.ParseCID(cid); err != nil {
		return "", fmt.Errorf("invalid uploaded artifact CID: %w", err)
	}
	if blob.Type != "blob" || blob.Size != int64(expectedSize) {
		return "", errors.New("artifact upload returned inconsistent blob metadata")
	}
	if strings.TrimSpace(blob.MimeType) == "" {
		return "", errors.New("artifact upload returned empty mimeType")
	}
	if strings.HasPrefix(strings.ToLower(blob.MimeType), "text/html") || strings.HasPrefix(strings.ToLower(blob.MimeType), "application/xhtml") {
		return "", fmt.Errorf("artifact upload returned disallowed mimeType %q", blob.MimeType)
	}
	return cid, nil
}

func isValidGitOID(oid string) bool {
	if len(oid) != 40 && len(oid) != 64 {
		return false
	}
	for i := range len(oid) {
		c := oid[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}
