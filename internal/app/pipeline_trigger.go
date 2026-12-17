package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	lexutil "github.com/bluesky-social/indigo/lex/util"

	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

// ParsePipelineTriggerInput parses a KEY=VALUE workflow input pair.
func ParsePipelineTriggerInput(raw string) (PipelineTriggerInput, error) {
	key, value, ok := strings.Cut(raw, "=")
	if !ok {
		return PipelineTriggerInput{}, errors.New("invalid workflow input: expected KEY=VALUE")
	}
	if err := validatePipelineTriggerInput(PipelineTriggerInput{Key: key, Value: value}); err != nil {
		return PipelineTriggerInput{}, fmt.Errorf("invalid workflow input %q: %w", key, err)
	}
	return PipelineTriggerInput{Key: key, Value: value}, nil
}

// ParsePipelineTriggerInputs parses repeatable KEY=VALUE workflow input pairs.
func ParsePipelineTriggerInputs(raw []string) ([]PipelineTriggerInput, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	inputs := make([]PipelineTriggerInput, 0, len(raw))
	for _, item := range raw {
		parsed, err := ParsePipelineTriggerInput(item)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, parsed)
	}
	return inputs, nil
}

// TriggerPipeline starts a manual pipeline for revision. A full commit SHA can be
// used without a local Git checkout; other revisions are resolved locally.
func (s *Service) TriggerPipeline(ctx context.Context, target Target, revision string, workflows []string, opts ...PipelineTriggerOptions) (*PipelineTriggerResult, error) {
	explicitRef, inputs, err := normalizePipelineTriggerOptions(opts)
	if err != nil {
		return nil, err
	}
	commit, ref, err := s.resolvePipelineRevision(ctx, revision)
	if err != nil {
		return nil, err
	}
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveVerifiedRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	spindleHost, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	if explicitRef != "" {
		ref, err = s.resolveManualTriggerRef(ctx, repo, repoDID, explicitRef)
		if err != nil {
			return nil, err
		}
	}
	token, err := s.spindleTokenForRepo(ctx, repo, pds, spindleHost, repoDID, "org.tangled.event.notifyEvent")
	if err != nil {
		return nil, err
	}
	client, err := s.spindle.NewWithToken(spindleHost, token)
	if err != nil {
		return nil, fmt.Errorf("connect to pipeline spindle: %w", err)
	}
	response, err := client.TriggerPipeline(ctx, spindle.TriggerPipelineInput{
		Repo: repoDID,
		Event: spindle.ManualTrigger{
			LexiconTypeID: "org.tangled.ci.trigger.manual",
			Repo:          repoDID,
			SHA:           commit,
			Ref:           ref,
			Workflows:     workflows,
			Inputs:        toSpindleManualInputs(inputs),
		},
	})
	if err != nil {
		return nil, err
	}
	result := &PipelineTriggerResult{
		Pipelines: response.Pipelines,
		Message:   response.Message,
		Commit:    commit,
		Ref:       ref,
		Workflows: workflows,
		Inputs:    inputs,
	}
	if len(response.Pipelines) > 0 {
		// Preserve the existing JSON field for callers expecting a single pipeline.
		result.Pipeline = response.Pipelines[0]
	}
	return result, nil
}

func normalizePipelineTriggerOptions(opts []PipelineTriggerOptions) (string, []PipelineTriggerInput, error) {
	if len(opts) == 0 {
		return "", nil, nil
	}
	explicitRef, err := normalizeExplicitPipelineRef(opts[0].Ref)
	if err != nil {
		return "", nil, err
	}
	inputs, err := normalizePipelineTriggerInputs(opts[0].Inputs)
	if err != nil {
		return "", nil, err
	}
	return explicitRef, inputs, nil
}

func toSpindleManualInputs(inputs []PipelineTriggerInput) []spindle.ManualTriggerInput {
	if len(inputs) == 0 {
		return nil
	}
	out := make([]spindle.ManualTriggerInput, 0, len(inputs))
	for _, input := range inputs {
		out = append(out, spindle.ManualTriggerInput{
			Key:   input.Key,
			Value: input.Value,
		})
	}
	return out
}

func normalizeExplicitPipelineRef(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("ref cannot be empty")
	}
	if hasDisallowedRefRune(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return "", fmt.Errorf("invalid ref %q", raw)
	}
	return trimmed, nil
}

func hasDisallowedRefRune(value string) bool {
	return strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\x00'
	}) >= 0
}

