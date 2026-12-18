package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	comatproto "github.com/bluesky-social/indigo/api/atproto"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/tangled"
)

// ReactionOption describes one emoji supported by org.tangled.feed.reaction.
type ReactionOption struct {
	Emoji string
	Name  string
}

var supportedReactions = []ReactionOption{
	{Emoji: "👍", Name: "thumbs_up"},
	{Emoji: "👎", Name: "thumbs_down"},
	{Emoji: "😆", Name: "laugh"},
	{Emoji: "🎉", Name: "hooray"},
	{Emoji: "🫤", Name: "confused"},
	{Emoji: "❤️", Name: "heart"},
	{Emoji: "🚀", Name: "rocket"},
	{Emoji: "👀", Name: "eyes"},
}

var reactionLookup = map[string]string{
	"👍":           "👍",
	"thumbs_up":   "👍",
	"thumbs-up":   "👍",
	"+1":          "👍",
	"👎":           "👎",
	"thumbs_down": "👎",
	"thumbs-down": "👎",
	"-1":          "👎",
	"😆":           "😆",
	"laugh":       "😆",
	"🎉":           "🎉",
	"hooray":      "🎉",
	"tada":        "🎉",
	"🫤":           "🫤",
	"confused":    "🫤",
	"❤️":          "❤️",
	"❤":           "❤️",
	"heart":       "❤️",
	"🚀":           "🚀",
	"rocket":      "🚀",
	"👀":           "👀",
	"eyes":        "👀",
}

// SupportedReactions returns the emoji reactions accepted by Tangled.
func SupportedReactions() []ReactionOption {
	out := make([]ReactionOption, len(supportedReactions))
	copy(out, supportedReactions)
	return out
}

// ParseReaction normalizes an emoji or reaction name to its canonical
// org.tangled.feed.reaction enum value.
func ParseReaction(raw string) (string, error) {
	if emoji, ok := parseReactionOptional(raw); ok {
		return emoji, nil
	}
	return "", fmt.Errorf("unsupported reaction %q; expected one of %s", strings.TrimSpace(raw), supportedReactionSummary())
}

func parseReactionOptional(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if emoji, ok := reactionLookup[trimmed]; ok {
		return emoji, true
	}
	emoji, ok := reactionLookup[strings.ToLower(trimmed)]
	return emoji, ok
}

func supportedReactionSummary() string {
	parts := make([]string, 0, len(supportedReactions))
	for _, opt := range supportedReactions {
		parts = append(parts, opt.Emoji+" ("+opt.Name+")")
	}
	return strings.Join(parts, ", ")
}

// ReactionTargetImpliesRepo reports whether raw carries its own repository
// identifier (an at:// URI or an HTTP(S) URL).
func ReactionTargetImpliesRepo(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return strings.HasPrefix(trimmed, "at://") || isHTTPURL(trimmed)
}

// CreateReactionInput identifies the reaction and the ticket or comment it targets.
type CreateReactionInput struct {
	Reaction string
	Ticket   string
	Comment  string
}

// DeleteReactionInput identifies a reaction to remove either directly by record
// key / at:// URI, or by emoji/name together with a target ticket or comment.
type DeleteReactionInput struct {
	Reaction string
	Ticket   string
	Comment  string
}

type parsedRecordRef struct {
	target           Target
	hasTarget        bool
	collection       string
	rkey             string
	parentTicketRkey string
}

type standingRecord struct {
	uri   string
	cid   string
	value []byte
}

type verifiedReactionMatch struct {
	rkey string
	uri  string
	cid  string
}

