package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

const (
	maxRecordHistoryPages = 100
	attestationSkewWindow = 24 * time.Hour
)

// RecordProbeOptions configures destination policy for direct record reads.
type RecordProbeOptions struct {
	PublicOnly bool
}

// RecordHistoryOptions configures RecordHistory reads.
type RecordHistoryOptions struct {
	IncludeValues bool
	PublicOnly    bool
}

type recordHostEndpoint struct {
	kind string // "knot" or "pds"
	host string // hostname:port for knot, full URL for pds
	url  string // full https://... origin
}

// GetRecord fetches an ATProto record by AT-URI, auto-routing repository DIDs
// to their Knot and account DIDs to their PDS.
func (s *Service) GetRecord(ctx context.Context, rawURI string, opts ...RecordProbeOptions) (*RecordResult, error) {
	var options RecordProbeOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	atURI, err := syntax.ParseATURI(strings.TrimSpace(rawURI))
	if err != nil {
		return nil, fmt.Errorf("invalid AT-URI %q: %w", rawURI, err)
	}
	did := atURI.Authority().String()
	if _, didErr := syntax.ParseDID(did); didErr != nil {
		return nil, fmt.Errorf("record URI authority must be a DID, got %q", did)
	}
	endpoint, err := s.resolveRecordHost(ctx, did)
	if err != nil {
		return nil, err
	}
	output, err := s.getRecordFromHost(ctx, endpoint, did, atURI.Collection().String(), atURI.RecordKey().String(), options.PublicOnly)
	if err != nil {
		return nil, err
	}
	rawVal, err := json.Marshal(output.Value)
	if err != nil {
		return nil, err
	}
	cidStr := ""
	if output.CID != nil {
		cidStr = output.CID.String()
	}
	return &RecordResult{
		URI:      output.URI,
		CID:      cidStr,
		HostKind: endpoint.kind,
		Host:     endpoint.url,
		Value:    rawVal,
	}, nil
}

// ListRecords lists one page of records from a DID's Knot (for repo DIDs) or PDS
// (for account DIDs).
func (s *Service) ListRecords(ctx context.Context, didOrHandle, collection string, limit int, cursor string, opts ...RecordProbeOptions) (*RecordListResult, error) {
	var options RecordProbeOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	if _, err := syntax.ParseNSID(strings.TrimSpace(collection)); err != nil {
		return nil, fmt.Errorf("invalid collection NSID %q: %w", collection, err)
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		return nil, errors.New("record list limit must be between 1 and 100")
	}
	did, ident, err := s.resolveRecordAuthority(ctx, didOrHandle)
	if err != nil {
		return nil, err
	}
	endpoint, err := recordHostFromIdentity(did, ident)
	if err != nil {
		return nil, err
	}
	page, err := s.listRecordsFromHost(ctx, endpoint, did, strings.TrimSpace(collection), atproto.ListRecordsOpts{
		Limit:  int64(limit),
		Cursor: cursor,
	}, options.PublicOnly)
	if err != nil {
		return nil, err
	}
	items := make([]RecordResult, 0, len(page.Records))
	for _, rec := range page.Records {
		rawVal, marshalErr := json.Marshal(rec.Value)
		if marshalErr != nil {
			rawVal = json.RawMessage("null")
		}
		items = append(items, RecordResult{
			URI:      rec.URI,
			CID:      rec.CID,
			HostKind: endpoint.kind,
			Host:     endpoint.url,
			Value:    rawVal,
		})
	}
	return &RecordListResult{
		DID:        did,
		Collection: strings.TrimSpace(collection),
		HostKind:   endpoint.kind,
		Host:       endpoint.url,
		Items:      items,
		Cursor:     stringValue(page.Cursor),
	}, nil
}

