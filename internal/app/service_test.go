package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/internal/tangledlex"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

type testResolver struct {
	identity   *identity.Identity
	identities map[string]*identity.Identity
	pdsURL     string
}

func (r testResolver) ResolveHandle(_ context.Context, handle string) (*identity.Identity, error) {
	if found := r.identities[handle]; found != nil {
		return found, nil
	}
	if r.identity != nil {
		return r.identity, nil
	}
	return repositoryIdentity("did:plc:owner", "owner.test", "https://knot.example"), nil
}

func (r testResolver) ResolveDID(_ context.Context, did string) (*identity.Identity, error) {
	if found := r.identities[did]; found != nil {
		return found, nil
	}
	if r.identity != nil {
		return r.identity, nil
	}
	return repositoryIdentity(did, "owner.test", "https://knot.example"), nil
}

func (r testResolver) ResolvePDS(context.Context, string) (string, error) {
	if r.pdsURL != "" {
		return r.pdsURL, nil
	}
	return "https://pds.example", nil
}

func TestListOptions(t *testing.T) {
	service := testService(nil, nil, nil)

	issueOptions, err := service.issueListOptions(context.Background(), ListOptions{
		Author: "alice.test",
		State:  "open",
		Limit:  20,
		Order:  "asc",
	})
	if err != nil {
		t.Fatalf("issueListOptions() error = %v", err)
	}
	want := tangled.ListOpts{Author: "did:plc:owner", State: "open", Limit: defaultListLimit, MaxItems: 20, Order: "asc"}
	if !reflect.DeepEqual(issueOptions, want) {
		t.Fatalf("issueListOptions() = %#v, want %#v", issueOptions, want)
	}

	pullOptions, err := service.pullListOptions(context.Background(), ListOptions{Author: "did:plc:alice", State: "merged"})
	if err != nil {
		t.Fatalf("pullListOptions() error = %v", err)
	}
	if pullOptions.Author != "did:plc:alice" || pullOptions.State != "merged" {
		t.Fatalf("pullListOptions() = %#v", pullOptions)
	}

	for _, options := range []ListOptions{{State: "merged"}, {Order: "newest"}, {Limit: -1}} {
		if _, err := service.issueListOptions(context.Background(), options); err == nil {
			t.Fatalf("issueListOptions(%#v) succeeded, want validation error", options)
		}
	}
}

type testSessions struct {
	pds           pdsClient
	api           *atclient.APIClient
	hasScope      bool
	isOAuth       bool
	oauthScopeErr error
}

func (s testSessions) AuthenticatedPDS(context.Context) (pdsClient, string, error) {
	return s.pds, "did:plc:owner", nil
}

func (s testSessions) PublicPDS(context.Context, string) (pdsClient, string, error) {
	return s.pds, "did:plc:owner", nil
}

func (s testSessions) APIClient(context.Context) (*atclient.APIClient, error) {
	if s.api == nil {
		return nil, errors.New("not implemented")
	}
	return s.api, nil
}

func (s testSessions) OAuthSessionHasScope(context.Context, string) (bool, bool, error) {
	return s.hasScope, s.isOAuth, s.oauthScopeErr
}

type testPDS struct {
	getRecordHook             func(string, string) (*atproto.GetRecordOutput, error)
	claims                    map[string]string
	puts                      []atproto.PutRecordInput
	deletes                   []atproto.DeleteRecordInput
	record                    *atproto.GetRecordOutput
	getErr                    error
	records                   []atproto.RecordItem
	putErr                    error
	putHook                   func(context.Context)
	uploadBlob                *atproto.Blob
	uploadErr                 error
	listErr                   error
	listCalls                 int
	listOptions               []atproto.ListRecordsOpts
	getCalls                  int
	serviceAuthCalls          int
	serviceAuthAudiences      []string
	serviceAuthLexiconMethods []string
	serviceAuthErr            error
	latestCommit              *atproto.LatestCommit
	latestCommitErr           error
}

func (p *testPDS) GetLatestCommit(context.Context, string) (*atproto.LatestCommit, error) {
	if p.latestCommitErr != nil {
		return nil, p.latestCommitErr
	}
	if p.latestCommit != nil {
		return p.latestCommit, nil
	}
	return &atproto.LatestCommit{CID: testCID, Rev: "3m7k6x2abc222", Time: "2026-10-01T00:00:00Z"}, nil
}

func (p *testPDS) PutRecord(ctx context.Context, input atproto.PutRecordInput) (string, string, error) {
	if p.putHook != nil {
		p.putHook(ctx)
	}
	p.puts = append(p.puts, input)
	if p.putErr != nil {
		return "", "", p.putErr
	}
	if strings.HasPrefix(input.Collection, "org.tangled.") {
		if err := tangledlex.ValidateRecord(input.Collection, input.Record); err != nil {
			return "", "", err
		}
	}
	return fmt.Sprintf("at://%s/%s/%s", input.Repo, input.Collection, input.Rkey), testCID, nil
}

func (p *testPDS) DeleteRecord(_ context.Context, input atproto.DeleteRecordInput) error {
	p.deletes = append(p.deletes, input)
	return nil
}