// CreateReaction creates an emoji reaction on a ticket (issue or pull request)
// or comment in a repository with native knot social writes.
func (s *Service) CreateReaction(ctx context.Context, t Target, input CreateReactionInput) (*ReactionCreateResult, error) {
	emoji, err := ParseReaction(input.Reaction)
	if err != nil {
		return nil, err
	}
	ref, err := parseReactionTargetFlags(input.Ticket, input.Comment)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveReactionRepo(ctx, t, ref)
	if err != nil {
		return nil, err
	}
	subject, err := s.readVerifiedSubjectRecord(ctx, repo, ref)
	if err != nil {
		return nil, err
	}
	record := map[string]any{
		"$type": tangled.FeedReactionCollection,
		"subject": &comatproto.RepoStrongRef{
			LexiconTypeID: "com.atproto.repo.strongRef",
			Uri:           subject.uri,
			Cid:           subject.cid,
		},
		"reaction":  emoji,
		"createdAt": nowString(),
	}
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.createRecord", map[string]any{
		"collection": tangled.FeedReactionCollection,
		"record":     record,
	})
	if err != nil {
		return nil, err
	}
	return &ReactionCreateResult{
		Rkey:     extractRKey(receipt.URI),
		URI:      receipt.URI,
		CID:      receipt.CID,
		Subject:  subject.uri,
		Reaction: emoji,
		Warnings: warnings,
	}, nil
}

// DeleteReaction removes an emoji reaction either by reaction record key / at:// URI
// or by matching the active account's emoji reaction on a ticket or comment.
func (s *Service) DeleteReaction(ctx context.Context, t Target, input DeleteReactionInput) (*ReactionDeleteResult, error) {
	if input.Ticket != "" && strings.TrimSpace(input.Ticket) == "" {
		return nil, errors.New("--on must not be empty")
	}
	if input.Comment != "" && strings.TrimSpace(input.Comment) == "" {
		return nil, errors.New("--on-comment must not be empty")
	}
	ticket := strings.TrimSpace(input.Ticket)
	comment := strings.TrimSpace(input.Comment)
	if ticket != "" && comment != "" {
		return nil, errors.New("pass only one of --on or --on-comment")
	}
	if ticket != "" || comment != "" {
		return s.deleteReactionByTarget(ctx, t, input.Reaction, ticket, comment)
	}
	return s.deleteReactionByReference(ctx, t, input.Reaction)
}

func (s *Service) deleteReactionByReference(ctx context.Context, t Target, raw string) (*ReactionDeleteResult, error) {
	ref, err := parseReactionReference(raw)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveReactionRepo(ctx, t, ref)
	if err != nil {
		return nil, err
	}
	standing, err := s.readStandingRecord(ctx, repo, tangled.FeedReactionCollection, ref.rkey)
	if err != nil {
		return nil, err
	}
	warnings, err := s.deleteReactionRecord(ctx, repo, tangled.FeedReactionCollection, ref.rkey, standing.cid)
	if err != nil {
		return nil, err
	}
	return &ReactionDeleteResult{Rkey: ref.rkey, URI: standing.uri, Warnings: warnings}, nil
}

func (s *Service) deleteReactionByTarget(ctx context.Context, t Target, rawReaction, ticket, comment string) (*ReactionDeleteResult, error) {
	emoji, err := ParseReaction(rawReaction)
	if err != nil {
		return nil, err
	}
	if s.readVia == "knot" {
		return nil, errors.New("removing a reaction by emoji requires Bobbin (pass the reaction record key or at:// URI, or omit --via knot)")
	}
	ref, err := parseReactionTargetFlags(ticket, comment)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveReactionRepo(ctx, t, ref)
	if err != nil {
		return nil, err
	}
	if repo.IsPrivate() && s.readAuthModeValue() == tangled.ReadAuthNone {
		return nil, errors.New("removing a reaction by emoji on a private repository requires authenticated Bobbin reads (omit --anonymous / --read-auth none, or pass the reaction record key or at:// URI)")
	}
	subjectURI := "at://" + stringValue(repo.Value.RepoDid) + "/" + ref.collection + "/" + ref.rkey
	if ref.parentTicketRkey != "" {
		if _, err = s.readVerifiedSubjectRecord(ctx, repo, ref); err != nil {
			return nil, err
		}
	}
	pds, actor, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	match, err := s.resolveStandingActorReaction(ctx, repo, subjectURI, actor, emoji)
	if err != nil {
		return nil, err
	}
	warnings, err := s.deleteReactionRecordWithPDS(ctx, pds, repo, tangled.FeedReactionCollection, match.rkey, match.cid)
	if err != nil {
		return nil, err
	}
	return &ReactionDeleteResult{Rkey: match.rkey, URI: match.uri, Warnings: warnings}, nil
}