// RecordHistory lists every Knot version of a record (oldest first), optionally
// fetching each version's JSON value, and verifies each version against the
// editor's PDS org.tangled.graph.attestation records.
func (s *Service) RecordHistory(ctx context.Context, rawURI string, opts ...RecordHistoryOptions) (*RecordHistoryResult, error) {
	var options RecordHistoryOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	atURI, err := syntax.ParseATURI(strings.TrimSpace(rawURI))
	if err != nil {
		return nil, fmt.Errorf("invalid AT-URI %q: %w", rawURI, err)
	}
	did := atURI.Authority().String()
	if _, didErr := syntax.ParseDID(did); didErr != nil {
		return nil, fmt.Errorf("record URI authority must be a DID, got %q", did)
	}
	endpoint, err := s.resolveRecordHost(ctx, did)
	if err != nil {
		return nil, err
	}
	if endpoint.kind != "knot" {
		return nil, fmt.Errorf("%s lives on a PDS, which does not retain Knot record version history", atURI.String())
	}
	client := s.knotProbeClient(endpoint.host, options.PublicOnly)
	versions, err := collectAllRecordVersions(ctx, client, atURI.String())
	if err != nil {
		return nil, err
	}
	// ListRecordVersions queries in desc order; reverse to oldest-first.
	slices.Reverse(versions)

	attestations, unread := s.loadEditorAttestations(ctx, atURI.String(), versions, options.PublicOnly)
	entries, err := buildRecordHistoryEntries(ctx, client, atURI.String(), versions, attestations, options.IncludeValues)
	if err != nil {
		return nil, err
	}
	return &RecordHistoryResult{
		URI:           atURI.String(),
		Host:          endpoint.url,
		Versions:      entries,
		UnreadEditors: unread,
	}, nil
}

func (s *Service) resolveRecordAuthority(ctx context.Context, raw string) (string, *identity.Identity, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	if trimmed == "" {
		return "", nil, errors.New("DID or handle is required")
	}
	if strings.HasPrefix(trimmed, "did:") {
		if _, err := syntax.ParseDID(trimmed); err != nil {
			return "", nil, fmt.Errorf("invalid DID %q: %w", trimmed, err)
		}
		ident, err := s.resolver.ResolveDID(ctx, trimmed)
		if err != nil {
			return "", nil, err
		}
		return ident.DID.String(), ident, nil
	}
	ident, err := s.resolver.ResolveHandle(ctx, trimmed)
	if err != nil {
		return "", nil, err
	}
	return ident.DID.String(), ident, nil
}

func (s *Service) resolveRecordHost(ctx context.Context, did string) (recordHostEndpoint, error) {
	ident, err := s.resolver.ResolveDID(ctx, did)
	if err != nil {
		return recordHostEndpoint{}, err
	}
	return recordHostFromIdentity(did, ident)
}

func recordHostFromIdentity(did string, ident *identity.Identity) (recordHostEndpoint, error) {
	if ident == nil {
		return recordHostEndpoint{}, fmt.Errorf("%q could not be resolved", did)
	}
	if svc, ok := ident.Services["tangled_knot"]; ok && svc.Type == "TangledKnot" && svc.URL != "" {
		endpoint, err := parseKnotServiceEndpoint(svc.URL)
		if err != nil {
			return recordHostEndpoint{}, err
		}
		return recordHostEndpoint{
			kind: "knot",
			host: endpoint.Authority,
			url:  "https://" + endpoint.Authority,
		}, nil
	}
	if svc, ok := ident.Services["atproto_pds"]; ok && svc.Type == "AtprotoPersonalDataServer" && svc.URL != "" {
		trimmed := strings.TrimRight(svc.URL, "/")
		return recordHostEndpoint{
			kind: "pds",
			host: trimmed,
			url:  trimmed,
		}, nil
	}
	return recordHostEndpoint{}, fmt.Errorf("%q DID document names neither a knot nor a PDS", did)
}

func (s *Service) getRecordFromHost(ctx context.Context, endpoint recordHostEndpoint, repo, collection, rkey string, publicOnly bool) (*atproto.GetRecordOutput, error) {
	if endpoint.kind == "knot" {
		client := s.knotProbeClient(endpoint.host, publicOnly)
		return client.GetRecord(ctx, repo, collection, rkey)
	}
	pds, err := s.recordPDSClient(ctx, repo, endpoint.url, publicOnly)
	if err != nil {
		return nil, err
	}
	return pds.GetRecord(ctx, repo, collection, rkey)
}

