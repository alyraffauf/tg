package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

// TicketKind identifies whether a ticket argument refers to an issue or a pull
// request.
type TicketKind string

const (
	TicketKindIssue TicketKind = "issue"
	TicketKindPull  TicketKind = "pull"
)

func (k TicketKind) noun() string {
	switch k {
	case TicketKindIssue:
		return "issue"
	case TicketKindPull:
		return "pull request"
	}
	return "ticket"
}

func (k TicketKind) pathSegment() string {
	switch k {
	case TicketKindIssue:
		return "issues"
	case TicketKindPull:
		return "pulls"
	}
	return ""
}

// TicketRef is a parsed issue or pull request reference. Target is non-nil when
// the input embedded a repository via a Tangled web URL or AT URI.
type TicketRef struct {
	Target *Target
	Rkey   string
}

// ParseTicketRef parses an issue or pull request argument from a plain record
// key (with optional leading '#'), a Tangled web URL, or an
// org.tangled.track.ticket AT URI.
func ParseTicketRef(raw string, kind TicketKind) (TicketRef, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return TicketRef{}, fmt.Errorf("expected %s record key, Tangled URL, or at:// URI", kind.noun())
	}
	if hasATURIPrefix(trimmed) {
		return parseTicketATURI(trimmed, kind)
	}
	if strings.Contains(trimmed, "://") {
		return parseTicketWebURL(trimmed, kind)
	}
	rkey := strings.TrimPrefix(trimmed, "#")
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return TicketRef{}, fmt.Errorf("invalid %s reference %q: expected a record key, Tangled URL, or at:// URI", kind.noun(), trimmed)
	}
	return TicketRef{Rkey: rkey}, nil
}

func hasATURIPrefix(raw string) bool {
	return len(raw) >= len("at://") && strings.EqualFold(raw[:len("at://")], "at://")
}

func parseTicketATURI(raw string, kind TicketKind) (TicketRef, error) {
	aturi, err := syntax.ParseATURI(raw)
	if err != nil {
		return TicketRef{}, fmt.Errorf("invalid %s AT URI %q: %w", kind.noun(), raw, err)
	}
	did, err := aturi.Authority().AsDID()
	if err != nil {
		return TicketRef{}, fmt.Errorf("%s AT URI %q must use a repository DID", kind.noun(), raw)
	}
	collection := aturi.Collection().String()
	if collection == "" {
		return TicketRef{}, fmt.Errorf("AT URI %q is missing the %s collection", raw, tangled.IssueCollection)
	}
	if collection != tangled.IssueCollection {
		return TicketRef{}, fmt.Errorf("AT URI %q has collection %q, expected %s", raw, collection, tangled.IssueCollection)
	}
	rkey := aturi.RecordKey().String()
	if rkey == "" {
		return TicketRef{}, fmt.Errorf("AT URI %q is missing a record key", raw)
	}
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return TicketRef{}, fmt.Errorf("AT URI %q has invalid record key %q: %w", raw, rkey, err)
	}
	target := Target{RepoDID: did.String()}
	return TicketRef{Target: &target, Rkey: rkey}, nil
}

func parseTicketWebURL(raw string, kind TicketKind) (TicketRef, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		// Omit the raw URL from parse errors because it may contain userinfo credentials.
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Err != nil {
			return TicketRef{}, fmt.Errorf("invalid %s URL: %w", kind.noun(), urlErr.Err)
		}
		return TicketRef{}, fmt.Errorf("invalid %s URL", kind.noun())
	}
	if err = validateTicketWebURLAuthority(parsed, kind); err != nil {
		return TicketRef{}, err
	}
	safeURL := parsed.Redacted()
	segments, err := splitTicketWebURLPath(parsed, safeURL, kind)
	if err != nil {
		return TicketRef{}, err
	}
	if len(segments) >= 4 && isTicketPathKind(segments[1]) && isTicketPathKind(segments[2]) {
		if _, err := syntax.ParseDID(segments[0]); err == nil {
			return TicketRef{}, fmt.Errorf("ambiguous DID URL %q; pass an at:// URI instead", safeURL)
		}
	}
	if len(segments) >= 4 && isTicketPathKind(segments[2]) {
		return parseNamedTicketURL(safeURL, segments[0], segments[1], segments[2], segments[3], kind)
	}
	if len(segments) >= 3 && isTicketPathKind(segments[1]) {
		return parseDIDTicketURL(safeURL, segments[0], segments[1], segments[2], kind)
	}
	return TicketRef{}, fmt.Errorf("URL %q does not point to a Tangled %s", safeURL, kind.noun())
}