func (s *Service) resolveStandingActorReaction(ctx context.Context, repo *tangled.Repo, subjectURI, actor, emoji string) (verifiedReactionMatch, error) {
	repoDID := stringValue(repo.Value.RepoDid)
	candidates, err := s.findActorReactionRkeys(ctx, repoDID, subjectURI, actor, emoji)
	if err != nil {
		return verifiedReactionMatch{}, err
	}
	var matches []verifiedReactionMatch
	for _, rkey := range candidates {
		match, ok, verifyErr := s.verifyStandingReactionCandidate(ctx, repo, rkey, subjectURI, actor, emoji)
		if verifyErr != nil {
			return verifiedReactionMatch{}, verifyErr
		}
		if ok {
			matches = append(matches, match)
		}
	}
	if len(matches) == 0 {
		if repo.IsPrivate() {
			return verifiedReactionMatch{}, fmt.Errorf("no %s reaction by %s found on %s in Bobbin; for private repositories that are not mirrored or lack viewer auth, pass the reaction record key or at:// URI directly", emoji, actor, subjectURI)
		}
		return verifiedReactionMatch{}, fmt.Errorf("no %s reaction by %s found on %s", emoji, actor, subjectURI)
	}
	if len(matches) > 1 {
		return verifiedReactionMatch{}, fmt.Errorf("multiple %s reactions by %s found on %s; pass the reaction record key or at:// URI", emoji, actor, subjectURI)
	}
	return matches[0], nil
}

func (s *Service) findActorReactionRkeys(ctx context.Context, repoDID, subjectURI, actor, emoji string) ([]string, error) {
	reactions, err := s.appview.ListReactions(ctx, subjectURI)
	if err != nil {
		return nil, fmt.Errorf("list reactions on %s: %w", subjectURI, err)
	}
	seen := make(map[string]bool)
	var rkeys []string
	for _, item := range reactions {
		if item.Value.Reaction != emoji || item.Value.Editor != actor || item.Value.Subject.URI != subjectURI {
			continue
		}
		parsed, err := syntax.ParseATURI(item.URI)
		if err != nil {
			continue
		}
		rkey := parsed.RecordKey().String()
		if rkey == "" || parsed.Authority().String() != repoDID || parsed.Collection().String() != tangled.FeedReactionCollection {
			continue
		}
		if _, err := syntax.ParseRecordKey(rkey); err != nil || seen[rkey] {
			continue
		}
		seen[rkey] = true
		rkeys = append(rkeys, rkey)
	}
	return rkeys, nil
}

func (s *Service) verifyStandingReactionCandidate(ctx context.Context, repo *tangled.Repo, rkey, subjectURI, actor, emoji string) (verifiedReactionMatch, bool, error) {
	standing, err := s.readStandingRecord(ctx, repo, tangled.FeedReactionCollection, rkey)
	if err != nil {
		if isRecordNotFound(err) {
			return verifiedReactionMatch{}, false, nil
		}
		return verifiedReactionMatch{}, false, err
	}
	var value tangled.ReactionValue
	if err := json.Unmarshal(standing.value, &value); err != nil {
		return verifiedReactionMatch{}, false, err
	}
	if value.Subject.URI != subjectURI || value.Reaction != emoji || value.Editor != actor {
		return verifiedReactionMatch{}, false, nil
	}
	return verifiedReactionMatch{rkey: rkey, uri: standing.uri, cid: standing.cid}, true, nil
}

