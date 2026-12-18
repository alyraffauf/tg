package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

// MaxMergeCommitMessageBytes matches the org.tangled.temp.git.mergeCommit
// lexicon maxLength for commitContent.message.
const MaxMergeCommitMessageBytes = 1_000_000

// MergeStyle selects how Tangled integrates a pull request onto its target branch.
type MergeStyle string

const (
	MergeStyleMerge  MergeStyle = "merge"
	MergeStyleSquash MergeStyle = "squash"
	MergeStyleRebase MergeStyle = "rebase"
)

// MergeAuthor overrides the author signature of a merge or squash commit.
type MergeAuthor struct {
	Name  string
	Email string
	When  time.Time
}

// MergePullInput configures a pull request merge operation.
type MergePullInput struct {
	Target  Target
	Rkey    string
	Style   MergeStyle
	Message string
	Author  *MergeAuthor
}

type normalizedMergeInput struct {
	style   MergeStyle
	message string
	author  *MergeAuthor
}

// ParseMergeAuthor parses a Git-style "Name <email>" author string.
func ParseMergeAuthor(raw string) (*MergeAuthor, error) {
	if strings.ContainsAny(raw, "\r\n\x00") {
		return nil, errors.New(`author must use "Name <email>" format`)
	}
	trimmed := strings.TrimSpace(raw)
	name, rest, ok := strings.Cut(trimmed, "<")
	if !ok {
		return nil, errors.New(`author must use "Name <email>" format`)
	}
	email, ok := strings.CutSuffix(rest, ">")
	if !ok {
		return nil, errors.New(`author must use "Name <email>" format`)
	}
	return validateMergeAuthor(MergeAuthor{
		Name:  name,
		Email: email,
	})
}

func validateMergeAuthor(author MergeAuthor) (*MergeAuthor, error) {
	if invalidGitSignatureField(author.Name) || invalidGitSignatureField(author.Email) {
		return nil, errors.New(`author must use "Name <email>" format`)
	}
	name := strings.TrimSpace(author.Name)
	email := strings.TrimSpace(author.Email)
	if name == "" || email == "" {
		return nil, errors.New(`author must use "Name <email>" format`)
	}
	return &MergeAuthor{
		Name:  name,
		Email: email,
		When:  author.When,
	}, nil
}

func invalidGitSignatureField(value string) bool {
	return strings.ContainsAny(value, "<>\r\n\x00")
}

func normalizeMergePullInput(input MergePullInput, now func() time.Time) (normalizedMergeInput, error) {
	style := MergeStyle(strings.ToLower(strings.TrimSpace(string(input.Style))))
	if style == "" {
		style = MergeStyleMerge
	}
	switch style {
	case MergeStyleMerge, MergeStyleSquash, MergeStyleRebase:
	default:
		return normalizedMergeInput{}, fmt.Errorf("unsupported merge style %q: must be merge, squash, or rebase", input.Style)
	}
	if style == MergeStyleRebase {
		if input.Message != "" {
			return normalizedMergeInput{}, errors.New("custom commit message is not supported with rebase merges")
		}
		if input.Author != nil {
			return normalizedMergeInput{}, errors.New("custom commit author is not supported with rebase merges")
		}
		return normalizedMergeInput{style: style}, nil
	}
	if strings.ContainsRune(input.Message, 0) {
		return normalizedMergeInput{}, errors.New("commit message must not contain NUL bytes")
	}
	if len(input.Message) > MaxMergeCommitMessageBytes {
		return normalizedMergeInput{}, fmt.Errorf("commit message exceeds %d bytes", MaxMergeCommitMessageBytes)
	}
	var author *MergeAuthor
	if input.Author != nil {
		var err error
		author, err = validateMergeAuthor(*input.Author)
		if err != nil {
			return normalizedMergeInput{}, err
		}
		if author.When.IsZero() {
			author.When = now().UTC()
		}
	}
	return normalizedMergeInput{
		style:   style,
		message: input.Message,
		author:  author,
	}, nil
}

func defaultMergeMessage(rkey, title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "Merge pull request #" + rkey
	}
	return fmt.Sprintf("Merge pull request #%s\n\n%s", rkey, title)
}

func (s *Service) MergePull(ctx context.Context, input MergePullInput) (*MergePullResult, error) {
	normalized, err := normalizeMergePullInput(input, s.watchTime)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveVerifiedRepo(ctx, input.Target)
	if err != nil {
		return nil, err
	}
	knotDesc, err := s.requireNativeDescription(ctx, repo)
	if err != nil {
		return nil, err
	}
	did := stringValue(repo.Value.RepoDid)
	item, ticket, err := s.confirmMergeablePull(ctx, repo, did, input.Rkey)
	if err != nil {
		return nil, err
	}
	patch, err := s.latestPullPatch(ctx, item.URI)
	if err != nil {
		return nil, err
	}
	head := patch.Value.Head.OID
	source := did
	if patch.Value.Source != nil && patch.Value.Source.Repo != "" {
		source = patch.Value.Source.Repo
	}
	targetHead, err := s.appview.GetRef(ctx, did, "refs/heads/"+ticket.TargetBranch)
	if err != nil {
		return nil, err
	}
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	audience := writeTokenAudienceFor(knotDesc, repo.Value.Knot, did)
	message := normalized.message
	if normalized.style != MergeStyleRebase && strings.TrimSpace(message) == "" {
		message = defaultMergeMessage(input.Rkey, ticket.Title.Text)
	}
	payload := mergeCommitInput(did, ticket.TargetBranch, targetHead, source, head, normalized.style, message, normalized.author)
	if err = s.mergeCommitWithRetry(ctx, pds, audience, payload); err != nil {
		return nil, fmt.Errorf("merge request failed; inspect the target branch before retrying: %w", explainMirrorError(err))
	}
	result := &MergePullResult{Rkey: input.Rkey, Style: string(normalized.style), Merged: true}
	result.StatusRecorded, result.Warnings = s.completeMergedPull(ctx, input.Target, input.Rkey, item, patch)
	return result, nil
}