func (s *Service) listRecordsFromHost(ctx context.Context, endpoint recordHostEndpoint, repo, collection string, opts atproto.ListRecordsOpts, publicOnly bool) (*atproto.ListRecordsOutput, error) {
	if endpoint.kind == "knot" {
		client := s.knotProbeClient(endpoint.host, publicOnly)
		return client.ListRecords(ctx, repo, collection, opts)
	}
	pds, err := s.recordPDSClient(ctx, repo, endpoint.url, publicOnly)
	if err != nil {
		return nil, err
	}
	return pds.ListRecords(ctx, repo, collection, opts)
}

func (s *Service) recordPDSClient(ctx context.Context, did, pdsURL string, publicOnly bool) (pdsClient, error) {
	if publicOnly && !isApprovedPrivateEndpoint(pdsURL, os.Getenv("TG_KNOT_ALLOW_PRIVATE")) {
		u, err := url.Parse(pdsURL)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, fmt.Errorf("restricted record read requires an https PDS origin, got %q", pdsURL)
		}
		return atproto.NewPublic(pdsURL, atproto.NewPublicHTTPClient(s.requestTimeout())), nil
	}
	pds, _, err := s.sessions.PublicPDS(ctx, did)
	return pds, err
}

func collectAllRecordVersions(ctx context.Context, client knotClient, uri string) ([]knot.RecordVersion, error) {
	var all []knot.RecordVersion
	seenCursors := make(map[string]bool)
	cursor := ""
	for range maxRecordHistoryPages {
		page, err := client.ListRecordVersions(ctx, uri, cursor)
		if err != nil {
			return nil, err
		}
		if page == nil {
			return all, nil
		}
		all = append(all, page.Versions...)
		if page.Cursor == "" || len(page.Versions) == 0 {
			return all, nil
		}
		if seenCursors[page.Cursor] {
			return nil, fmt.Errorf("record history pagination repeated cursor %q", page.Cursor)
		}
		seenCursors[page.Cursor] = true
		cursor = page.Cursor
	}
	return nil, fmt.Errorf("record history exceeded %d pages", maxRecordHistoryPages)
}

type parsedAttestation struct {
	URI        string
	Editor     string
	SubjectURI string
	SubjectCID string
	Change     string
	CreatedAt  time.Time
}

func (s *Service) loadEditorAttestations(
	ctx context.Context,
	uri string,
	versions []knot.RecordVersion,
	publicOnly bool,
) ([]parsedAttestation, []RecordHistoryUnread) {
	if len(versions) == 0 {
		return nil, nil
	}
	oldest := oldestVersionTime(versions)
	editors := uniqueVersionEditors(versions)
	var found []parsedAttestation
	var unread []RecordHistoryUnread
	for _, editor := range editors {
		items, err := s.listEditorAttestationsForURI(ctx, editor, uri, oldest, publicOnly)
		if err != nil {
			unread = append(unread, RecordHistoryUnread{Editor: editor, Error: err.Error()})
			continue
		}
		found = append(found, items...)
	}
	return found, unread
}

func oldestVersionTime(versions []knot.RecordVersion) time.Time {
	var oldest time.Time
	for _, v := range versions {
		parsed, err := time.Parse(time.RFC3339Nano, v.CreatedAt)
		if err != nil {
			continue
		}
		if oldest.IsZero() || parsed.Before(oldest) {
			oldest = parsed
		}
	}
	if !oldest.IsZero() {
		oldest = oldest.Add(-attestationSkewWindow)
	}
	return oldest
}

func uniqueVersionEditors(versions []knot.RecordVersion) []string {
	seen := make(map[string]bool)
	var editors []string
	for _, v := range versions {
		if v.Editor != "" && !seen[v.Editor] {
			seen[v.Editor] = true
			editors = append(editors, v.Editor)
		}
	}
	slices.Sort(editors)
	return editors
}