func (s *Service) readVerifiedSubjectRecord(ctx context.Context, repo *tangled.Repo, ref parsedRecordRef) (standingRecord, error) {
	standing, err := s.readStandingRecord(ctx, repo, ref.collection, ref.rkey)
	if err != nil {
		return standingRecord{}, err
	}
	if ref.parentTicketRkey != "" {
		wantParentURI := "at://" + stringValue(repo.Value.RepoDid) + "/" + tangled.IssueCollection + "/" + ref.parentTicketRkey
		if err := verifyCommentParentTicket(standing.value, ref.rkey, ref.parentTicketRkey, wantParentURI); err != nil {
			return standingRecord{}, err
		}
	}
	return standing, nil
}

func verifyCommentParentTicket(raw []byte, commentRkey, parentTicketRkey, wantParentURI string) error {
	var envelope struct {
		Subject struct {
			URI string `json:"uri"`
		} `json:"subject"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return err
	}
	if envelope.Subject.URI != wantParentURI {
		return fmt.Errorf("comment %q does not belong to ticket %q", commentRkey, parentTicketRkey)
	}
	return nil
}

func (s *Service) deleteReactionRecord(ctx context.Context, repo *tangled.Repo, collection, rkey, swapCID string) ([]string, error) {
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	return s.deleteReactionRecordWithPDS(ctx, pds, repo, collection, rkey, swapCID)
}

func (s *Service) deleteReactionRecordWithPDS(ctx context.Context, pds pdsClient, repo *tangled.Repo, collection, rkey, swapCID string) ([]string, error) {
	if repo.DeclarationURI != "" {
		if err := s.verifyRepositoryClaim(ctx, repo); err != nil {
			return nil, err
		}
	}
	if err := s.requireNative(ctx, repo); err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	const method = "com.atproto.repo.deleteRecord"
	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return nil, fmt.Errorf("authorize %s; renew OAuth grants with tg auth login if needed: %w", method, err)
	}
	input := map[string]any{
		"repo":       repoDID,
		"collection": collection,
		"rkey":       rkey,
		"swapRecord": swapCID,
	}
	if err := s.knot.New(repo.Value.Knot, token).Procedure(ctx, method, input, nil); err != nil {
		return nil, err
	}
	uri := "at://" + repoDID + "/" + collection + "/" + rkey
	return s.finishDelete(ctx, uri), nil
}

func (s *Service) finishDelete(ctx context.Context, uri string) []string {
	awaitCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
	defer cancel()
	if err := s.appview.AwaitRecord(awaitCtx, uri, ""); err != nil {
		return []string{fmt.Sprintf("deleted %s, but Bobbin has not confirmed deletion: %v", uri, err)}
	}
	return nil
}

func (s *Service) resolveReactionRepo(ctx context.Context, explicit Target, ref parsedRecordRef) (*tangled.Repo, error) {
	hasExplicit := explicit != (Target{})
	if !hasExplicit && !ref.hasTarget {
		return nil, errors.New("target repository is required; pass --repo or run inside a Tangled checkout")
	}
	primary := explicit
	if !hasExplicit {
		primary = ref.target
	}
	repo, err := s.resolveNativeSocialRepo(ctx, primary)
	if err != nil {
		return nil, err
	}
	if hasExplicit && ref.hasTarget {
		if err := s.verifyReactionRepoMatch(ctx, repo, ref.target); err != nil {
			return nil, err
		}
	}
	return repo, nil
}

func (s *Service) verifyReactionRepoMatch(ctx context.Context, repo *tangled.Repo, refTarget Target) error {
	repoDID := stringValue(repo.Value.RepoDid)
	if refTarget.RepoDID != "" {
		if refTarget.RepoDID != repoDID {
			return errors.New("target repository does not match the subject's repository")
		}
		return nil
	}
	refRepo, err := s.resolveRepo(ctx, refTarget)
	if err != nil {
		return err
	}
	if stringValue(refRepo.Value.RepoDid) != repoDID {
		return errors.New("target repository does not match the subject's repository")
	}
	return nil
}

func (s *Service) readStandingRecord(ctx context.Context, repo *tangled.Repo, collection, rkey string) (standingRecord, error) {
	repoDID := stringValue(repo.Value.RepoDid)
	expectedURI := "at://" + repoDID + "/" + collection + "/" + rkey
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return standingRecord{}, err
	}
	found, err := reader.GetRecord(ctx, repoDID, collection, rkey)
	if err != nil {
		return standingRecord{}, err
	}
	if found.URI != expectedURI {
		return standingRecord{}, fmt.Errorf("knot returned unexpected record URI %q", found.URI)
	}
	if found.CID == nil {
		return standingRecord{}, errors.New("knot response omitted record CID")
	}
	cidStr := found.CID.String()
	if _, err = syntax.ParseCID(cidStr); err != nil {
		return standingRecord{}, fmt.Errorf("knot response returned invalid CID %q: %w", cidStr, err)
	}
	raw, err := marshalAndVerifyRecordType(found.Value, collection)
	if err != nil {
		return standingRecord{}, err
	}
	return standingRecord{uri: expectedURI, cid: cidStr, value: raw}, nil
}

func marshalAndVerifyRecordType(value any, expectedCollection string) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Type string `json:"$type"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	if envelope.Type != expectedCollection {
		return nil, fmt.Errorf("record is not a %s (got %q)", expectedCollection, envelope.Type)
	}
	return data, nil
}

func parseReactionTargetFlags(ticket, comment string) (parsedRecordRef, error) {
	if ticket != "" && strings.TrimSpace(ticket) == "" {
		return parsedRecordRef{}, errors.New("--on must not be empty")
	}
	if comment != "" && strings.TrimSpace(comment) == "" {
		return parsedRecordRef{}, errors.New("--on-comment must not be empty")
	}
	ticket = strings.TrimSpace(ticket)
	comment = strings.TrimSpace(comment)
	switch {
	case ticket != "" && comment != "":
		return parsedRecordRef{}, errors.New("pass only one of --on or --on-comment")
	case ticket != "":
		return parseReactionSubject(ticket, tangled.IssueCollection)
	case comment != "":
		return parseReactionSubject(comment, tangled.FeedCommentCollection)
	default:
		return parsedRecordRef{}, errors.New("pass --on <ticket> or --on-comment <comment>")
	}
}

func parseReactionSubject(raw, expectedCollection string) (parsedRecordRef, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedRecordRef{}, errors.New("reaction target must not be empty")
	}
	if strings.HasPrefix(trimmed, "at://") {
		return parseSubjectATURI(trimmed, expectedCollection)
	}
	if isHTTPURL(trimmed) {
		return parseSubjectURL(trimmed, expectedCollection)
	}
	if _, err := syntax.ParseRecordKey(trimmed); err != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid record key %q: %w", trimmed, err)
	}
	return parsedRecordRef{collection: expectedCollection, rkey: trimmed}, nil
}