func validateTicketWebURLAuthority(parsed *url.URL, kind TicketKind) error {
	if parsed.User != nil {
		return fmt.Errorf("invalid %s URL: userinfo is not allowed", kind.noun())
	}
	safeURL := parsed.Redacted()
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return fmt.Errorf("unsupported URL scheme %q in %q; expected https://, http://, or at://", parsed.Scheme, safeURL)
	}
	if parsed.Hostname() == "" {
		return fmt.Errorf("invalid %s URL %q: missing host", kind.noun(), safeURL)
	}
	if port := parsed.Port(); port != "" {
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 1 || portNumber > 65535 {
			return fmt.Errorf("invalid %s URL %q: invalid port %q", kind.noun(), safeURL, port)
		}
	}
	return nil
}

func splitTicketWebURLPath(parsed *url.URL, raw string, kind TicketKind) ([]string, error) {
	escaped := strings.TrimPrefix(parsed.EscapedPath(), "/")
	escaped = strings.TrimSuffix(escaped, "/")
	if escaped == "" {
		return nil, fmt.Errorf("URL %q does not point to a Tangled %s", raw, kind.noun())
	}
	rawSegments := strings.Split(escaped, "/")
	segments := make([]string, len(rawSegments))
	for i, seg := range rawSegments {
		if seg == "" {
			return nil, fmt.Errorf("URL %q does not point to a Tangled %s", raw, kind.noun())
		}
		decoded, err := url.PathUnescape(seg)
		if err != nil {
			return nil, fmt.Errorf("invalid %s URL %q: %w", kind.noun(), raw, err)
		}
		segments[i] = decoded
	}
	return segments, nil
}

func isTicketPathKind(segment string) bool {
	return segment == "issues" || segment == "pulls"
}

func checkTicketURLKind(raw, pathKind string, kind TicketKind) error {
	if pathKind == kind.pathSegment() {
		return nil
	}
	if pathKind == "issues" {
		return fmt.Errorf("URL %q points to an issue, not a %s", raw, kind.noun())
	}
	return fmt.Errorf("URL %q points to a pull request, not an %s", raw, kind.noun())
}

func parseNamedTicketURL(raw, rawOwner, repoName, pathKind, rkey string, kind TicketKind) (TicketRef, error) {
	owner, ok := parseNamedTicketOwner(rawOwner)
	if !ok {
		return TicketRef{}, fmt.Errorf("URL %q has invalid repository owner %q", raw, rawOwner)
	}
	if _, err := syntax.ParseRecordKey(repoName); err != nil {
		return TicketRef{}, fmt.Errorf("URL %q has invalid repository name %q", raw, repoName)
	}
	if err := checkTicketURLKind(raw, pathKind, kind); err != nil {
		return TicketRef{}, err
	}
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return TicketRef{}, fmt.Errorf("URL %q has invalid %s record key %q: %w", raw, kind.noun(), rkey, err)
	}
	target := Target{Handle: owner, Repo: repoName}
	return TicketRef{Target: &target, Rkey: rkey}, nil
}

func parseDIDTicketURL(raw, rawDID, pathKind, rkey string, kind TicketKind) (TicketRef, error) {
	did, err := syntax.ParseDID(rawDID)
	if err != nil {
		return TicketRef{}, fmt.Errorf("URL %q does not point to a Tangled %s", raw, kind.noun())
	}
	if err := checkTicketURLKind(raw, pathKind, kind); err != nil {
		return TicketRef{}, err
	}
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return TicketRef{}, fmt.Errorf("URL %q has invalid %s record key %q: %w", raw, kind.noun(), rkey, err)
	}
	target := Target{RepoDID: did.String()}
	return TicketRef{Target: &target, Rkey: rkey}, nil
}