func (p *testPDS) UploadBlob(context.Context, []byte, string) (*atproto.Blob, error) {
	if p.uploadErr != nil {
		return nil, p.uploadErr
	}
	if p.uploadBlob != nil {
		return p.uploadBlob, nil
	}
	return nil, errors.New("not implemented")
}

func (p *testPDS) GetRecord(_ context.Context, _, collection, key string) (*atproto.GetRecordOutput, error) {
	p.getCalls++
	if p.getRecordHook != nil {
		return p.getRecordHook(collection, key)
	}
	if p.getErr != nil {
		return nil, p.getErr
	}
	if p.record != nil {
		return p.record, nil
	}
	return &atproto.GetRecordOutput{CID: cidPointer(), Value: map[string]any{"$type": tangled.DeclarationCollection, "repo": func() string {
		if did := p.claims[key]; did != "" {
			return did
		}
		return "did:plc:repo"
	}(), "createdAt": "2026-10-01T00:00:00Z"}}, nil
}

func (p *testPDS) ListRecords(_ context.Context, _, _ string, opts atproto.ListRecordsOpts) (*atproto.ListRecordsOutput, error) {
	p.listCalls++
	p.listOptions = append(p.listOptions, opts)
	if p.listErr != nil {
		return nil, p.listErr
	}
	records := p.records
	var cursor *string
	if opts.Limit > 0 && int64(len(records)) > opts.Limit {
		records = records[:opts.Limit]
	}
	if len(records) > 0 {
		lastRecordKey := "last-record"
		cursor = &lastRecordKey
	}
	return &atproto.ListRecordsOutput{Records: records, Cursor: cursor}, nil
}

func (p *testPDS) ListAllRecords(context.Context, string, string, atproto.ListRecordsOpts) ([]atproto.RecordItem, error) {
	p.listCalls++
	return p.records, p.listErr
}

func (p *testPDS) GetServiceAuth(_ context.Context, audience, lexiconMethod string) (string, error) {
	p.serviceAuthCalls++
	p.serviceAuthAudiences = append(p.serviceAuthAudiences, audience)
	p.serviceAuthLexiconMethods = append(p.serviceAuthLexiconMethods, lexiconMethod)
	return "token", p.serviceAuthErr
}

type testGit struct {
	branch             string
	branchErr          error
	branchCalls        int
	branchDir          string
	branchHook         func(string) (string, error)
	commit             string
	commits            map[string]string
	resolveCalls       []string
	commitMessages     map[string]string
	commitMessage      string
	commitMessageErr   error
	commitMessageCalls []string
	patch              []byte
	patchErr           error
	patchBase          string
	patchHead          string
	pullBases          map[string]gitutil.PullBase
	pullBaseInputs     []string
	cloneErr           error
	pushErr            error
	clones             []gitutil.CloneRepoParams
	pushes             []gitutil.PushNewRepoParams
	repoCandidates     []gitutil.RepoContext
	detectDir          string
	detectBranch       string
	detectErr          error
	ensureRepoErr      error
	configureAuthErr   error
	pinnedErr          error
	configuredAuths    []gitutil.ConfigureGitAuthParams
	pushRemoteStatus   gitutil.PushRemoteStatus
	checkPushErr       error
	pinnedAccount      string
	remoteInspection   gitutil.RemoteInspection
	inspectRemotesErr  error
	setPreferredInput  string
	setPreferredClear  []string
	setPreferredErr    error
	unsetPreferredRes  gitutil.PreferredRemoteClear
	unsetPreferredErr  error
	repoKind           gitutil.RepoKind
	candidateBranches  []string
	candidateErr       error
	candidateOnto      []string
}

func (g *testGit) CloneRepo(_ context.Context, input gitutil.CloneRepoParams) error {
	g.clones = append(g.clones, input)
	return g.cloneErr
}

func (g *testGit) PushNewRepo(_ context.Context, input gitutil.PushNewRepoParams) error {
	g.pushes = append(g.pushes, input)
	return g.pushErr
}
func (g *testGit) CheckoutPatch(context.Context, gitutil.CheckoutPatchParams) error { return nil }
func (g *testGit) GeneratePatch(_ context.Context, _, base, head string) ([]byte, error) {
	g.patchBase = base
	g.patchHead = head
	if g.patchErr != nil {
		return nil, g.patchErr
	}
	if g.patch != nil {
		return g.patch, nil
	}
	return nil, errors.New("not implemented")
}

func (g *testGit) RepoKind(context.Context, string) (gitutil.RepoKind, error) {
	return g.repoKind, nil
}

func (g *testGit) CurrentBranch(_ context.Context, dir string) (string, error) {
	g.branchCalls++
	g.branchDir = dir
	if g.branchHook != nil {
		return g.branchHook(dir)
	}
	if g.branchErr != nil {
		return "", g.branchErr
	}
	return g.branch, nil
}

func (g *testGit) CandidateBranches(_ context.Context, _, onto string) ([]string, error) {
	g.candidateOnto = append(g.candidateOnto, onto)
	if g.candidateErr != nil {
		return nil, g.candidateErr
	}
	if g.candidateBranches != nil {
		return g.candidateBranches, nil
	}
	if g.branch != "" {
		return []string{g.branch}, nil
	}
	return nil, nil
}