func parseSubjectATURI(raw, expectedCollection string) (parsedRecordRef, error) {
	uri, err := syntax.ParseATURI(raw)
	if err != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid AT-URI %q: %w", raw, err)
	}
	did, err := uri.Authority().AsDID()
	if err != nil {
		return parsedRecordRef{}, fmt.Errorf("AT-URI %q authority must be a repository DID", raw)
	}
	collection := uri.Collection().String()
	if collection != expectedCollection {
		if expectedCollection == tangled.IssueCollection && collection == tangled.FeedCommentCollection {
			return parsedRecordRef{}, errors.New("comment AT-URI passed to --on; use --on-comment")
		}
		if expectedCollection == tangled.FeedCommentCollection && collection == tangled.IssueCollection {
			return parsedRecordRef{}, errors.New("ticket AT-URI passed to --on-comment; use --on")
		}
		return parsedRecordRef{}, fmt.Errorf("expected %s AT-URI, got %s", expectedCollection, collection)
	}
	rkey := uri.RecordKey().String()
	if rkey == "" {
		return parsedRecordRef{}, fmt.Errorf("AT-URI %q must include a record key", raw)
	}
	if _, err := syntax.ParseRecordKey(rkey); err != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid record key %q in AT-URI %q: %w", rkey, raw, err)
	}
	return parsedRecordRef{
		target:     Target{RepoDID: did.String()},
		hasTarget:  true,
		collection: expectedCollection,
		rkey:       rkey,
	}, nil
}

