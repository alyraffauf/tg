package backend

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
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
func (s *Client) RepoTree(ctx context.Context, t Target, ref, rawPath string) (*GitTreeResult, error) {
	cleanPath, err := NormalizeRepoPath(rawPath, true)
	if err != nil {
		return nil, err
	}
	resolvedRef := normalizeGitRef(ref)
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := StringValue(repo.Value.RepoDid)
	var entries []GitTreeEntry
	source := "bobbin"
	if s.ReadVia == "knot" {
		source = "knot"
		reader, readerErr := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.getTree")
		if readerErr != nil {
			return nil, readerErr
		}
		knotTree, treeErr := reader.GetTree(ctx, repoDID, resolvedRef, cleanPath)
		if treeErr != nil {
			return nil, treeErr
		}
		entries = convertKnotTreeEntries(cleanPath, knotTree.Entries)
	} else {
		tree, treeErr := s.Appview.GetTree(ctx, repoDID, resolvedRef, cleanPath)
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
func (s *Client) RepoBlob(ctx context.Context, t Target, ref, rawPath string) (*GitBlobResult, error) {
	if s.ReadVia == "knot" {
		return nil, errors.New("remote file blob reads require Bobbin (omit --via knot, or use repo archive)")
	}
	cleanPath, err := NormalizeRepoPath(rawPath, false)
	if err != nil {
		return nil, err
	}
	resolvedRef := normalizeGitRef(ref)
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := StringValue(repo.Value.RepoDid)
	raw, err := s.Appview.GetBlobAt(ctx, repoDID, resolvedRef, cleanPath)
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
func (s *Client) RepoCommits(ctx context.Context, t Target, ref, rawPath string, limit int) (*GitCommitListResult, error) {
	cleanPath, err := NormalizeRepoPath(rawPath, true)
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
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := StringValue(repo.Value.RepoDid)
	var commits []GitCommit
	source := "bobbin"
	if s.ReadVia == "knot" {
		source = "knot"
		reader, readerErr := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.listCommits")
		if readerErr != nil {
			return nil, readerErr
		}
		list, listErr := reader.ListCommits(ctx, repoDID, resolvedRef, cleanPath, limit)
		if listErr != nil {
			return nil, listErr
		}
		commits = convertKnotCommits(list.Commits)
	} else {
		list, listErr := s.Appview.ListCommitsByRef(ctx, repoDID, resolvedRef, cleanPath, limit)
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
func (s *Client) RepoBranches(ctx context.Context, t Target, limit int) (*GitBranchListResult, error) {
	if limit <= 0 {
		limit = defaultBranchesLimit
	}
	if limit > maxGitListLimit {
		return nil, fmt.Errorf("branch limit must be between 1 and %d", maxGitListLimit)
	}
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := StringValue(repo.Value.RepoDid)
	var branches []GitBranch
	var defaultBranch string
	source := "bobbin"
	if s.ReadVia == "knot" {
		source = "knot"
		reader, readerErr := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.listBranches")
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
		list, listErr := s.Appview.ListBranches(ctx, repoDID, limit)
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
func (s *Client) RepoArchive(ctx context.Context, t Target, opts GitArchiveOptions, out io.Writer) (*GitArchiveResult, error) {
	if out == nil {
		return nil, errors.New("archive output writer is required")
	}
	format, err := normalizeArchiveFormat(opts.Format)
	if err != nil {
		return nil, err
	}
	resolvedRef := normalizeGitRef(opts.Ref)
	repo, err := s.ResolveRepo(ctx, t)
	if err != nil {
		return nil, err
	}
	repoDID := StringValue(repo.Value.RepoDid)
	repoName := StringValue(repo.Value.Name)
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
	if s.ReadVia == "knot" {
		source = "knot"
		reader, readerErr := s.KnotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "org.tangled.git.getArchive")
		if readerErr != nil {
			return nil, readerErr
		}
		stream, err = reader.GetArchive(ctx, repoDID, resolvedRef, format, prefix)
	} else {
		stream, err = s.Appview.GetArchive(ctx, repoDID, resolvedRef, format, prefix)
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

func NormalizeRepoPath(raw string, allowEmpty bool) (string, error) {
	trimmed := strings.Trim(raw, "/")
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

// KnotProbeOptions configures destination policy for direct Knot inspection.
type KnotProbeOptions struct {
	// PublicOnly restricts probes to public HTTPS endpoints without following
	// redirects, unless approved in TG_KNOT_ALLOW_PRIVATE.
	PublicOnly bool
	// Limit bounds the number of members returned per page for KnotMembers (1-100).
	Limit int
	// Cursor resumes pagination for KnotMembers.
	Cursor string
}

// KnotInfo describes a Knot server and probes its health endpoint.
func (s *Client) KnotInfo(ctx context.Context, hostOrDID string, opts ...KnotProbeOptions) (*KnotInfoResult, error) {
	var options KnotProbeOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	resolver := s.resolverForProbe(options.PublicOnly)
	host, err := resolveKnotProbeHost(ctx, resolver, hostOrDID)
	if err != nil {
		return nil, err
	}
	client := s.knotProbeClient(host, options.PublicOnly)
	description, descErr := client.DescribeKnot(ctx)
	health, healthErr := client.Health(ctx)
	if descErr != nil && healthErr != nil {
		return nil, fmt.Errorf("inspect knot %q: %w", host, descErr)
	}
	result := &KnotInfoResult{
		Host:         host,
		Capabilities: []string{},
	}
	if description != nil {
		result.DID = description.DID
		result.Version = description.Version
		result.Legacy = description.Legacy
		if len(description.Capabilities) > 0 {
			result.Capabilities = description.Capabilities
		}
		if description.Contact != nil {
			result.ContactEmail = description.Contact.Email
		}
		if description.Links != nil {
			result.PrivacyPolicy = description.Links.PrivacyPolicy
			result.TermsOfService = description.Links.TermsOfService
		}
	}
	if health != nil {
		result.Healthy = true
		result.HealthStatus = health.Status
		result.HealthLatencyMs = health.LatencyMs
	} else if healthErr != nil {
		result.HealthError = healthErr.Error()
	}
	return result, nil
}

// KnotMembers lists one page of org.tangled.knot.member records from a Knot's did:web repo.
func (s *Client) KnotMembers(ctx context.Context, hostOrDID string, opts ...KnotProbeOptions) (*KnotMemberListResult, error) {
	var options KnotProbeOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	limit := options.Limit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 100 {
		return nil, errors.New("knot members limit must be between 1 and 100")
	}
	resolver := s.resolverForProbe(options.PublicOnly)
	host, err := resolveKnotProbeHost(ctx, resolver, hostOrDID)
	if err != nil {
		return nil, err
	}
	knotDID, err := knot.DIDForHost(host)
	if err != nil {
		return nil, err
	}
	client := s.knotProbeClient(host, options.PublicOnly)
	page, err := client.ListMembers(ctx, knotDID, limit, options.Cursor)
	if err != nil {
		return nil, err
	}
	items := make([]KnotMember, len(page.Members))
	const maxResolveWorkers = 8
	sem := make(chan struct{}, maxResolveWorkers)
	var wg sync.WaitGroup
	for i, member := range page.Members {
		items[i] = KnotMember{
			DID:       member.DID,
			CreatedAt: member.CreatedAt,
		}
		if resolver == nil || member.DID == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, did string) {
			defer wg.Done()
			defer func() { <-sem }()
			if resolved := resolveHandleForDID(ctx, resolver, did); resolved != "" {
				items[idx].Handle = resolved
			}
		}(i, member.DID)
	}
	wg.Wait()
	return &KnotMemberListResult{
		Host:    host,
		KnotDID: knotDID,
		Items:   items,
		Cursor:  page.Cursor,
	}, nil
}

func (s *Client) resolverForProbe(publicOnly bool) IdentityResolver {
	if publicOnly && s.publicResolver != nil {
		return s.publicResolver
	}
	return s.Resolver
}

func resolveHandleForDID(ctx context.Context, resolver IdentityResolver, did string) string {
	if resolver == nil || did == "" {
		return ""
	}
	ident, err := resolver.ResolveDID(ctx, did)
	if err != nil || ident == nil || ident.Handle.IsInvalidHandle() {
		return ""
	}
	return ident.Handle.String()
}

func resolveKnotProbeHost(ctx context.Context, resolver IdentityResolver, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("knot hostname, URL, or DID is required")
	}
	if strings.HasPrefix(trimmed, "did:") {
		ident, err := resolver.ResolveDID(ctx, trimmed)
		if err != nil {
			return "", fmt.Errorf("resolve knot DID: %w", err)
		}
		service := ident.Services["tangled_knot"]
		if service.Type != "TangledKnot" || service.URL == "" {
			return "", errors.New("DID has no TangledKnot service")
		}
		endpoint, err := ParseTangledKnotServiceEndpoint(service.URL)
		if err != nil {
			return "", err
		}
		return endpoint.Authority, nil
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "http://") {
		return "", fmt.Errorf("knot endpoint must use https, got %q", trimmed)
	}
	if strings.Contains(trimmed, "://") {
		endpoint, err := ParseKnotServiceEndpoint(trimmed)
		if err != nil {
			return "", err
		}
		return endpoint.Authority, nil
	}
	return ParseKnotHostname(trimmed)
}

func (s *Client) knotProbeClient(host string, publicOnly bool) KnotClient {
	if publicOnly {
		allowPrivate := isApprovedPrivateEndpoint(host, os.Getenv("TG_KNOT_ALLOW_PRIVATE"))
		return s.Knot.NewRestricted(host, allowPrivate)
	}
	return s.Knot.NewPublic(host)
}

func isApprovedPrivateEndpoint(host, allowlist string) bool {
	if strings.TrimSpace(allowlist) == "" {
		return false
	}
	targetScheme, targetHost, ok := normalizeOriginPair(host)
	if !ok {
		return false
	}
	for entry := range strings.SplitSeq(allowlist, ",") {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		hasScheme := strings.Contains(trimmed, "://")
		entryScheme, entryHost, entryOK := normalizeOriginPair(trimmed)
		if !entryOK {
			continue
		}
		if hasScheme {
			if targetScheme == entryScheme && targetHost == entryHost {
				return true
			}
			continue
		}
		if targetHost == entryHost {
			return true
		}
	}
	return false
}

func normalizeOriginPair(raw string) (scheme, host string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", "", false
	}
	return strings.ToLower(u.Scheme), strings.ToLower(u.Host), true
}

const MaxRecordHistoryPages = 100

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
func (s *Client) GetRecord(ctx context.Context, rawURI string, opts ...RecordProbeOptions) (*RecordResult, error) {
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
	endpoint, err := s.resolveRecordHost(ctx, did, options.PublicOnly)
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
func (s *Client) ListRecords(ctx context.Context, didOrHandle, collection string, limit int, cursor string, opts ...RecordProbeOptions) (*RecordListResult, error) {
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
	did, ident, err := s.resolveRecordAuthority(ctx, didOrHandle, options.PublicOnly)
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
		Cursor:     StringValue(page.Cursor),
	}, nil
}

// RecordHistory lists every Knot version of a record (oldest first), optionally
// fetching each version's JSON value, and verifies each version against the
// editor's PDS org.tangled.graph.attestation records.
func (s *Client) RecordHistory(ctx context.Context, rawURI string, opts ...RecordHistoryOptions) (*RecordHistoryResult, error) {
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
	endpoint, err := s.resolveRecordHost(ctx, did, options.PublicOnly)
	if err != nil {
		return nil, err
	}
	if endpoint.kind == "pds" {
		endpoint, err = s.confirmLegacyKnotRepo(ctx, did, atURI.String(), endpoint, options.PublicOnly)
		if err != nil {
			return nil, err
		}
	}
	client, versions, privateHistory, err := s.loadRecordHistoryVersions(ctx, endpoint.host, did, atURI.String(), options.PublicOnly)
	if err != nil {
		return nil, err
	}
	// ListRecordVersions queries in desc order; reverse to oldest-first.
	slices.Reverse(versions)

	attestations, unread := s.loadEditorAttestations(ctx, atURI.String(), versions, options.PublicOnly)
	blocksClient, err := s.recordHistoryBlocksClient(ctx, client, endpoint.host, did, privateHistory, options.IncludeValues)
	if err != nil {
		return nil, err
	}
	entries, err := buildRecordHistoryEntries(ctx, blocksClient, atURI.String(), versions, attestations, options.IncludeValues)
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

func (s *Client) loadRecordHistoryVersions(
	ctx context.Context,
	host, did, uri string,
	publicOnly bool,
) (KnotClient, []knot.RecordVersion, bool, error) {
	client := s.knotProbeClient(host, publicOnly)
	versions, err := collectAllRecordVersions(ctx, client, uri)
	if err == nil {
		return client, versions, false, nil
	}
	authed, fallbackErr := s.fallbackPrivateKnotReader(ctx, host, did, "org.tangled.repo.listRecordVersions", publicOnly, err)
	if fallbackErr != nil {
		return nil, nil, false, fallbackErr
	}
	versions, err = collectAllRecordVersions(ctx, authed, uri)
	if err != nil {
		return nil, nil, false, err
	}
	return authed, versions, true, nil
}

func (s *Client) recordHistoryBlocksClient(
	ctx context.Context,
	fallback KnotClient,
	host, did string,
	privateHistory, includeValues bool,
) (KnotClient, error) {
	if !privateHistory || !includeValues {
		return fallback, nil
	}
	return s.KnotReaderForHost(ctx, host, did, true, "com.atproto.sync.getBlocks")
}

func (s *Client) confirmLegacyKnotRepo(
	ctx context.Context,
	did, recordURI string,
	endpoint recordHostEndpoint,
	publicOnly bool,
) (recordHostEndpoint, error) {
	knotEndpoint, err := ParseKnotServiceEndpoint(endpoint.url)
	if err != nil {
		return recordHostEndpoint{}, fmt.Errorf("%s lives on a PDS, which does not retain Knot record version history", recordURI)
	}
	client := s.knotProbeClient(knotEndpoint.Authority, publicOnly)
	manifest, err := client.GetRecord(ctx, did, tangled.RepoCollection, "self")
	if err != nil || manifest == nil {
		return recordHostEndpoint{}, fmt.Errorf("%s lives on a PDS, which does not retain Knot record version history", recordURI)
	}
	return recordHostEndpoint{
		kind: "knot",
		host: knotEndpoint.Authority,
		url:  "https://" + knotEndpoint.Authority,
	}, nil
}

func (s *Client) resolveRecordAuthority(ctx context.Context, raw string, publicOnly bool) (string, *identity.Identity, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	if trimmed == "" {
		return "", nil, errors.New("DID or handle is required")
	}
	resolver := s.resolverForProbe(publicOnly)
	if strings.HasPrefix(trimmed, "did:") {
		if _, err := syntax.ParseDID(trimmed); err != nil {
			return "", nil, fmt.Errorf("invalid DID %q: %w", trimmed, err)
		}
		ident, err := resolver.ResolveDID(ctx, trimmed)
		if err != nil {
			return "", nil, err
		}
		return ident.DID.String(), ident, nil
	}
	ident, err := resolver.ResolveHandle(ctx, trimmed)
	if err != nil {
		return "", nil, err
	}
	return ident.DID.String(), ident, nil
}

func (s *Client) resolveRecordHost(ctx context.Context, did string, publicOnly bool) (recordHostEndpoint, error) {
	ident, err := s.resolverForProbe(publicOnly).ResolveDID(ctx, did)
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
		endpoint, err := ParseTangledKnotServiceEndpoint(svc.URL)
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

func (s *Client) getRecordFromHost(ctx context.Context, endpoint recordHostEndpoint, repo, collection, rkey string, publicOnly bool) (*atproto.GetRecordOutput, error) {
	if endpoint.kind == "knot" {
		return s.readKnotRecord(ctx, endpoint.host, repo, collection, rkey, publicOnly)
	}
	pds, err := s.recordPDSClient(ctx, repo, endpoint.url, publicOnly)
	if err != nil {
		return nil, err
	}
	return pds.GetRecord(ctx, repo, collection, rkey)
}

func (s *Client) listRecordsFromHost(ctx context.Context, endpoint recordHostEndpoint, repo, collection string, opts atproto.ListRecordsOpts, publicOnly bool) (*atproto.ListRecordsOutput, error) {
	if endpoint.kind == "knot" {
		page, err := s.knotProbeClient(endpoint.host, publicOnly).ListRecords(ctx, repo, collection, opts)
		if err == nil {
			return page, nil
		}
		authed, fallbackErr := s.fallbackPrivateKnotReader(ctx, endpoint.host, repo, "com.atproto.repo.listRecords", publicOnly, err)
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		return authed.ListRecords(ctx, repo, collection, opts)
	}
	pds, err := s.recordPDSClient(ctx, repo, endpoint.url, publicOnly)
	if err != nil {
		return nil, err
	}
	return pds.ListRecords(ctx, repo, collection, opts)
}

func (s *Client) recordPDSClient(ctx context.Context, did, pdsURL string, publicOnly bool) (PDSClient, error) {
	if publicOnly {
		allowPrivate := isApprovedPrivateEndpoint(pdsURL, os.Getenv("TG_KNOT_ALLOW_PRIVATE"))
		u, err := url.Parse(pdsURL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && (!allowPrivate || u.Scheme != "http")) {
			return nil, fmt.Errorf("restricted record read requires an https PDS origin, got %q", pdsURL)
		}
		return atproto.NewPublic(pdsURL, atproto.NewRestrictedHTTPClient(s.RequestTimeout(), allowPrivate)), nil
	}
	pds, _, err := s.Sessions.PublicPDS(ctx, did)
	return pds, err
}

func collectAllRecordVersions(ctx context.Context, client KnotClient, uri string) ([]knot.RecordVersion, error) {
	var all []knot.RecordVersion
	seenCursors := make(map[string]bool)
	cursor := ""
	for range MaxRecordHistoryPages {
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
	return nil, fmt.Errorf("record history exceeded %d pages", MaxRecordHistoryPages)
}

type ParsedAttestation struct {
	URI        string
	Editor     string
	SubjectURI string
	SubjectCID string
	Change     string
}

func (s *Client) loadEditorAttestations(
	ctx context.Context,
	uri string,
	versions []knot.RecordVersion,
	publicOnly bool,
) ([]ParsedAttestation, []RecordHistoryUnread) {
	if len(versions) == 0 {
		return nil, nil
	}
	editors := uniqueVersionEditors(versions)
	var found []ParsedAttestation
	var unread []RecordHistoryUnread
	for _, editor := range editors {
		editorVersions := versionsForEditor(versions, editor)
		if len(editorVersions) == 0 {
			continue
		}
		items, err := s.listEditorAttestationsForURI(ctx, editor, uri, editorVersions, publicOnly)
		found = append(found, items...)
		if err != nil {
			unread = append(unread, RecordHistoryUnread{Editor: editor, Error: err.Error()})
		}
	}
	return found, unread
}

func versionsForEditor(versions []knot.RecordVersion, editor string) []knot.RecordVersion {
	var matched []knot.RecordVersion
	for _, v := range versions {
		if v.Editor == editor && v.CID != "" {
			matched = append(matched, v)
		}
	}
	return matched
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

func (s *Client) listEditorAttestationsForURI(
	ctx context.Context,
	editor, targetURI string,
	editorVersions []knot.RecordVersion,
	publicOnly bool,
) ([]ParsedAttestation, error) {
	pdsURL, err := s.resolverForProbe(publicOnly).ResolvePDS(ctx, editor)
	if err != nil {
		return nil, err
	}
	pds, err := s.recordPDSClient(ctx, editor, pdsURL, publicOnly)
	if err != nil {
		return nil, err
	}
	var matches []ParsedAttestation
	seenCursors := make(map[string]bool)
	cursor := ""
	for range MaxRecordHistoryPages {
		page, pageErr := pds.ListRecords(ctx, editor, tangled.AttestationCollection, atproto.ListRecordsOpts{
			Limit:  100,
			Cursor: cursor,
		})
		if pageErr != nil {
			return matches, pageErr
		}
		matches = append(matches, filterAttestationPage(editor, targetURI, page.Records)...)
		if allVersionsMatched(editorVersions, matches) {
			return matches, nil
		}
		nextCursor, done, cursorErr := NextPaginationCursor(page.Cursor, len(page.Records), seenCursors, "attestation")
		if cursorErr != nil {
			return matches, cursorErr
		}
		if done {
			return matches, nil
		}
		cursor = nextCursor
	}
	return matches, fmt.Errorf("attestation scan exceeded %d pages", MaxRecordHistoryPages)
}

func allVersionsMatched(versions []knot.RecordVersion, attestations []ParsedAttestation) bool {
	for _, v := range versions {
		if MatchVersionAttestation(v, attestations) == nil {
			return false
		}
	}
	return true
}

func filterAttestationPage(editor, targetURI string, records []atproto.RecordItem) []ParsedAttestation {
	var matches []ParsedAttestation
	for _, rec := range records {
		att, ok := decodeAttestationRecord(editor, rec)
		if !ok {
			continue
		}
		if att.SubjectURI == targetURI {
			matches = append(matches, att)
		}
	}
	return matches
}

func decodeAttestationRecord(editor string, rec atproto.RecordItem) (ParsedAttestation, bool) {
	raw, err := json.Marshal(rec.Value)
	if err != nil {
		return ParsedAttestation{}, false
	}
	var body struct {
		Subject struct {
			URI string `json:"uri"`
			CID string `json:"cid"`
		} `json:"subject"`
		Change string `json:"change"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ParsedAttestation{}, false
	}
	if body.Subject.URI == "" || body.Subject.CID == "" {
		return ParsedAttestation{}, false
	}
	return ParsedAttestation{
		URI:        rec.URI,
		Editor:     editor,
		SubjectURI: body.Subject.URI,
		SubjectCID: body.Subject.CID,
		Change:     body.Change,
	}, true
}

func buildRecordHistoryEntries(
	ctx context.Context,
	client KnotClient,
	uri string,
	versions []knot.RecordVersion,
	attestations []ParsedAttestation,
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
		if att := MatchVersionAttestation(version, attestations); att != nil {
			entry.Attested = true
			entry.AttestationURI = att.URI
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func MatchVersionAttestation(version knot.RecordVersion, attestations []ParsedAttestation) *ParsedAttestation {
	if version.CID == "" {
		return nil
	}
	var cidOnlyMatch *ParsedAttestation
	for i := range attestations {
		att := &attestations[i]
		if att.Editor != version.Editor || att.SubjectCID != version.CID {
			continue
		}
		if att.Change != "" {
			if att.Change == version.ChangeID {
				return att
			}
			continue
		}
		if cidOnlyMatch == nil {
			cidOnlyMatch = att
		}
	}
	return cidOnlyMatch
}

// SearchRepos searches Tangled's indexed repositories.
func (s *Client) SearchRepos(ctx context.Context, query string, limit int64) (*RepoListResult, error) {
	if query == "" {
		return nil, errors.New("search query cannot be empty")
	}
	if limit < 0 {
		return nil, errors.New("search limit cannot be negative")
	}
	result, err := s.Appview.Search(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	items := make([]RepoItem, 0, len(result.Hits))
	var warnings []RecordWarning
	for _, hit := range result.Hits {
		item, warning, include := s.decodeSearchHit(ctx, hit)
		if warning != nil {
			warnings = append(warnings, *warning)
		}
		if include {
			items = append(items, item)
		}
	}
	list := &RepoListResult{Items: items, Warnings: warnings}
	s.EnrichRepoList(ctx, list)
	return list, nil
}

func (s *Client) decodeSearchHit(ctx context.Context, hit tangled.SearchHit) (RepoItem, *RecordWarning, bool) {
	if hit.URI == "" || hit.Value == nil {
		return RepoItem{}, &RecordWarning{URI: hit.URI, Error: "search result is null or malformed"}, false
	}
	if hit.NSID != tangled.RepoCollection {
		return RepoItem{}, nil, false
	}
	data, err := json.Marshal(hit.Value)
	if err != nil {
		return RepoItem{}, &RecordWarning{URI: hit.URI, Error: fmt.Sprintf("encode repository search result: %v", err)}, false
	}
	var record tangled.Manifest
	if err = json.Unmarshal(data, &record); err != nil {
		return RepoItem{}, &RecordWarning{URI: hit.URI, Error: fmt.Sprintf("decode repository search result: %v", err)}, false
	}
	name := record.Declaration.Name
	if name == "" {
		name = ExtractRKey(hit.URI)
	}
	ownerDID := record.Declaration.Owner
	author := ownerDID
	if ident, resolveErr := s.Resolver.ResolveDID(ctx, ownerDID); resolveErr == nil {
		author = ident.Handle.String()
	}
	return RepoItem{
		Name: name, URI: hit.URI, Author: author,
		Description: StringValue(record.Description),
		CreatedAt:   record.CreatedAt, RepoDid: ExtractDID(hit.URI),
	}, nil, true
}

// EnrichRepoList resolves hosts and star counts concurrently, keeping warnings in repository order.
func (s *Client) EnrichRepoList(ctx context.Context, list *RepoListResult) {
	const maxWorkers = 8
	warnings := make([][]RecordWarning, len(list.Items))
	var wg sync.WaitGroup
	sem := make(chan struct{}, maxWorkers)
	for i := range list.Items {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			warnings[i] = s.enrichRepoItem(ctx, &list.Items[i])
		})
	}
	wg.Wait()
	for _, itemWarnings := range warnings {
		list.Warnings = append(list.Warnings, itemWarnings...)
	}
}

func (s *Client) enrichRepoItem(ctx context.Context, item *RepoItem) []RecordWarning {
	var warnings []RecordWarning
	host, err := s.RepositoryHost(ctx, item.RepoDid)
	if err != nil {
		warnings = append(warnings, RecordWarning{URI: item.URI, Error: err.Error()})
	} else {
		item.Knot = host
	}
	stars, err := s.Appview.CountStars(ctx, item.RepoDid)
	if err != nil {
		warnings = append(warnings, RecordWarning{URI: item.URI, Error: fmt.Sprintf("count stars: %v", err)})
		return warnings
	}
	item.Stars = stars
	return warnings
}