func (g *testGit) ResolveCommit(_ context.Context, _, revision string) (string, error) {
	g.resolveCalls = append(g.resolveCalls, revision)
	if g.commits != nil {
		commit, found := g.commits[revision]
		if !found {
			return "", errors.New("commit is not available locally")
		}
		return commit, nil
	}
	if g.commit == "" {
		return "", errors.New("commit is not available locally")
	}
	return g.commit, nil
}

func (g *testGit) ResolvePullBase(_ context.Context, _, base string) (gitutil.PullBase, error) {
	g.pullBaseInputs = append(g.pullBaseInputs, base)
	resolved, found := g.pullBases[base]
	if !found {
		return gitutil.PullBase{}, errors.New("not implemented")
	}
	return resolved, nil
}

func (g *testGit) DefaultPullBase(context.Context, string) (gitutil.PullBase, error) {
	resolved, found := g.pullBases[""]
	if !found {
		return gitutil.PullBase{}, errors.New("not implemented")
	}
	return resolved, nil
}

func (g *testGit) DetectRepoCandidatesFromCWD(context.Context) ([]gitutil.RepoContext, error) {
	return g.repoCandidates, g.detectErr
}

func (g *testGit) DetectPushRepoCandidates(_ context.Context, dir, branch string) ([]gitutil.RepoContext, error) {
	g.detectDir = dir
	g.detectBranch = branch
	return g.repoCandidates, g.detectErr
}

func (g *testGit) EnsureGitRepository(context.Context) error {
	return g.ensureRepoErr
}

func (g *testGit) ConfigureGitAuth(_ context.Context, params gitutil.ConfigureGitAuthParams) error {
	if g.configureAuthErr != nil {
		return g.configureAuthErr
	}
	g.configuredAuths = append(g.configuredAuths, params)
	if params.PinnedAccount != "" {
		g.pinnedAccount = params.PinnedAccount
	}
	return nil
}

func (g *testGit) CheckHTTPSPushRemotes(context.Context, string) (gitutil.PushRemoteStatus, error) {
	return g.pushRemoteStatus, g.checkPushErr
}

func (g *testGit) PinnedAccount(context.Context) (string, error) {
	return g.pinnedAccount, g.pinnedErr
}

func (g *testGit) InspectRemotes(context.Context) (gitutil.RemoteInspection, error) {
	return g.remoteInspection, g.inspectRemotesErr
}

func (g *testGit) SetPreferredRemote(_ context.Context, remote string) ([]string, error) {
	g.setPreferredInput = remote
	return g.setPreferredClear, g.setPreferredErr
}

func (g *testGit) UnsetPreferredRemote(context.Context) (gitutil.PreferredRemoteClear, error) {
	return g.unsetPreferredRes, g.unsetPreferredErr
}

type testKnotFactory struct {
	client       knotClient
	hosts        []string
	allowPrivate []bool
}

func (f *testKnotFactory) New(host, _ string) knotClient {
	f.hosts = append(f.hosts, host)
	return f.client
}

func (f *testKnotFactory) NewPublic(host string) knotClient {
	f.hosts = append(f.hosts, host)
	return f.client
}

func (f *testKnotFactory) NewRestricted(host string, allowPrivate bool) knotClient {
	f.hosts = append(f.hosts, host)
	f.allowPrivate = append(f.allowPrivate, allowPrivate)
	return f.client
}

type testKnot struct {
	uploadCalls             int
	uploadErr               error
	uploadCIDs              []string
	uploadMimes             []string
	uploadHook              func(call int) error
	importStatus            *knot.ImportStatus
	importErr               error
	importCalls             int
	setDefaultBranchErr     error
	setDefaultBranchInput   knot.SetDefaultBranchInput
	defaultBranch           *knot.DefaultBranch
	gitRefs                 *knot.GitRefs
	gitRefsErr              error
	gitRefsCalls            int
	defaultBranchErr        error
	deleteErr               error
	deleteCalls             int
	deleteInput             knot.DeleteRepoInput
	procedureErr            error
	procedureInputs         []map[string]any
	procedureMethods        []string
	records                 map[string]*atproto.GetRecordOutput
	recordErr               error
	capabilities            []string
	legacy                  bool
	probeErr                error
	receipt                 knot.Receipt
	createInput             knot.CreateRepoInput
	createCalls             int
	createErr               error
	refreshLeaseCalls       int
	refreshLeaseRepos       []string
	refreshLeaseErr         error
	mintLinkURL             string
	mintLinkErr             error
	mintLinkCalls           int
	latestCommit            *atproto.LatestCommit
	latestCommitErr         error
	health                  *knot.Health
	healthErr               error
	members                 []knot.Member
	membersErr              error
	gitTree                 *knot.GitTree
	gitTreeErr              error
	gitCommits              *knot.GitCommitList
	gitCommitsErr           error
	gitBranches             *knot.GitBranchList
	gitBranchesErr          error
	gitTags                 *knot.GitTagList
	gitTagsHook             func(repoDID string, limit int, cursor string) (*knot.GitTagList, error)
	gitTagsErr              error
	gitArchive              []byte
	gitArchiveErr           error
	listRecords             []atproto.RecordItem
	listRecordsByCollection map[string][]atproto.RecordItem
	listRecordsCursor       string
	listRecordsErr          error
}