func parseNamedTicketOwner(rawOwner string) (string, bool) {
	if handle, ok := strings.CutPrefix(rawOwner, "@"); ok {
		_, err := syntax.ParseHandle(handle)
		return handle, err == nil
	}
	if _, err := syntax.ParseDID(rawOwner); err == nil {
		return rawOwner, true
	}
	_, err := syntax.ParseHandle(rawOwner)
	return rawOwner, err == nil
}

// ResolveTicketRef parses an issue or pull request reference, resolves its
// repository target from repoFlag, rawArg, or the current Git checkout, and
// rejects conflicts when both repoFlag and rawArg name different repositories.
func (s *Service) ResolveTicketRef(ctx context.Context, repoFlag, rawArg string, kind TicketKind) (Target, string, error) {
	target, rkey, err := s.ResolveOptionalTicketRef(ctx, repoFlag, rawArg, kind)
	if err != nil {
		return Target{}, "", err
	}
	if target != nil {
		return *target, rkey, nil
	}
	detected, err := s.TargetFromCWD(ctx)
	if err != nil {
		return Target{}, "", err
	}
	return detected, rkey, nil
}

// ResolveOptionalTicketRef parses an issue or pull request reference and
// reconciles any embedded repository with repoFlag. The returned Target is nil
// when neither repoFlag nor rawArg specifies a repository.
func (s *Service) ResolveOptionalTicketRef(ctx context.Context, repoFlag, rawArg string, kind TicketKind) (*Target, string, error) {
	return resolveOptionalTicketRefWith(ctx, repoFlag, rawArg, kind, s.reconcileTicketTargets)
}

// ResolveTicketRefOffline parses an issue or pull request reference without a
// live Service, checking literal repository equality when both repoFlag and
// rawArg name repositories and falling back to detectCWD when neither does.
func ResolveTicketRefOffline(
	ctx context.Context,
	repoFlag, rawArg string,
	kind TicketKind,
	detectCWD func(context.Context) (Target, error),
) (Target, string, error) {
	target, rkey, err := resolveOptionalTicketRefWith(ctx, repoFlag, rawArg, kind, func(_ context.Context, explicit, embedded Target, k TicketKind) (Target, error) {
		if sameTargetLiteral(explicit, embedded) {
			return explicit, nil
		}
		return Target{}, conflictingTicketRepoError(explicit, embedded, k)
	})
	if err != nil {
		return Target{}, "", err
	}
	if target != nil {
		return *target, rkey, nil
	}
	if detectCWD == nil {
		return Target{}, "", errors.New("repository target is required")
	}
	detected, err := detectCWD(ctx)
	if err != nil {
		return Target{}, "", err
	}
	return detected, rkey, nil
}

func resolveOptionalTicketRefWith(
	ctx context.Context,
	repoFlag, rawArg string,
	kind TicketKind,
	reconcile func(context.Context, Target, Target, TicketKind) (Target, error),
) (*Target, string, error) {
	ref, err := ParseTicketRef(rawArg, kind)
	if err != nil {
		return nil, "", err
	}
	if repoFlag == "" {
		return ref.Target, ref.Rkey, nil
	}
	explicit, err := ParseTarget(repoFlag)
	if err != nil {
		return nil, "", err
	}
	if ref.Target != nil {
		reconciled, matchErr := reconcile(ctx, explicit, *ref.Target, kind)
		if matchErr != nil {
			return nil, "", matchErr
		}
		return &reconciled, ref.Rkey, nil
	}
	return &explicit, ref.Rkey, nil
}