func (s *Service) listEditorAttestationsForURI(
	ctx context.Context,
	editor, targetURI string,
	cutoff time.Time,
	publicOnly bool,
) ([]parsedAttestation, error) {
	pdsURL, err := s.resolver.ResolvePDS(ctx, editor)
	if err != nil {
		return nil, err
	}
	pds, err := s.recordPDSClient(ctx, editor, pdsURL, publicOnly)
	if err != nil {
		return nil, err
	}
	var matches []parsedAttestation
	seenCursors := make(map[string]bool)
	cursor := ""
	for range maxRecordHistoryPages {
		page, pageErr := pds.ListRecords(ctx, editor, tangled.AttestationCollection, atproto.ListRecordsOpts{
			Limit:  100,
			Cursor: cursor,
		})
		if pageErr != nil {
			return nil, pageErr
		}
		pageMatches, oldestOnPage := filterAttestationPage(editor, targetURI, page.Records)
		matches = append(matches, pageMatches...)
		if !cutoff.IsZero() && !oldestOnPage.IsZero() && oldestOnPage.Before(cutoff) {
			return matches, nil
		}
		nextCursor, done, cursorErr := nextPaginationCursor(page.Cursor, len(page.Records), seenCursors, "attestation")
		if cursorErr != nil {
			return nil, cursorErr
		}
		if done {
			return matches, nil
		}
		cursor = nextCursor
	}
	return matches, nil
}

func filterAttestationPage(editor, targetURI string, records []atproto.RecordItem) ([]parsedAttestation, time.Time) {
	var matches []parsedAttestation
	var oldest time.Time
	for _, rec := range records {
		att, ok := decodeAttestationRecord(editor, rec)
		if !ok {
			continue
		}
		if !att.CreatedAt.IsZero() {
			oldest = att.CreatedAt
		}
		if att.SubjectURI == targetURI {
			matches = append(matches, att)
		}
	}
	return matches, oldest
}

func decodeAttestationRecord(editor string, rec atproto.RecordItem) (parsedAttestation, bool) {
	raw, err := json.Marshal(rec.Value)
	if err != nil {
		return parsedAttestation{}, false
	}
	var body struct {
		Subject struct {
			URI string `json:"uri"`
			CID string `json:"cid"`
		} `json:"subject"`
		Change    string `json:"change"`
		CreatedAt string `json:"createdAt"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return parsedAttestation{}, false
	}
	if body.Subject.URI == "" || body.Subject.CID == "" {
		return parsedAttestation{}, false
	}
	createdAt, _ := time.Parse(time.RFC3339Nano, body.CreatedAt)
	return parsedAttestation{
		URI:        rec.URI,
		Editor:     editor,
		SubjectURI: body.Subject.URI,
		SubjectCID: body.Subject.CID,
		Change:     body.Change,
		CreatedAt:  createdAt,
	}, true
}

func buildRecordHistoryEntries(
	ctx context.Context,
	client knotClient,
	uri string,
	versions []knot.RecordVersion,
	attestations []parsedAttestation,
	includeValues bool,
) ([]RecordHistoryEntry, error) {
	entries := make([]RecordHistoryEntry, 0, len(versions))
	for _, version := range versions {
		entry := RecordHistoryEntry{
			ChangeID:  version.ChangeID,
			Editor:    version.Editor,
			CreatedAt: version.CreatedAt,
			CID:       version.CID,
			Deleted:   version.CID == "",
		}
		if includeValues && version.CID != "" {
			raw, err := client.GetRecordVersion(ctx, uri, version.CID)
			if err != nil {
				return nil, err
			}
			entry.Value = raw
		}
		if att := matchVersionAttestation(version, attestations); att != nil {
			entry.Attested = true
			entry.AttestationURI = att.URI
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func matchVersionAttestation(version knot.RecordVersion, attestations []parsedAttestation) *parsedAttestation {
	var cidFallback *parsedAttestation
	for i := range attestations {
		att := &attestations[i]
		if att.Editor != version.Editor {
			continue
		}
		if att.Change != "" && att.Change == version.ChangeID {
			return att
		}
		if cidFallback == nil && version.CID != "" && att.SubjectCID == version.CID {
			cidFallback = att
		}
	}
	return cidFallback
}
