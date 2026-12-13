package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

const (
	defaultCommitsLimit  = 20
	defaultBranchesLimit = 50
	maxGitListLimit      = 100
	maxArchiveBytes      = 256 << 20
)

// GitArchiveOptions configures RepoArchive downloads.
type GitArchiveOptions struct {
	Ref    string
	Format string
	Prefix string
}

// RepoTree lists a directory tree in a remote repository via Bobbin or direct Knot mode.
func (s *Service) RepoTree(ctx context.Context, t Target, ref, rawPath string) (*GitTreeResult, error) {
	cleanPath, err := normalizeRepoPath(rawPath, true)
	if err != nil {
		return nil, err
	}
	resolvedRef := normalizeGitRef(ref)
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	var entries []GitTreeEntry
	source := "bobbin"
	if s.readVia == "knot" {
		source = "knot"
		reader, readerErr := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.getTree")
		if readerErr != nil {
			return nil, readerErr
		}
		knotTree, treeErr := reader.GetTree(ctx, repoDID, resolvedRef, cleanPath)
		if treeErr != nil {
			return nil, treeErr
		}
		entries = convertKnotTreeEntries(cleanPath, knotTree.Entries)
	} else {
		tree, treeErr := s.appview.GetTree(ctx, repoDID, resolvedRef, cleanPath)
		if treeErr != nil {
			return nil, treeErr
		}
		entries = convertBobbinTreeEntries(cleanPath, tree.Entries)
	}
	return &GitTreeResult{
		Repo:    repoDID,
		Source:  source,
		Ref:     resolvedRef,
		Path:    cleanPath,
		Entries: entries,
	}, nil
}

func convertBobbinTreeEntries(cleanPath string, raw []tangled.GitTreeEntry) []GitTreeEntry {
	entries := make([]GitTreeEntry, 0, len(raw))
	for _, entry := range raw {
		item := GitTreeEntry{
			Name: entry.Name,
			Path: joinTreePath(cleanPath, entry.Name),
			Kind: normalizeTreeEntryKind(entry.Mode),
			Size: entry.Size,
		}
		if entry.LastCommit != nil {
			item.LastCommit = &GitCommitSummary{
				OID:       entry.LastCommit.EffectiveOID(),
				Subject:   commitSubject(entry.LastCommit.Message),
				Committer: toGitSignature(entry.LastCommit.Committer),
			}
		}
		entries = append(entries, item)
	}
	return entries
}

func convertKnotTreeEntries(cleanPath string, raw []knot.GitTreeEntry) []GitTreeEntry {
	entries := make([]GitTreeEntry, 0, len(raw))
	for _, entry := range raw {
		item := GitTreeEntry{
			Name: entry.Name,
			Path: joinTreePath(cleanPath, entry.Name),
			Kind: normalizeTreeEntryKind(entry.Mode),
			Size: entry.Size,
		}
		if entry.LastCommit != nil {
			item.LastCommit = &GitCommitSummary{
				OID:       entry.LastCommit.EffectiveOID(),
				Subject:   commitSubject(entry.LastCommit.Message),
				Committer: toKnotGitSignature(entry.LastCommit.Committer),
			}
		}
		entries = append(entries, item)
	}
	return entries
}

func joinTreePath(base, name string) string {
	if base == "" {
		return name
	}
	return base + "/" + name
}

// RepoBlob reads a remote file from Bobbin without cloning.
func (s *Service) RepoBlob(ctx context.Context, t Target, ref, rawPath string) (*GitBlobResult, error) {
	if s.readVia == "knot" {
		return nil, errors.New("remote file blob reads require Bobbin (omit --via knot, or use repo archive)")
	}
	cleanPath, err := normalizeRepoPath(rawPath, false)
	if err != nil {
		return nil, err
	}
	resolvedRef := normalizeGitRef(ref)
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	raw, err := s.appview.GetBlobAt(ctx, repoDID, resolvedRef, cleanPath)
	if err != nil {
		return nil, err
	}
	encoding := "utf-8"
	content := string(raw)
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		encoding = "base64"
		content = base64.StdEncoding.EncodeToString(raw)
	}
	return &GitBlobResult{
		Repo:     repoDID,
		Ref:      resolvedRef,
		Path:     cleanPath,
		Size:     len(raw),
		Encoding: encoding,
		Content:  content,
		Raw:      raw,
	}, nil
}