func normalizePipelineTriggerInputs(inputs []PipelineTriggerInput) ([]PipelineTriggerInput, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	normalized := make([]PipelineTriggerInput, 0, len(inputs))
	for _, input := range inputs {
		if err := validatePipelineTriggerInput(input); err != nil {
			return nil, fmt.Errorf("invalid workflow input %q: %w", input.Key, err)
		}
		normalized = append(normalized, input)
	}
	return normalized, nil
}

func validatePipelineTriggerInput(input PipelineTriggerInput) error {
	if input.Key == "" || strings.TrimSpace(input.Key) == "" {
		return errors.New("key cannot be empty")
	}
	if strings.IndexFunc(input.Key, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\x00' || r == '='
	}) >= 0 {
		return errors.New("key cannot contain whitespace, '=', or NUL bytes")
	}
	if strings.ContainsRune(input.Value, '\x00') {
		return errors.New("value cannot contain NUL bytes")
	}
	return nil
}

func (s *Service) resolveManualTriggerRef(ctx context.Context, repo *tangled.Repo, repoDID, explicitRef string) (string, error) {
	if strings.HasPrefix(explicitRef, "refs/") {
		return explicitRef, nil
	}
	branchRef := "refs/heads/" + explicitRef
	tagRef := "refs/tags/" + explicitRef
	if repo == nil || repo.Value.Knot == "" || repoDID == "" {
		return "", fmt.Errorf("cannot resolve short ref %q without repository knot metadata; pass a full ref such as %s or %s", explicitRef, branchRef, tagRef)
	}
	refNames, err := s.loadRepoRefNames(ctx, repo, repoDID)
	if err != nil {
		return "", fmt.Errorf("resolve short ref %q (pass a full ref such as %s or %s to skip lookup): %w", explicitRef, branchRef, tagRef, err)
	}
	if refNames[tagRef] {
		return tagRef, nil
	}
	return branchRef, nil
}

func (s *Service) loadRepoRefNames(ctx context.Context, repo *tangled.Repo, repoDID string) (map[string]bool, error) {
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	record, err := reader.GetRecord(ctx, repoDID, "org.tangled.git.refs", "self")
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, errors.New("git refs record was empty")
	}
	data, err := json.Marshal(record.Value)
	if err != nil {
		return nil, err
	}
	var snapshot struct {
		Refs lexutil.LexBytes `json:"refs"`
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("decode git refs snapshot: %w", err)
	}
	if snapshot.Refs == nil {
		return nil, errors.New("git refs record omitted its refs bytes")
	}
	names := make(map[string]bool)
	for line := range strings.SplitSeq(string(snapshot.Refs), "\n") {
		_, name, found := strings.Cut(line, " ")
		if found {
			trimmed := strings.TrimSpace(name)
			if trimmed != "" {
				names[trimmed] = true
			}
		}
	}
	return names, nil
}

func (s *Service) resolvePipelineRevision(ctx context.Context, revision string) (commit, ref string, err error) {
	if isFullCommitSHA(revision) {
		return revision, "", nil
	}
	commit, err = s.git.ResolveCommit(ctx, "", revision)
	if err != nil {
		return "", "", err
	}
	if kind, kindErr := s.git.RepoKind(ctx, ""); kindErr == nil && kind == gitutil.RepoKindJJ {
		return commit, s.resolveJJPipelineRef(ctx, revision, commit), nil
	}
	if revision == "HEAD" {
		if branch, branchErr := s.git.CurrentBranch(ctx, ""); branchErr == nil {
			return commit, "refs/heads/" + branch, nil
		}
		return commit, "", nil
	}
	return commit, revision, nil
}

func (s *Service) resolveJJPipelineRef(ctx context.Context, revision, commit string) string {
	if revision == "HEAD" || revision == "@" || revision == "@-" {
		candidates, err := s.git.CandidateBranches(ctx, "", "")
		if err != nil || len(candidates) == 0 {
			return ""
		}
		var matched []string
		for _, candidate := range candidates {
			tip, tipErr := s.git.ResolveCommit(ctx, "", candidate)
			if tipErr != nil {
				continue
			}
			if strings.EqualFold(tip, commit) {
				matched = append(matched, candidate)
			}
		}
		if len(matched) == 1 {
			return "refs/heads/" + matched[0]
		}
		return ""
	}
	if base, err := s.git.ResolvePullBase(ctx, "", revision); err == nil && strings.EqualFold(base.Revision, commit) {
		if strings.HasPrefix(revision, "refs/heads/") || base.Branch == revision {
			return "refs/heads/" + base.Branch
		}
	}
	return ""
}

func isFullCommitSHA(revision string) bool {
	if len(revision) != 40 && len(revision) != 64 {
		return false
	}
	return strings.Trim(revision, "0123456789abcdefABCDEF") == ""
}