func parseSubjectURL(raw, expectedCollection string) (parsedRecordRef, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid Tangled URL %q", raw)
	}
	if !isSupportedTangledWebURL(parsed) {
		return parsedRecordRef{}, fmt.Errorf("unsupported Tangled URL %q; expected an https://tangled.org URL", raw)
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) != 4 || (segments[2] != "issues" && segments[2] != "pulls") {
		return parsedRecordRef{}, fmt.Errorf("unsupported Tangled URL %q; expected /<owner>/<repo>/issues/<key> or /<owner>/<repo>/pulls/<key>", raw)
	}
	owner := strings.TrimPrefix(segments[0], "@")
	target, err := ParseTarget(owner + "/" + segments[1])
	if err != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid repository in URL %q: %w", raw, err)
	}
	ticketKey := segments[3]
	if _, err := syntax.ParseRecordKey(ticketKey); err != nil {
		return parsedRecordRef{}, fmt.Errorf("invalid ticket record key %q in URL %q: %w", ticketKey, raw, err)
	}
	if expectedCollection == tangled.FeedCommentCollection {
		commentKey, ok := strings.CutPrefix(parsed.Fragment, "comment-")
		if !ok || commentKey == "" {
			return parsedRecordRef{}, fmt.Errorf("comment URL %q must end with #comment-<rkey>", raw)
		}
		if _, err := syntax.ParseRecordKey(commentKey); err != nil {
			return parsedRecordRef{}, fmt.Errorf("invalid comment record key %q in URL %q: %w", commentKey, raw, err)
		}
		return parsedRecordRef{
			target:           target,
			hasTarget:        true,
			collection:       tangled.FeedCommentCollection,
			rkey:             commentKey,
			parentTicketRkey: ticketKey,
		}, nil
	}
	if strings.HasPrefix(parsed.Fragment, "comment-") {
		return parsedRecordRef{}, errors.New("comment URL passed to --on; use --on-comment")
	}
	return parsedRecordRef{target: target, hasTarget: true, collection: tangled.IssueCollection, rkey: ticketKey}, nil
}

func isSupportedTangledWebURL(u *url.URL) bool {
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "tangled.org" && host != "www.tangled.org" {
		return false
	}
	port := u.Port()
	return port == "" || port == "443"
}

func parseReactionReference(raw string) (parsedRecordRef, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedRecordRef{}, errors.New("reaction record key or at:// URI is required")
	}
	if strings.HasPrefix(trimmed, "at://") {
		return parseSubjectATURI(trimmed, tangled.FeedReactionCollection)
	}
	if _, err := syntax.ParseRecordKey(trimmed); err != nil {
		if _, ok := parseReactionOptional(trimmed); ok {
			return parsedRecordRef{}, fmt.Errorf("to remove reaction %q by emoji, pass --on <ticket> or --on-comment <comment>; otherwise pass the reaction record key or at:// URI", trimmed)
		}
		return parsedRecordRef{}, fmt.Errorf("invalid reaction record key %q: %w", trimmed, err)
	}
	return parsedRecordRef{collection: tangled.FeedReactionCollection, rkey: trimmed}, nil
}

func isHTTPURL(raw string) bool {
	lower := strings.ToLower(raw)
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://")
}