func (k *testKnot) GetLatestCommit(context.Context, string) (*atproto.LatestCommit, error) {
	if k.latestCommitErr != nil {
		return nil, k.latestCommitErr
	}
	if k.latestCommit != nil {
		return k.latestCommit, nil
	}
	return &atproto.LatestCommit{CID: testCID, Rev: "3m7k6x2abc222", Time: "2026-10-01T00:00:00Z"}, nil
}

func (k *testKnot) Health(context.Context) (*knot.Health, error) {
	if k.healthErr != nil {
		return nil, k.healthErr
	}
	if k.health != nil {
		return k.health, nil
	}
	return &knot.Health{Status: 200, LatencyMs: 5}, nil
}

func (k *testKnot) ListMembers(context.Context, string, int, string) (*knot.MemberList, error) {
	if k.membersErr != nil {
		return nil, k.membersErr
	}
	return &knot.MemberList{Members: k.members}, nil
}

func (k *testKnot) GetTree(context.Context, string, string, string) (*knot.GitTree, error) {
	if k.gitTreeErr != nil {
		return nil, k.gitTreeErr
	}
	if k.gitTree != nil {
		return k.gitTree, nil
	}
	return &knot.GitTree{}, nil
}

func (k *testKnot) ListCommits(context.Context, string, string, string, int) (*knot.GitCommitList, error) {
	if k.gitCommitsErr != nil {
		return nil, k.gitCommitsErr
	}
	if k.gitCommits != nil {
		return k.gitCommits, nil
	}
	return &knot.GitCommitList{}, nil
}

func (k *testKnot) ListBranches(context.Context, string, int) (*knot.GitBranchList, error) {
	if k.gitBranchesErr != nil {
		return nil, k.gitBranchesErr
	}
	if k.gitBranches != nil {
		return k.gitBranches, nil
	}
	return &knot.GitBranchList{}, nil
}

func (k *testKnot) ListTags(_ context.Context, repoDID string, limit int, cursor string) (*knot.GitTagList, error) {
	if k.gitTagsHook != nil {
		return k.gitTagsHook(repoDID, limit, cursor)
	}
	if k.gitTagsErr != nil {
		return nil, k.gitTagsErr
	}
	if k.gitTags != nil {
		return k.gitTags, nil
	}
	return &knot.GitTagList{}, nil
}

func (k *testKnot) GetArchive(context.Context, string, string, string, string) (io.ReadCloser, error) {
	if k.gitArchiveErr != nil {
		return nil, k.gitArchiveErr
	}
	return io.NopCloser(bytes.NewReader(k.gitArchive)), nil
}

func (k *testKnot) ListRecords(_ context.Context, _, collection string, _ atproto.ListRecordsOpts) (*atproto.ListRecordsOutput, error) {
	if k.listRecordsErr != nil {
		return nil, k.listRecordsErr
	}
	records := k.listRecords
	if k.listRecordsByCollection != nil {
		records = k.listRecordsByCollection[collection]
	}
	var cur *string
	if k.listRecordsCursor != "" {
		c := k.listRecordsCursor
		cur = &c
	}
	return &atproto.ListRecordsOutput{Records: records, Cursor: cur}, nil
}

func (k *testKnot) RefreshLease(_ context.Context, repoDID string) ([]knot.SpaceLease, error) {
	k.refreshLeaseCalls++
	k.refreshLeaseRepos = append(k.refreshLeaseRepos, repoDID)
	if k.refreshLeaseErr != nil {
		return nil, k.refreshLeaseErr
	}
	return []knot.SpaceLease{{Indexer: "did:web:api.tangled.org", ExpiresAt: "2026-12-10T00:00:00Z"}}, nil
}

func (k *testKnot) MintLink(_ context.Context, repoDID, method string, _ map[string]any) (*knot.MintedLink, error) {
	k.mintLinkCalls++
	if k.mintLinkErr != nil {
		return nil, k.mintLinkErr
	}
	linkURL := k.mintLinkURL
	if linkURL == "" {
		linkURL = "https://user:secret@knot.example/" + repoDID
	}
	return &knot.MintedLink{URL: linkURL, ExpiresAt: "2026-12-03T19:00:00Z"}, nil
}

func (k *testKnot) CreateRepo(_ context.Context, input knot.CreateRepoInput) (string, error) {
	k.createCalls++
	k.createInput = input
	return "did:plc:repo", k.createErr
}

func (k *testKnot) DeleteRepo(_ context.Context, input knot.DeleteRepoInput) error {
	k.deleteCalls++
	k.deleteInput = input
	return k.deleteErr
}

func (k *testKnot) SetDefaultBranch(_ context.Context, input knot.SetDefaultBranchInput) error {
	k.setDefaultBranchInput = input
	return k.setDefaultBranchErr
}

func (k *testKnot) GetDefaultBranch(context.Context, string) (*knot.DefaultBranch, error) {
	if k.defaultBranchErr != nil {
		return nil, k.defaultBranchErr
	}
	if k.defaultBranch == nil {
		return &knot.DefaultBranch{Name: "main"}, nil
	}
	return k.defaultBranch, nil
}