func sameTargetLiteral(a, b Target) bool {
	if a.RepoDID != "" || b.RepoDID != "" {
		return a.RepoDID != "" && a.RepoDID == b.RepoDID
	}
	if !strings.EqualFold(a.Repo, b.Repo) {
		return false
	}
	_, aIsDID := syntax.ParseDID(a.Handle)
	_, bIsDID := syntax.ParseDID(b.Handle)
	if aIsDID == nil || bIsDID == nil {
		return a.Handle == b.Handle
	}
	return strings.EqualFold(a.Handle, b.Handle)
}

func (s *Service) reconcileTicketTargets(ctx context.Context, explicit, embedded Target, kind TicketKind) (Target, error) {
	if sameTargetLiteral(explicit, embedded) {
		return explicit, nil
	}
	if explicit.RepoDID != "" && embedded.RepoDID != "" {
		return Target{}, conflictingTicketRepoError(explicit, embedded, kind)
	}
	if explicit.RepoDID == "" && embedded.RepoDID == "" {
		if err := s.verifyNamedTargetsMatch(ctx, explicit, embedded, kind); err != nil {
			return Target{}, err
		}
		return explicit, nil
	}
	var named Target
	var wantDID string
	if explicit.RepoDID != "" {
		wantDID = explicit.RepoDID
		named = embedded
	} else {
		wantDID = embedded.RepoDID
		named = explicit
	}
	if err := s.verifyNamedMatchesRepoDID(ctx, explicit, embedded, named, wantDID, kind); err != nil {
		return Target{}, err
	}
	pinned := explicit
	pinned.RepoDID = wantDID
	return pinned, nil
}

func (s *Service) verifyNamedMatchesRepoDID(ctx context.Context, explicit, embedded, named Target, wantDID string, kind TicketKind) error {
	if s.readVia == "knot" {
		repo, err := s.resolveRepo(ctx, Target{RepoDID: wantDID})
		if err != nil {
			return fmt.Errorf("verify repository %q against %s repository %q: %w", explicit.String(), kind.noun(), embedded.String(), err)
		}
		namedOwner, err := s.targetOwnerDID(ctx, named)
		if err != nil {
			return fmt.Errorf("verify repository %q against %s repository %q: %w", explicit.String(), kind.noun(), embedded.String(), err)
		}
		if repo.OwnerDID != namedOwner || !strings.EqualFold(stringValue(repo.Value.Name), named.Repo) {
			return conflictingTicketRepoError(explicit, embedded, kind)
		}
		return nil
	}
	resolvedDID, err := s.repoDID(ctx, named)
	if err != nil {
		return fmt.Errorf("verify repository %q against %s repository %q: %w", explicit.String(), kind.noun(), embedded.String(), err)
	}
	if resolvedDID != wantDID {
		return conflictingTicketRepoError(explicit, embedded, kind)
	}
	return nil
}

func (s *Service) verifyNamedTargetsMatch(ctx context.Context, explicit, embedded Target, kind TicketKind) error {
	if !strings.EqualFold(explicit.Repo, embedded.Repo) {
		return conflictingTicketRepoError(explicit, embedded, kind)
	}
	_, explicitIsDID := syntax.ParseDID(explicit.Handle)
	_, embeddedIsDID := syntax.ParseDID(embedded.Handle)
	if explicitIsDID == nil && embeddedIsDID == nil {
		return conflictingTicketRepoError(explicit, embedded, kind)
	}
	explicitOwner, err := s.targetOwnerDID(ctx, explicit)
	if err != nil {
		return fmt.Errorf("verify repository %q against %s repository %q: %w", explicit.String(), kind.noun(), embedded.String(), err)
	}
	embeddedOwner, err := s.targetOwnerDID(ctx, embedded)
	if err != nil {
		return fmt.Errorf("verify repository %q against %s repository %q: %w", explicit.String(), kind.noun(), embedded.String(), err)
	}
	if explicitOwner != embeddedOwner {
		return conflictingTicketRepoError(explicit, embedded, kind)
	}
	return nil
}

func conflictingTicketRepoError(explicit, embedded Target, kind TicketKind) error {
	return fmt.Errorf("repository %q conflicts with %s repository %q", explicit.String(), kind.noun(), embedded.String())
}