// RepoCommits lists commits in a remote repository via Bobbin or direct Knot mode.
func (s *Service) RepoCommits(ctx context.Context, t Target, ref, rawPath string, limit int) (*GitCommitListResult, error) {
	cleanPath, err := normalizeRepoPath(rawPath, true)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = defaultCommitsLimit
	}
	if limit > maxGitListLimit {
		return nil, fmt.Errorf("commit limit must be between 1 and %d", maxGitListLimit)
	}
	resolvedRef := normalizeGitRef(ref)
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	var commits []GitCommit
	source := "bobbin"
	if s.readVia == "knot" {
		source = "knot"
		reader, readerErr := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.listCommits")
		if readerErr != nil {
			return nil, readerErr
		}
		list, listErr := reader.ListCommits(ctx, repoDID, resolvedRef, cleanPath, limit)
		if listErr != nil {
			return nil, listErr
		}
		commits = convertKnotCommits(list.Commits)
	} else {
		list, listErr := s.appview.ListCommitsByRef(ctx, repoDID, resolvedRef, cleanPath, limit)
		if listErr != nil {
			return nil, listErr
		}
		commits = convertBobbinCommits(list.Commits)
	}
	return &GitCommitListResult{
		Repo:    repoDID,
		Source:  source,
		Ref:     resolvedRef,
		Path:    cleanPath,
		Commits: commits,
	}, nil
}

func convertBobbinCommits(raw []tangled.GitCommit) []GitCommit {
	commits := make([]GitCommit, 0, len(raw))
	for _, commit := range raw {
		commits = append(commits, GitCommit{
			OID:       commit.EffectiveOID(),
			Subject:   commitSubject(commit.Message),
			Message:   commit.Message,
			Author:    toGitSignature(commit.Author),
			Committer: toGitSignature(commit.Committer),
			Parents:   commit.Parents,
			ChangeID:  extractChangeID(commit.ExtraHeaders),
		})
	}
	return commits
}

func convertKnotCommits(raw []knot.GitCommit) []GitCommit {
	commits := make([]GitCommit, 0, len(raw))
	for _, commit := range raw {
		commits = append(commits, GitCommit{
			OID:       commit.EffectiveOID(),
			Subject:   commitSubject(commit.Message),
			Message:   commit.Message,
			Author:    toKnotGitSignature(commit.Author),
			Committer: toKnotGitSignature(commit.Committer),
			Parents:   commit.Parents,
			ChangeID:  extractKnotChangeID(commit.ExtraHeaders),
		})
	}
	return commits
}

// RepoBranches lists remote repository branches via Bobbin or direct Knot mode.
func (s *Service) RepoBranches(ctx context.Context, t Target, limit int) (*GitBranchListResult, error) {
	if limit <= 0 {
		limit = defaultBranchesLimit
	}
	if limit > maxGitListLimit {
		return nil, fmt.Errorf("branch limit must be between 1 and %d", maxGitListLimit)
	}
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	var branches []GitBranch
	var defaultBranch string
	source := "bobbin"
	if s.readVia == "knot" {
		source = "knot"
		reader, readerErr := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.listBranches")
		if readerErr != nil {
			return nil, readerErr
		}
		list, listErr := reader.ListBranches(ctx, repoDID, limit)
		if listErr != nil {
			return nil, listErr
		}
		defaultBranch = list.DefaultBranch
		branches = make([]GitBranch, 0, len(list.Branches))
		for _, branch := range list.Branches {
			branches = append(branches, GitBranch{
				Name:        branch.Name,
				Head:        branch.OID,
				Default:     defaultBranch != "" && branch.Name == defaultBranch,
				CommittedAt: branch.Committer.When,
			})
		}
	} else {
		list, listErr := s.appview.ListBranches(ctx, repoDID, limit)
		if listErr != nil {
			return nil, listErr
		}
		defaultBranch = list.DefaultBranch
		branches = make([]GitBranch, 0, len(list.Branches))
		for _, branch := range list.Branches {
			branches = append(branches, GitBranch{
				Name:        branch.Name,
				Head:        branch.OID,
				Default:     defaultBranch != "" && branch.Name == defaultBranch,
				CommittedAt: branch.Committer.When,
			})
		}
	}
	return &GitBranchListResult{
		Repo:          repoDID,
		Source:        source,
		DefaultBranch: defaultBranch,
		Branches:      branches,
	}, nil
}