func (k *testKnot) GetGitRefs(ctx context.Context, repo string) (*knot.GitRefs, error) {
	k.gitRefsCalls++
	if k.gitRefsErr != nil {
		return nil, k.gitRefsErr
	}
	if k.gitRefs != nil {
		return k.gitRefs, nil
	}
	branch, err := k.GetDefaultBranch(ctx, repo)
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	if branch.Hash != "" {
		refs["refs/heads/"+branch.Name] = branch.Hash
	}
	return &knot.GitRefs{DefaultBranch: branch.Name, Refs: refs}, nil
}

func (k *testKnot) DescribeKnot(context.Context) (*knot.Description, error) {
	caps := k.capabilities
	if caps == nil {
		caps = []string{"knot-social-writes"}
	}
	return &knot.Description{DID: "did:web:knot.example", Capabilities: caps, Legacy: k.legacy}, k.probeErr
}

func (k *testKnot) GetRecord(_ context.Context, repo, collection, rkey string) (*atproto.GetRecordOutput, error) {
	if k.recordErr != nil {
		return nil, k.recordErr
	}
	if record := k.records[collection+"/"+rkey]; record != nil {
		return record, nil
	}
	return &atproto.GetRecordOutput{URI: "at://" + repo + "/" + collection + "/" + rkey, CID: cidPointer(), Value: map[string]any{"$type": collection, "title": map[string]any{"$type": "org.tangled.markup.markdown#inline", "text": "Original"}, "state": "open", "createdAt": "2026-10-01T00:00:00Z"}}, nil
}