func (s *Service) mergeCommitWithRetry(ctx context.Context, pds pdsClient, audience string, payload map[string]any) error {
	const method = "org.tangled.temp.git.mergeCommit"
	policy := s.writePolicy()
	var (
		lastRPC          bool
		lastNeverReached bool
	)
	err := s.retryWrite(
		ctx,
		policy.Attempts,
		policy,
		func(_ error, neverReached bool) bool { return neverReached },
		func(int) (string, bool, error) {
			lastRPC = false
			lastNeverReached = true
			attemptTimeoutCtx, cancel := context.WithTimeout(ctx, s.requestTimeout())
			defer cancel()
			tokenCtx, tokenMeta := atproto.WithWriteAttemptMeta(attemptTimeoutCtx)
			token, authErr := pds.GetServiceAuth(tokenCtx, audience, "org.tangled.git.receivePack")
			if authErr != nil {
				return tokenMeta.RetryAfter(), true, authErr
			}
			attemptCtx, meta := atproto.WithWriteAttemptMeta(attemptTimeoutCtx)
			rpcErr := s.appview.Merge(attemptCtx, token, payload)
			if rpcErr != nil {
				lastRPC = true
				lastNeverReached = errorNeverReachedServer(rpcErr, meta)
				return meta.RetryAfter(), lastNeverReached, rpcErr
			}
			return "", false, nil
		},
	)
	if err != nil && lastRPC && !lastNeverReached && isAmbiguousWriteError(ctx, err) {
		return &MaybeWrittenError{Method: method, Err: err}
	}
	return err
}

func (s *Service) confirmMergeablePull(ctx context.Context, repo *tangled.Repo, did, rkey string) (*tangled.ListItem, tangled.Ticket, error) {
	item, _, err := s.readTicket(ctx, repo, rkey, true)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if _, err = syntax.ParseCID(item.CID); err != nil {
		return nil, tangled.Ticket{}, fmt.Errorf("ticket has no valid CID: %w", err)
	}
	if item.State != "open" {
		return nil, tangled.Ticket{}, errors.New("only an open pull request can be merged")
	}
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	found, err := reader.GetRecord(ctx, did, tangled.IssueCollection, rkey)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if found.URI != item.URI || found.CID == nil || found.CID.String() != item.CID {
		return nil, tangled.Ticket{}, errors.New("ticket changed or its authoritative version could not be confirmed; read it before merging")
	}
	raw, err := json.Marshal(found.Value)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	authoritative, err := decodeTicket(raw, true)
	if err != nil {
		return nil, tangled.Ticket{}, err
	}
	if authoritative.State != "open" {
		return nil, tangled.Ticket{}, errors.New("only an open pull request can be merged")
	}
	return item, authoritative, nil
}

func (s *Service) latestPullPatch(ctx context.Context, itemURI string) (tangled.Patch, error) {
	patches, err := s.appview.ListPatches(ctx, itemURI)
	if err != nil {
		return tangled.Patch{}, err
	}
	if len(patches) == 0 {
		return tangled.Patch{}, errors.New("pull request has no patch")
	}
	return patches[len(patches)-1], nil
}

func mergeCommitInput(did, targetBranch, targetHead, source, head string, style MergeStyle, message string, author *MergeAuthor) map[string]any {
	const method = "org.tangled.temp.git.mergeCommit"
	var styleValue map[string]any
	switch style {
	case MergeStyleRebase:
		styleValue = map[string]any{
			"$type": method + "#mergeStyleRebase",
		}
	case MergeStyleSquash:
		styleValue = map[string]any{
			"$type":  method + "#mergeStyleSquash",
			"commit": mergeCommitContent(message, author),
		}
	case MergeStyleMerge:
		styleValue = map[string]any{
			"$type":  method + "#mergeStyleMerge",
			"commit": mergeCommitContent(message, author),
		}
	}
	return map[string]any{
		"target": map[string]string{
			"$type":  method + "#target",
			"repo":   did,
			"branch": targetBranch,
			"commit": targetHead,
		},
		"source": map[string]string{
			"$type":  method + "#source",
			"repo":   source,
			"commit": head,
		},
		"style": styleValue,
	}
}

func mergeCommitContent(message string, author *MergeAuthor) map[string]any {
	commit := map[string]any{
		"message": message,
	}
	if author != nil {
		commit["author"] = map[string]string{
			"name":  author.Name,
			"email": author.Email,
			"when":  author.When.UTC().Format(time.RFC3339),
		}
	}
	return commit
}

func (s *Service) completeMergedPull(ctx context.Context, t Target, rkey string, item *tangled.ListItem, patch tangled.Patch) (bool, []string) {
	latest, err := s.appview.ListPatches(ctx, item.URI)
	if err != nil || len(latest) == 0 || latest[len(latest)-1].CID != patch.CID || latest[len(latest)-1].Value.Head.OID != patch.Value.Head.OID {
		return false, []string{"merged code, but the latest PR round changed or could not be confirmed; ticket completion was skipped"}
	}
	updated, err := s.editTicket(ctx, ticketEditInput{Target: t, Rkey: rkey, State: "completed", Pull: true, ExpectedCID: item.CID})
	if err != nil {
		return false, []string{fmt.Sprintf("merged code, but could not complete ticket: %v", err)}
	}
	return true, updated.Warnings
}