// RepoArchive streams a repository archive via Bobbin or direct Knot mode into out.
func (s *Service) RepoArchive(ctx context.Context, t Target, opts GitArchiveOptions, out io.Writer) (*GitArchiveResult, error) {
	if out == nil {
		return nil, errors.New("archive output writer is required")
	}
	format, err := normalizeArchiveFormat(opts.Format)
	if err != nil {
		return nil, err
	}
	resolvedRef := normalizeGitRef(opts.Ref)
	repo, err := s.resolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	repoName := stringValue(repo.Value.Name)
	if repoName == "" {
		repoName = t.Repo
	}
	if repoName == "" {
		repoName = "repo"
	}
	prefix := strings.TrimSpace(opts.Prefix)
	if prefix == "" {
		prefix = DefaultArchivePrefix(repoName, resolvedRef)
	} else if prefixErr := validateArchivePrefix(prefix); prefixErr != nil {
		return nil, prefixErr
	}

	var stream io.ReadCloser
	source := "bobbin"
	if s.readVia == "knot" {
		source = "knot"
		reader, readerErr := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.getArchive")
		if readerErr != nil {
			return nil, readerErr
		}
		stream, err = reader.GetArchive(ctx, repoDID, resolvedRef, format, prefix)
	} else {
		stream, err = s.appview.GetArchive(ctx, repoDID, resolvedRef, format, prefix)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()

	written, err := io.Copy(out, io.LimitReader(stream, maxArchiveBytes+1))
	if err != nil {
		return nil, fmt.Errorf("write archive: %w", err)
	}
	if written > maxArchiveBytes {
		return nil, fmt.Errorf("archive exceeds maximum size of %d bytes", maxArchiveBytes)
	}
	return &GitArchiveResult{
		Repo:   repoDID,
		Source: source,
		Ref:    resolvedRef,
		Format: format,
		Prefix: prefix,
		Bytes:  written,
	}, nil
}

// DefaultArchivePrefix builds a safe archive directory prefix from repoName and ref.
func DefaultArchivePrefix(repoName, ref string) string {
	trimmedRef := ref
	for _, strip := range []string{"refs/heads/", "refs/tags/", "refs/remotes/"} {
		if after, ok := strings.CutPrefix(trimmedRef, strip); ok {
			trimmedRef = after
			break
		}
	}
	raw := repoName + "-" + trimmedRef
	var b strings.Builder
	for _, r := range raw {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			b.WriteByte('-')
			continue
		}
		b.WriteRune(r)
	}
	stem := b.String()
	if len(stem) <= 255 {
		return stem
	}
	// Truncate cleanly at a UTF-8 rune boundary within 255 bytes.
	end := 255
	for end > 0 && !utf8.RuneStart(stem[end]) {
		end--
	}
	return stem[:end]
}

func validateArchivePrefix(prefix string) error {
	for _, r := range prefix {
		if unicode.IsControl(r) || r == '\\' {
			return fmt.Errorf("invalid archive prefix %q", prefix)
		}
	}
	if len(prefix) > 255 {
		return errors.New("archive prefix exceeds 255 bytes")
	}
	return nil
}

func normalizeArchiveFormat(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "tar.gz":
		return "tar.gz", nil
	case "zip":
		return "zip", nil
	default:
		return "", fmt.Errorf("invalid archive format %q: expected tar.gz or zip", raw)
	}
}

func normalizeGitRef(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "HEAD"
	}
	return trimmed
}

func normalizeRepoPath(raw string, allowEmpty bool) (string, error) {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		if allowEmpty {
			return "", nil
		}
		return "", errors.New("repository file path is required")
	}
	if strings.ContainsRune(trimmed, '\\') {
		return "", fmt.Errorf("invalid repository path %q", raw)
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("invalid repository path %q", raw)
		}
	}
	for segment := range strings.SplitSeq(trimmed, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", fmt.Errorf("invalid repository path %q", raw)
		}
	}
	return trimmed, nil
}

func normalizeTreeEntryKind(mode string) string {
	trimmed := strings.TrimLeft(strings.TrimSpace(mode), "0")
	if len(trimmed) < 6 {
		trimmed = strings.Repeat("0", 6-len(trimmed)) + trimmed
	}
	switch trimmed {
	case "040000":
		return "directory"
	case "120000":
		return "symlink"
	case "160000":
		return "submodule"
	default:
		return "file"
	}
}

func commitSubject(message string) string {
	first, _, _ := strings.Cut(message, "\n")
	return strings.TrimSpace(first)
}

func extractChangeID(headers []tangled.GitExtraHeader) string {
	for _, h := range headers {
		if h.Key == "change-id" {
			return h.Value
		}
	}
	return ""
}

func extractKnotChangeID(headers []knot.GitExtraHeader) string {
	for _, h := range headers {
		if h.Key == "change-id" {
			return h.Value
		}
	}
	return ""
}

func toGitSignature(sig tangled.GitSignature) GitSignature {
	return GitSignature{Name: sig.Name, Email: sig.Email, When: sig.When}
}

func toKnotGitSignature(sig knot.GitSignature) GitSignature {
	return GitSignature{Name: sig.Name, Email: sig.Email, When: sig.When}
}