func (k *testKnot) Procedure(_ context.Context, method string, input, out any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	var body map[string]any
	_ = json.Unmarshal(data, &body)
	k.procedureInputs = append(k.procedureInputs, body)
	k.procedureMethods = append(k.procedureMethods, method)
	if k.procedureErr != nil {
		return k.procedureErr
	}
	if method == "org.tangled.repo.mintToken" {
		return json.Unmarshal([]byte(`{"token":"repo-token"}`), out)
	}
	receipt := k.receipt
	if receipt.URI == "" {
		collection, _ := body["collection"].(string)
		if method == "org.tangled.review.submitPatch" {
			collection = "org.tangled.review.patch"
		}
		key, _ := body["rkey"].(string)
		if key == "" {
			key = "3m2zq4c6pmk2a"
		}
		receipt = knot.Receipt{URI: "at://did:plc:repo/" + collection + "/" + key, CID: testCID, Change: strings.Repeat("a", 40)}
	}
	data, err = json.Marshal(receipt)
	if err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

type testAppview struct {
	awaitErr         error
	formatHook       func(string, string, string)
	formatBody       []byte
	formatBodySet    bool
	formatErr        error
	patches          []tangled.Patch
	listPatchesHook  func(string) ([]tangled.Patch, error)
	listPatchesErr   error
	viewerToken      *tangled.ViewerToken
	viewerTokenErr   error
	pocket           map[string]json.RawMessage
	pocketGetErr     error
	pocketPutErr     error
	pocketDeleteErr  error
	pocketPutHook    func(collection, rkey string, record any)
	pocketDeleteHook func(collection, rkey string)
	ref              string
	refs             map[string]map[string]string
	refErr           error
	mergeBase        string
	mergeBaseErr     error
	mergeBaseHook    func([]string, string, string)
	mergeErr         error
	mergeHook        func(string, any)
	ticket           *tangled.ListItem
	getTicketHook    func(string) (*tangled.ListItem, error)
	repo             *tangled.Repo
	repos            map[string]*tangled.Repo
	repoErr          error
	getRepoHook      func(string)
	getRepoByDIDHook func(string)
	repoByDID        *tangled.Repo
	repoByDIDErr     error
	issues           *tangled.List
	pulls            *tangled.List
	comments         []tangled.CommentView
	reactions        []tangled.ReactionView
	reactionsErr     error
	search           *tangled.SearchResult
	stars            int64
	blob             []byte
	blobErr          error
	blobHook         func(repoDid, path string) ([]byte, error)
	gitTree          *tangled.GitTree
	gitTreeErr       error
	gitCommits       *tangled.GitCommitList
	gitCommitsErr    error
	gitBranches      *tangled.GitBranchList
	gitBranchesErr   error
	gitTags          *tangled.GitTagList
	gitTagsHook      func(repoDID string, limit int, cursor string) (*tangled.GitTagList, error)
	gitTagsErr       error
	artifacts        *tangled.ArtifactList
	artifactsHook    func(subject string, opts tangled.ArtifactListOpts) (*tangled.ArtifactList, error)
	artifactsErr     error
	gitArchive       []byte
	gitArchiveErr    error

	listPullsHook               func(tangled.ListOpts) (*tangled.List, error)
	listIssuesHook              func(tangled.ListOpts) (*tangled.List, error)
	searchTicketsHook           func(string, tangled.TicketSearchOpts, bool) (*tangled.List, error)
	collaborators               *tangled.CollaboratorList
	collaboratorsErr            error
	profile                     *tangled.ActorProfileRecord
	profileErr                  error
	profileActivity             *tangled.ProfileActivityOutput
	profileActivityErr          error
	actorMatches                []tangled.ActorMatch
	actorMatchesErr             error
	labelDefinitionsHook        func(repoDID string) (*tangled.LabelDefinitionList, error)
	labelDefinitionsWithOptHook func(repoDID string, opts tangled.LabelDefinitionListOpts) (*tangled.LabelDefinitionList, error)
	xrpcHook                    func(tangled.XRPCRequest) (*tangled.XRPCResponse, error)
}

func (a testAppview) GetRepo(_ context.Context, uri string) (*tangled.Repo, error) {
	if a.getRepoHook != nil {
		a.getRepoHook(uri)
	}
	if repo, found := a.repos[uri]; found {
		return repo, nil
	}
	return normalizedTestRepo(a.repo), a.repoErr
}

func (a testAppview) GetRepoByDID(_ context.Context, repoDID string) (*tangled.Repo, error) {
	if a.getRepoByDIDHook != nil {
		a.getRepoByDIDHook(repoDID)
	}
	if a.repoByDID != nil || a.repoByDIDErr != nil {
		return normalizedTestRepo(a.repoByDID), a.repoByDIDErr
	}
	return normalizedTestRepo(a.repo), a.repoErr
}

func (a testAppview) GetBlob(_ context.Context, repoDID, path string) ([]byte, error) {
	if a.blobHook != nil {
		return a.blobHook(repoDID, path)
	}
	if a.blobErr != nil {
		return nil, a.blobErr
	}
	return a.blob, nil
}

func (a testAppview) GetBlobAt(ctx context.Context, repoDID, _, path string) ([]byte, error) {
	return a.GetBlob(ctx, repoDID, path)
}

func (a testAppview) GetTree(context.Context, string, string, string) (*tangled.GitTree, error) {
	if a.gitTreeErr != nil {
		return nil, a.gitTreeErr
	}
	if a.gitTree != nil {
		return a.gitTree, nil
	}
	return &tangled.GitTree{}, nil
}

func (a testAppview) ListCommitsByRef(context.Context, string, string, string, int) (*tangled.GitCommitList, error) {
	if a.gitCommitsErr != nil {
		return nil, a.gitCommitsErr
	}
	if a.gitCommits != nil {
		return a.gitCommits, nil
	}
	return &tangled.GitCommitList{}, nil
}

func (a testAppview) ListBranches(context.Context, string, int) (*tangled.GitBranchList, error) {
	if a.gitBranchesErr != nil {
		return nil, a.gitBranchesErr
	}
	if a.gitBranches != nil {
		return a.gitBranches, nil
	}
	return &tangled.GitBranchList{}, nil
}

func (a testAppview) ListTags(_ context.Context, repoDID string, limit int, cursor string) (*tangled.GitTagList, error) {
	if a.gitTagsHook != nil {
		return a.gitTagsHook(repoDID, limit, cursor)
	}
	if a.gitTagsErr != nil {
		return nil, a.gitTagsErr
	}
	if a.gitTags != nil {
		return a.gitTags, nil
	}
	return &tangled.GitTagList{}, nil
}

func (a testAppview) ListArtifacts(_ context.Context, subject string, opts tangled.ArtifactListOpts) (*tangled.ArtifactList, error) {
	if a.artifactsHook != nil {
		return a.artifactsHook(subject, opts)
	}
	if a.artifactsErr != nil {
		return nil, a.artifactsErr
	}
	if a.artifacts != nil {
		return a.artifacts, nil
	}
	return &tangled.ArtifactList{}, nil
}

func (a testAppview) GetArchive(context.Context, string, string, string, string) (io.ReadCloser, error) {
	if a.gitArchiveErr != nil {
		return nil, a.gitArchiveErr
	}
	return io.NopCloser(bytes.NewReader(a.gitArchive)), nil
}

func (testAppview) ListRepos(context.Context, string) (*tangled.RepoList, error) {
	return nil, errors.New("not implemented")
}

func (a testAppview) ListIssues(_ context.Context, _ string, options tangled.ListOpts) (*tangled.List, error) {
	if a.listIssuesHook != nil {
		return a.listIssuesHook(options)
	}
	if a.issues == nil {
		return nil, errors.New("not implemented")
	}
	return a.issues, nil
}

func (a testAppview) ListPulls(_ context.Context, _ string, options tangled.ListOpts) (*tangled.List, error) {
	if a.listPullsHook != nil {
		return a.listPullsHook(options)
	}
	if a.pulls == nil {
		return nil, errors.New("not implemented")
	}
	return a.pulls, nil
}

func (a testAppview) SearchTickets(_ context.Context, repo string, options tangled.TicketSearchOpts, pulls bool) (*tangled.List, error) {
	if a.searchTicketsHook != nil {
		return a.searchTicketsHook(repo, options, pulls)
	}
	if pulls && a.pulls != nil {
		return a.pulls, nil
	}
	if !pulls && a.issues != nil {
		return a.issues, nil
	}
	return nil, errors.New("not implemented")
}

func (a testAppview) ListCollaborators(context.Context, string) (*tangled.CollaboratorList, error) {
	if a.collaboratorsErr != nil {
		return nil, a.collaboratorsErr
	}
	if a.collaborators != nil {
		return a.collaborators, nil
	}
	return &tangled.CollaboratorList{}, nil
}

func (a testAppview) GetProfile(context.Context, string) (*tangled.ActorProfileRecord, error) {
	return a.profile, a.profileErr
}

func (a testAppview) GetProfileActivity(context.Context, string, int) (*tangled.ProfileActivityOutput, error) {
	if a.profileActivityErr != nil {
		return nil, a.profileActivityErr
	}
	if a.profileActivity != nil {
		return a.profileActivity, nil
	}
	return &tangled.ProfileActivityOutput{}, nil
}

func (a testAppview) SearchActorsTypeahead(context.Context, string, int) ([]tangled.ActorMatch, error) {
	return a.actorMatches, a.actorMatchesErr
}

func (a testAppview) ListLabelDefinitions(_ context.Context, repoDID string) (*tangled.LabelDefinitionList, error) {
	if a.labelDefinitionsHook != nil {
		return a.labelDefinitionsHook(repoDID)
	}
	return &tangled.LabelDefinitionList{}, nil
}

func (a testAppview) ListLabelDefinitionsWithOptions(ctx context.Context, repoDID string, opts tangled.LabelDefinitionListOpts) (*tangled.LabelDefinitionList, error) {
	if a.labelDefinitionsWithOptHook != nil {
		return a.labelDefinitionsWithOptHook(repoDID, opts)
	}
	return a.ListLabelDefinitions(ctx, repoDID)
}

func (a testAppview) Search(context.Context, string, int64) (*tangled.SearchResult, error) {
	if a.search == nil {
		return nil, errors.New("not implemented")
	}
	return a.search, nil
}
func (a testAppview) CountStars(context.Context, string) (int64, error) { return a.stars, nil }
func (a testAppview) CreateViewerToken(context.Context, string) (*tangled.ViewerToken, error) {
	if a.viewerTokenErr != nil {
		return nil, a.viewerTokenErr
	}
	if a.viewerToken != nil {
		return a.viewerToken, nil
	}
	return &tangled.ViewerToken{Token: "viewer-token", ExpiresAt: "2099-01-01T00:00:00Z"}, nil
}

func (a testAppview) GetPocketRecord(_ context.Context, _, collection, rkey string) (*tangled.PocketRecord, error) {
	if a.pocketGetErr != nil {
		return nil, a.pocketGetErr
	}
	if raw, ok := a.pocket[collection+"/"+rkey]; ok {
		return &tangled.PocketRecord{Value: raw}, nil
	}
	return nil, &atclient.APIError{StatusCode: 400, Name: "RecordNotFound", Message: "could not find that record"}
}

func (a testAppview) PutPocketRecord(_ context.Context, _, collection, rkey string, record any) error {
	if a.pocketPutHook != nil {
		a.pocketPutHook(collection, rkey, record)
	}
	if a.pocketPutErr != nil {
		return a.pocketPutErr
	}
	if a.pocket != nil {
		raw, err := json.Marshal(record)
		if err != nil {
			return err
		}
		a.pocket[collection+"/"+rkey] = raw
	}
	return nil
}

func (a testAppview) DeletePocketRecord(_ context.Context, _, collection, rkey string) error {
	if a.pocketDeleteHook != nil {
		a.pocketDeleteHook(collection, rkey)
	}
	if a.pocketDeleteErr != nil {
		return a.pocketDeleteErr
	}
	if a.pocket != nil {
		delete(a.pocket, collection+"/"+rkey)
	}
	return nil
}

func (a testAppview) DoXRPC(_ context.Context, req tangled.XRPCRequest) (*tangled.XRPCResponse, error) {
	if a.xrpcHook != nil {
		return a.xrpcHook(req)
	}
	return nil, errors.New("not implemented")
}

const testCID = "bafybeigdyrzt5m6b5nkn55vsgzzfw5cfs2tidw6zqugycdkyybf2z7kz4q"

func cidPointer() *syntax.CID { value := syntax.CID(testCID); return &value }
func (p *testPDS) CreateRecord(ctx context.Context, in atproto.PutRecordInput) (string, string, error) {
	return p.PutRecord(ctx, in)
}

func (g *testGit) MergeBase(context.Context, string, string, string) (string, error) {
	return strings.Repeat("b", 40), nil
}

func (g *testGit) CommitMessage(_ context.Context, _, revision string) (string, error) {
	g.commitMessageCalls = append(g.commitMessageCalls, revision)
	if g.commitMessageErr != nil {
		return "", g.commitMessageErr
	}
	if g.commitMessages != nil {
		message, found := g.commitMessages[revision]
		if !found {
			return "", errors.New("commit message not found")
		}
		return message, nil
	}
	return g.commitMessage, nil
}
func (a testAppview) AwaitRecord(context.Context, string, string) error { return a.awaitErr }
func (a testAppview) ListPatches(_ context.Context, ticket string) ([]tangled.Patch, error) {
	if a.listPatchesHook != nil {
		return a.listPatchesHook(ticket)
	}
	if a.listPatchesErr != nil {
		return nil, a.listPatchesErr
	}
	if a.patches != nil {
		return a.patches, nil
	}
	patch := tangled.Patch{URI: "at://did:plc:repo/org.tangled.review.patch/" + testCID, CID: testCID}
	patch.Value.Base.OID = strings.Repeat("b", 40)
	patch.Value.Head.OID = strings.Repeat("a", 40)
	return []tangled.Patch{patch}, nil
}

func (a testAppview) FormatPatch(_ context.Context, repo, base, head string) ([]byte, error) {
	if a.formatHook != nil {
		a.formatHook(repo, base, head)
	}
	if a.formatErr != nil {
		return nil, a.formatErr
	}
	if a.formatBodySet {
		return a.formatBody, nil
	}
	return []byte("diff --git a/file b/file\n"), nil
}

func (a testAppview) GetRef(_ context.Context, repo, ref string) (string, error) {
	if a.refErr != nil {
		return "", a.refErr
	}
	if a.ref != "" {
		return a.ref, nil
	}
	if a.refs != nil {
		if commit := a.refs[repo][ref]; commit != "" {
			return commit, nil
		}
		return "", errors.New("published ref not found")
	}
	if ref == "refs/heads/main" {
		return strings.Repeat("b", 40), nil
	}
	return strings.Repeat("a", 40), nil
}

func (a testAppview) GetMergeBase(_ context.Context, repos []string, base, head string) (string, error) {
	if a.mergeBaseHook != nil {
		a.mergeBaseHook(repos, base, head)
	}
	if a.mergeBaseErr != nil {
		return "", a.mergeBaseErr
	}
	if a.mergeBase != "" {
		return a.mergeBase, nil
	}
	return base, nil
}

func (a testAppview) Merge(_ context.Context, token string, input any) error {
	if a.mergeHook != nil {
		a.mergeHook(token, input)
	}
	return a.mergeErr
}

func (a testAppview) GetTicket(_ context.Context, uri string) (*tangled.ListItem, error) {
	if a.getTicketHook != nil {
		return a.getTicketHook(uri)
	}
	if a.ticket != nil {
		return a.ticket, nil
	}
	return nil, errors.New("not implemented")
}

func normalizedTestRepo(repo *tangled.Repo) *tangled.Repo {
	if repo == nil {
		return nil
	}
	cloned := *repo
	if cloned.OwnerDID == "" {
		cloned.OwnerDID = "did:plc:owner"
	}
	if cloned.Value.Name == nil {
		cloned.Value.Name = optionalString("example")
	}
	if cloned.Value.RepoDid == nil {
		cloned.Value.RepoDid = optionalString("did:plc:repo")
	}
	if cloned.Value.Knot == "" {
		cloned.Value.Knot = "knot.example"
	}
	return &cloned
}

func repositoryIdentity(did, handle, host string) *identity.Identity {
	return &identity.Identity{DID: syntax.DID(did), Handle: syntax.Handle(handle), Services: map[string]identity.ServiceEndpoint{"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: host}, "tangled_knot": {Type: "TangledKnot", URL: host + "/repo/tag"}}}
}

func testService(pds *testPDS, git *testGit, client *testKnot) *Service {
	if pds == nil {
		pds = &testPDS{}
	}
	if git == nil {
		git = &testGit{}
	}
	if client == nil {
		client = &testKnot{}
	}
	return &Service{resolver: testResolver{}, sessions: testSessions{pds: pds}, git: git, knot: &testKnotFactory{client: client}, appview: testAppview{repo: &tangled.Repo{URI: "at://did:plc:repo/org.tangled.repo.manifest/self", Value: tangled.RepoMetadata{RepoDid: optionalString("did:plc:repo"), Knot: "knot.example"}}}, attestationDirectory: ""}
}

func (s testSessions) CurrentDID(context.Context) (string, error) { return "did:plc:owner", nil }

func (k *testKnot) GetImportStatus(context.Context, string) (*knot.ImportStatus, error) {
	k.importCalls++
	if k.importStatus == nil {
		return &knot.ImportStatus{Status: "present"}, k.importErr
	}
	return k.importStatus, k.importErr
}

func (k *testKnot) UploadBlob(_ context.Context, data []byte, mimeType string) (*atproto.Blob, error) {
	idx := k.uploadCalls
	k.uploadCalls++
	k.uploadMimes = append(k.uploadMimes, mimeType)
	if k.uploadHook != nil {
		if err := k.uploadHook(k.uploadCalls); err != nil {
			return nil, err
		}
	}
	if k.uploadErr != nil {
		return nil, k.uploadErr
	}
	cid := testCID
	if idx < len(k.uploadCIDs) {
		cid = k.uploadCIDs[idx]
	}
	return &atproto.Blob{Type: "blob", Ref: map[string]string{"$link": cid}, MimeType: mimeType, Size: int64(len(data))}, nil
}

func (a testAppview) ListComments(context.Context, string) ([]tangled.CommentView, error) {
	if a.comments != nil {
		return a.comments, nil
	}
	return []tangled.CommentView{}, nil
}

func (a testAppview) ListReactions(context.Context, string) ([]tangled.ReactionView, error) {
	if a.reactionsErr != nil {
		return nil, a.reactionsErr
	}
	if a.reactions != nil {
		return a.reactions, nil
	}
	return []tangled.ReactionView{}, nil
}

func (k *testKnot) ListRecordVersions(context.Context, string, string) (*knot.RecordVersions, error) {
	return nil, errors.New("history not configured")
}

func (k *testKnot) GetRecordVersion(context.Context, string, string) (json.RawMessage, error) {
	return nil, errors.New("history not configured")
}

func (a testAppview) ListCommentsPage(context.Context, string, string) (*tangled.CommentPage, error) {
	return &tangled.CommentPage{}, nil
}
