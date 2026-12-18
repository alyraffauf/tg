package scenarios

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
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

	issueOptions, err := service.IssueListOptions(context.Background(), app.ListOptions{
		Author: "alice.test",
		State:  "open",
		Limit:  20,
		Order:  "asc",
	})
	if err != nil {
		t.Fatalf("issueListOptions() error = %v", err)
	}
	want := tangled.ListOpts{Author: "did:plc:owner", State: "open", Limit: backend.DefaultListLimit, MaxItems: 20, Order: "asc"}
	if !reflect.DeepEqual(issueOptions, want) {
		t.Fatalf("issueListOptions() = %#v, want %#v", issueOptions, want)
	}

	pullOptions, err := service.PullListOptions(context.Background(), app.ListOptions{Author: "did:plc:alice", State: "merged"})
	if err != nil {
		t.Fatalf("pullListOptions() error = %v", err)
	}
	if pullOptions.Author != "did:plc:alice" || pullOptions.State != "merged" {
		t.Fatalf("pullListOptions() = %#v", pullOptions)
	}

	for _, options := range []app.ListOptions{{State: "merged"}, {Order: "newest"}, {Limit: -1}} {
		if _, err := service.IssueListOptions(context.Background(), options); err == nil {
			t.Fatalf("issueListOptions(%#v) succeeded, want validation error", options)
		}
	}
}

type testSessions struct {
	pds           backend.PDSClient
	api           *atclient.APIClient
	hasScope      bool
	isOAuth       bool
	oauthScopeErr error
}

func (s testSessions) AuthenticatedPDS(context.Context) (backend.PDSClient, string, error) {
	return s.pds, "did:plc:owner", nil
}

func (s testSessions) PublicPDS(context.Context, string) (backend.PDSClient, string, error) {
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
	client       backend.KnotClient
	hosts        []string
	allowPrivate []bool
}

func (f *testKnotFactory) New(host, _ string) backend.KnotClient {
	f.hosts = append(f.hosts, host)
	return f.client
}

func (f *testKnotFactory) NewPublic(host string) backend.KnotClient {
	f.hosts = append(f.hosts, host)
	return f.client
}

func (f *testKnotFactory) NewRestricted(host string, allowPrivate bool) backend.KnotClient {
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
		cloned.Value.Name = backend.OptionalString("example")
	}
	if cloned.Value.RepoDid == nil {
		cloned.Value.RepoDid = backend.OptionalString("did:plc:repo")
	}
	if cloned.Value.Knot == "" {
		cloned.Value.Knot = "knot.example"
	}
	return &cloned
}

func repositoryIdentity(did, handle, host string) *identity.Identity {
	return &identity.Identity{DID: syntax.DID(did), Handle: syntax.Handle(handle), Services: map[string]identity.ServiceEndpoint{"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: host}, "tangled_knot": {Type: "TangledKnot", URL: host + "/repo/tag"}}}
}

func testService(pds *testPDS, git *testGit, client *testKnot) *app.Service {
	if pds == nil {
		pds = &testPDS{}
	}
	if git == nil {
		git = &testGit{}
	}
	if client == nil {
		client = &testKnot{}
	}
	return &app.Service{Resolver: testResolver{}, Sessions: testSessions{pds: pds}, Git: git, Knot: &testKnotFactory{client: client}, Appview: testAppview{repo: &tangled.Repo{URI: "at://did:plc:repo/org.tangled.repo.manifest/self", Value: tangled.RepoMetadata{RepoDid: backend.OptionalString("did:plc:repo"), Knot: "knot.example"}}}, AttestationDirectory: ""}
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

func migrationService(t *testing.T) (*app.Service, *testPDS, *testKnot) {
	t.Helper()
	pds := &testPDS{}
	origin := &testKnot{}
	service := testService(pds, &testGit{branch: "feature", commit: strings.Repeat("a", 40), pullBases: map[string]gitutil.PullBase{"": {Revision: strings.Repeat("b", 40), Branch: "main"}, "origin/main": {Revision: strings.Repeat("b", 40), Branch: "main"}}}, origin)
	service.AttestationDirectory = t.TempDir()
	return service, pds, origin
}

func migrationTarget() backend.Target { return backend.Target{Handle: "owner.test", Repo: "example"} }

func manifestValue() map[string]any {
	return map[string]any{"$type": tangled.RepoCollection, "declaration": map[string]any{"owner": "did:plc:owner", "name": "Example"}, "createdAt": "2026-10-01T00:00:00Z"}
}

func ticketList(pull bool) *tangled.List {
	branch := ""
	if pull {
		branch = "main"
	}
	data, err := json.Marshal(app.TicketRecord("Example", "Body", branch))
	if err != nil {
		panic(err)
	}
	return &tangled.List{Items: []tangled.ListItem{{URI: "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a", CID: testCID, Value: data, Author: "did:plc:alice", State: "open"}}}
}

func TestResolveRepositorySeparatesGitAndRecordEndpoints(t *testing.T) {
	service, _, _ := migrationService(t)
	repo, err := service.ResolveRepo(context.Background(), migrationTarget())
	if err != nil {
		t.Fatal(err)
	}
	if repo.RecordURL != "https://knot.example" || repo.GitURL != "https://knot.example/repo/tag" || repo.OwnerDID != "did:plc:owner" {
		t.Fatalf("resolved repository: %+v", repo)
	}
}

func TestResolveRepositoryRejectsBrokenOwnershipClaim(t *testing.T) {
	service, pds, _ := migrationService(t)
	pds.record = &atproto.GetRecordOutput{Value: map[string]any{"repo": "did:plc:someoneelse"}}
	if _, err := service.ResolveVerifiedRepo(context.Background(), migrationTarget()); err == nil {
		t.Fatal("accepted inconsistent declaration")
	}
}

func TestSocialWritesBlockLegacyAndFailedProbes(t *testing.T) {
	for _, test := range []struct {
		name   string
		legacy bool
		probe  error
	}{{name: "legacy", legacy: true}, {name: "probe unavailable", probe: errors.New("network unavailable")}} {
		t.Run(test.name, func(t *testing.T) {
			service, pds, origin := migrationService(t)
			origin.legacy = test.legacy
			origin.probeErr = test.probe
			service.FosterKnot = "foster.example"
			if _, err := service.CreateIssue(context.Background(), migrationTarget(), "Title", "Body"); err == nil {
				t.Fatal("unsupported write accepted")
			}
			if len(origin.procedureMethods) != 0 || len(pds.puts) != 0 {
				t.Fatal("unsupported write reached an authority")
			}
		})
	}
}

func TestCreateIssueAttestsAndReportsSavedIndexingFailure(t *testing.T) {
	service, pds, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.awaitErr = errors.New("NotSettled")
	service.Appview = view
	result, err := service.CreateIssue(context.Background(), migrationTarget(), "Title", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 1 || result.URI == "" || len(origin.procedureMethods) != 1 {
		t.Fatalf("result=%+v methods=%v", result, origin.procedureMethods)
	}
	if pds.serviceAuthAudiences[0] != "did:plc:repo" || pds.serviceAuthLexiconMethods[0] != "com.atproto.repo.createRecord" {
		t.Fatalf("incorrect auth: %+v", pds)
	}
	if len(pds.puts) != 1 || pds.puts[0].Collection != tangled.AttestationCollection {
		t.Fatalf("attestations=%+v", pds.puts)
	}
	input := origin.procedureInputs[0]
	if _, present := input["rkey"]; present {
		t.Fatal("client tried to mint knot rkey")
	}
	record := input["record"].(map[string]any)
	if _, present := record["body"]; present {
		t.Fatal("blank markdown body should be omitted")
	}
}

func TestAttestationSurvivesRestartAndRetriesSameKey(t *testing.T) {
	service, pds, _ := migrationService(t)
	pds.putErr = errors.New("PDS offline")
	result, err := service.CreateIssue(context.Background(), migrationTarget(), "Title", "Body")
	if err != nil || len(result.Warnings) != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	pending, err := service.ListPendingAttestations(context.Background())
	if err != nil || len(pending.Items) != 1 {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	key := pending.Items[0].Rkey
	restored, _, _ := migrationService(t)
	restored.AttestationDirectory = service.AttestationDirectory
	restored.Sessions = service.Sessions
	pds.putErr = nil
	retry, err := restored.RetryPendingAttestations(context.Background())
	if err != nil || retry.Retried != 1 || retry.Pending != 0 {
		t.Fatalf("retry=%+v err=%v", retry, err)
	}
	if pds.puts[len(pds.puts)-1].Rkey != key {
		t.Fatal("retry minted another attestation key")
	}
	pending, err = restored.ListPendingAttestations(context.Background())
	if err != nil || len(pending.Items) != 0 {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
}

func TestAttestationQueueIsPrivateAndAccountSpecific(t *testing.T) {
	service, pds, _ := migrationService(t)
	pds.putErr = errors.New("offline")
	_, err := service.CreateIssue(context.Background(), migrationTarget(), "Title", "Body")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := service.AttestationDir("did:plc:owner")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	info, err := os.Stat(filepath.Join(dir, entries[0].Name()))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v err=%v", info, err)
	}
	other, _, _, err := service.PendingAttestations("did:plc:other")
	if err != nil || len(other) != 0 {
		t.Fatal("account queues overlap")
	}
}

func TestTicketEditUsesCASAndPreservesUnrelatedFields(t *testing.T) {
	service, _, origin := migrationService(t)
	value := map[string]any{"$type": tangled.IssueCollection, "title": map[string]string{"$type": "org.tangled.markup.markdown#inline", "text": "Original"}, "state": "open", "createdAt": "2026-10-01T00:00:00Z", "assignees": []string{"did:plc:alice"}}
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/ticket": {URI: "at://did:plc:repo/" + tangled.IssueCollection + "/ticket", CID: cidPointer(), Value: value}}
	title := "Updated"
	_, err := service.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: "ticket", Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	input := origin.procedureInputs[0]
	if input["swapRecord"] != testCID {
		t.Fatalf("no CID guard: %+v", input)
	}
	record := input["record"].(map[string]any)
	if record["assignees"] == nil {
		t.Fatal("edit removed unrelated fields")
	}
	origin.procedureErr = &atclient.APIError{StatusCode: 409, Name: "InvalidSwap"}
	if _, err := service.EditIssue(context.Background(), app.EditTicketInput{Target: migrationTarget(), Rkey: "ticket", Title: &title}); err == nil {
		t.Fatal("CAS conflict swallowed")
	}
}

func TestCreateAndUpdatePullUsePublishedCommitRanges(t *testing.T) {
	service, pds, origin := migrationService(t)
	result, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "PR", Body: "Body"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Base != "main" || len(origin.procedureMethods) != 2 || origin.procedureMethods[1] != "org.tangled.review.submitPatch" {
		t.Fatalf("result=%+v methods=%v", result, origin.procedureMethods)
	}
	patch := origin.procedureInputs[1]["patch"].(map[string]any)
	if patch["sourceRepo"] != "did:plc:repo" || patch["head"].(map[string]any)["oid"] != strings.Repeat("a", 40) {
		t.Fatalf("patch=%+v", patch)
	}
	if pds.serviceAuthCalls != 2 {
		t.Fatalf("tokens reused: %d", pds.serviceAuthCalls)
	}
	view := service.Appview.(testAppview)
	view.ticket = &ticketList(true).Items[0]
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/3m2zq4c6pmk2a": {URI: view.ticket.URI, CID: cidPointer(), Value: app.TicketRecord("PR", "", "main")}}
	service.Appview = view
	if _, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", SourceBranch: "feature"}); err != nil {
		t.Fatal(err)
	}
}

func TestCreatePullRejectsUnpublishedHeadBeforeCreatingTicket(t *testing.T) {
	service, _, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.ref = strings.Repeat("c", 40)
	service.Appview = view
	_, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "PR"})
	if err == nil || !strings.Contains(err.Error(), "push that branch") {
		t.Fatalf("err=%v", err)
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatal("created ticket for unpublished head")
	}
	if len(service.Git.(*testGit).pushes) != 0 {
		t.Fatal("implicitly pushed")
	}
}

func TestMergeReportsGitSuccessWhenTicketCompletionFails(t *testing.T) {
	service, _, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.ticket = &ticketList(true).Items[0]
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/3m2zq4c6pmk2a": {URI: view.ticket.URI, CID: cidPointer(), Value: app.TicketRecord("PR", "", "main")}}
	merged := false
	view.mergeHook = func(token string, input any) {
		merged = true
		body := input.(map[string]any)
		style, ok := body["style"].(map[string]any)
		if !ok || style["$type"] != "org.tangled.temp.git.mergeCommit#mergeStyleMerge" {
			t.Errorf("merge style=%+v", body)
		}
		commit, ok := style["commit"].(map[string]any)
		if !ok || commit["message"] != "Merge pull request #3m2zq4c6pmk2a\n\nPR" {
			t.Errorf("merge commit=%+v", body)
		}
		target, _ := body["target"].(map[string]string)
		source, _ := body["source"].(map[string]string)
		if target["$type"] != "org.tangled.temp.git.mergeCommit#target" || source["$type"] != "org.tangled.temp.git.mergeCommit#source" {
			t.Errorf("merge refs=%+v", body)
		}
	}
	service.Appview = view
	origin.procedureErr = &atclient.APIError{StatusCode: 409, Name: "InvalidSwap"}
	result, err := service.MergePull(context.Background(), app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a"})
	if err != nil || !merged || !result.Merged || result.StatusRecorded || len(result.Warnings) != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestRepositoryCreationUsesDeclarationAndSourceDID(t *testing.T) {
	service, pds, origin := migrationService(t)
	pds.getErr = &atclient.APIError{StatusCode: 404, Name: "RecordNotFound"}
	result, err := service.CreateRepo(context.Background(), app.CreateRepoInput{KnotHost: "knot.example", Name: "Example"})
	if err != nil {
		t.Fatal(err)
	}
	if result.URI != "at://did:plc:repo/org.tangled.repo.manifest/self" || origin.createInput.Name != "Example" {
		t.Fatalf("result=%+v create=%+v", result, origin.createInput)
	}
	if len(pds.puts) != 1 || pds.puts[0].Collection != tangled.DeclarationCollection {
		t.Fatalf("writes=%+v", pds.puts)
	}
}

func TestRepositoryCreationCleansUpOnlyDefiniteDeclarationRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		failure    error
		cleanupErr error
		deletes    int
		partial    bool
	}{
		{"rejected", &atclient.APIError{StatusCode: 400, Name: "InvalidRequest"}, nil, 1, false},
		{"cleanup failed", &atclient.APIError{StatusCode: 400, Name: "InvalidRequest"}, errors.New("cleanup unavailable"), 1, true},
		{"ambiguous", errors.New("connection lost"), nil, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, pds, origin := migrationService(t)
			pds.getErr = &atclient.APIError{StatusCode: 404, Name: "RecordNotFound"}
			pds.putErr, origin.deleteErr = test.failure, test.cleanupErr
			result, err := service.CreateRepo(context.Background(), app.CreateRepoInput{Name: "Example"})
			if !errors.Is(err, test.failure) || origin.deleteCalls != test.deletes || len(pds.puts) != 1 || (result != nil) != test.partial {
				t.Fatalf("result=%+v err=%v cleanup=%d writes=%d", result, err, origin.deleteCalls, len(pds.puts))
			}
			if result != nil && (result.RepoDID == "" || result.URI == "" || result.Declared) {
				t.Fatalf("invalid recovery receipt: %+v", result)
			}
		})
	}
}

func TestRepositoryDeletionRestoresDeclarationOnRejection(t *testing.T) {
	service, pds, origin := migrationService(t)
	origin.deleteErr = &atclient.APIError{StatusCode: 403, Name: "AccessDenied"}
	if _, err := service.DeleteRepo(context.Background(), migrationTarget()); err == nil {
		t.Fatal("expected deletion failure")
	}
	if len(pds.deletes) != 1 || len(pds.puts) != 1 || pds.deletes[0].SwapRecord == nil {
		t.Fatalf("deletes=%+v restore=%+v", pds.deletes, pds.puts)
	}
}

func TestManifestEditPreservesPolicyAndUsesTopics(t *testing.T) {
	service, _, origin := migrationService(t)
	record := manifestValue()
	record["contributionPolicy"] = "members"
	origin.records = map[string]*atproto.GetRecordOutput{tangled.RepoCollection + "/self": {CID: cidPointer(), Value: record}}
	result, err := service.EditRepo(context.Background(), migrationTarget(), app.EditRepoInput{AddLabels: []string{"go"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.URI == "" {
		t.Fatal("missing result")
	}
	saved := origin.procedureInputs[0]["record"].(map[string]any)
	if saved["contributionPolicy"] != "members" || saved["topics"] == nil {
		t.Fatalf("manifest=%+v", saved)
	}
}

func TestIssueAndPullCommentsUseCorrectStrongReferences(t *testing.T) {
	for _, pull := range []bool{false, true} {
		t.Run(strconv.FormatBool(pull), func(t *testing.T) {
			service, _, origin := migrationService(t)
			view := service.Appview.(testAppview)
			view.ticket = &ticketList(pull).Items[0]
			service.Appview = view
			var err error
			if pull {
				_, err = service.CommentPull(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "Comment")
			} else {
				_, err = service.CommentIssue(context.Background(), migrationTarget(), "3m2zq4c6pmk2a", "Comment")
			}
			if err != nil {
				t.Fatal(err)
			}
			input := origin.procedureInputs[0]
			record := input["record"].(map[string]any)
			subject := record["subject"].(map[string]any)
			if subject["uri"] != view.ticket.URI || subject["cid"] != view.ticket.CID {
				t.Fatalf("subject=%+v", subject)
			}
			if record["pullRoundIdx"] != nil || record["body"].(map[string]any)["original"] != nil {
				t.Fatalf("legacy comment fields leaked: %+v", record)
			}
		})
	}
}

func TestForkPullUsesSourceDIDAndExplicitTargetBase(t *testing.T) {
	service, pds, origin := migrationService(t)
	pds.claims = map[string]string{"fork": "did:plc:fork"}
	view := service.Appview.(testAppview)
	view.repos = map[string]*tangled.Repo{"at://did:plc:owner/org.tangled.repo.declaration/fork": {OwnerDID: "did:plc:owner", URI: "at://did:plc:fork/org.tangled.repo.manifest/self", Value: tangled.RepoMetadata{Name: backend.OptionalString("fork"), RepoDid: backend.OptionalString("did:plc:fork"), Knot: "knot.example"}}}
	service.Appview = view
	source := backend.Target{Handle: "owner.test", Repo: "fork"}
	service.Git.(*testGit).pullBases["upstream/main"] = gitutil.PullBase{Revision: strings.Repeat("b", 40), Branch: "main"}
	if _, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Source: &source, Title: "Fork"}); err == nil || !strings.Contains(err.Error(), "require --base") {
		t.Fatalf("missing base: %v", err)
	}
	_, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Source: &source, Title: "Fork", Base: "upstream/main"})
	if err != nil {
		t.Fatal(err)
	}
	patch := origin.procedureInputs[1]["patch"].(map[string]any)
	if patch["sourceRepo"] != "did:plc:fork" {
		t.Fatalf("patch=%+v", patch)
	}
}

func TestSpindlePrefersRepositoryTokenAndPropagatesDenial(t *testing.T) {
	service, pds, origin := migrationService(t)
	origin.capabilities = []string{"knot-social-writes", "knot-repo-token-mint"}
	token, err := service.SpindleToken(context.Background(), migrationTarget(), pds, "spindle.example", "did:plc:repo", "org.tangled.ci.cancelPipeline")
	if err != nil || token != "repo-token" {
		t.Fatalf("token=%s err=%v", token, err)
	}
	if pds.serviceAuthAudiences[0] != "did:plc:repo" || pds.serviceAuthLexiconMethods[0] != "org.tangled.repo.mintToken" || origin.procedureInputs[0]["aud"] != "did:web:spindle.example" {
		t.Fatalf("auth=%+v input=%+v", pds.serviceAuthAudiences, origin.procedureInputs)
	}
	origin.procedureErr = &atclient.APIError{StatusCode: 403, Name: "AccessDenied"}
	if _, err := service.SpindleToken(context.Background(), migrationTarget(), pds, "spindle.example", "did:plc:repo", "org.tangled.ci.cancelPipeline"); err == nil {
		t.Fatal("knot authorization denial was hidden")
	}
}

func TestStringBlobRoundTrip(t *testing.T) {
	service, pds, _ := migrationService(t)
	pds.uploadBlob = &atproto.Blob{Type: "blob", Ref: map[string]string{"$link": testCID}, MimeType: "text/plain", Size: 6}
	created, err := service.CreateString(context.Background(), backend.CreateStringInput{Filename: "note.txt", Contents: "hello\n"})
	if err != nil {
		t.Fatal(err)
	}
	if created.CID != testCID {
		t.Fatalf("string receipt CID = %q, want %q", created.CID, testCID)
	}
	saved := pds.puts[0]
	if saved.Collection != tangled.StringCollection {
		t.Fatalf("collection=%s", saved.Collection)
	}
	pds.record = &atproto.GetRecordOutput{URI: created.URI, CID: cidPointer(), Value: saved.Record}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/com.atproto.sync.getBlob" || r.URL.Query().Get("cid") != testCID {
			t.Errorf("request=%s", r.URL)
		}
		_, _ = fmt.Fprint(w, "hello\n")
	}))
	defer server.Close()
	service.HTTPClient = server.Client()
	service.Resolver = testResolver{pdsURL: server.URL}
	viewed, err := service.ViewString(context.Background(), "owner.test", created.Rkey)
	if err != nil || viewed.Contents != "hello\n" || viewed.Filename != "note.txt" {
		t.Fatalf("viewed=%+v err=%v", viewed, err)
	}
}

func TestAddSSHKeyFilePublishesOnlyOnePublicKey(t *testing.T) {
	const public = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAINdamAGCsQq31Uv+08lkBzoO4XLz2qYjJa8CGmj3B1Ea"
	service, pds, _ := migrationService(t)
	path := filepath.Join(t.TempDir(), "laptop.pub")
	if _, err := service.AddSSHKeyFile(t.Context(), os.DevNull, ""); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("device error = %v", err)
	}
	const maxSize = 1 << 20
	padded := public + strings.Repeat(" ", maxSize-len(public))
	if err := os.WriteFile(path, []byte(padded+" "), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AddSSHKeyFile(t.Context(), path, ""); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized file error = %v", err)
	}
	for _, input := range []string{
		"not a key", "ssh-ed25519 AAAA", "restrict " + public,
		"extra line\n" + public, public + "\nextra line", public + "\n" + public,
	} {
		if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := service.AddSSHKeyFile(t.Context(), path, ""); err == nil || len(pds.puts) > 0 {
			t.Fatalf("accepted invalid key file %q: %v", input, err)
		}
	}
	if err := os.WriteFile(path, []byte(public+" local comment\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AddSSHKeyFile(t.Context(), path, ""); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(pds.puts[0].Record)
	if err != nil {
		t.Fatal(err)
	}
	var key map[string]any
	_ = json.Unmarshal(data, &key)
	if key["$type"] != tangled.SSHKeyCollection || key["publicKey"] != public || key["name"] != "laptop.pub" || key["key"] != nil {
		t.Fatalf("key=%+v", key)
	}
}

func TestRepositoryRemoteVerificationIncludesHTTPSPort(t *testing.T) {
	for _, test := range []struct {
		endpoint  string
		remote    string
		wantError bool
	}{
		{"https://knot.example:8443", "knot.example:8443", false},
		{"https://knot.example:8443", "knot.example", true},
		{"https://knot.example:443", "knot.example", false},
	} {
		t.Run(test.endpoint+"/"+test.remote, func(t *testing.T) {
			service, _, _ := migrationService(t)
			service.Resolver = testResolver{identity: repositoryIdentity("did:plc:repo", "owner.test", test.endpoint)}
			_, repo, err := service.ResolveRepoDID(context.Background(), "did:plc:repo", test.remote)
			if (err != nil) != test.wantError {
				t.Fatalf("repo=%+v err=%v", repo, err)
			}
		})
	}
}

func TestResolveRepositoryRejectsDifferentNamedDeclaration(t *testing.T) {
	service, _, _ := migrationService(t)
	view := service.Appview.(testAppview)
	view.repo.Value.Name = backend.OptionalString("another-repository")
	service.Appview = view
	if _, err := service.ResolveVerifiedRepo(context.Background(), migrationTarget()); err == nil {
		t.Fatal("accepted another repository's valid declaration")
	}
}

func TestSavedWriteBoundsFollowUpRequests(t *testing.T) {
	service, pds, _ := migrationService(t)
	pds.putHook = func(ctx context.Context) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("attestation request has no bounded deadline")
		}
	}
	if _, err := service.CreateIssue(context.Background(), migrationTarget(), "Title", ""); err != nil {
		t.Fatal(err)
	}
}

func TestCreatePullPreservesSourceMirrorFailure(t *testing.T) {
	service, _, origin := migrationService(t)
	view := service.Appview.(testAppview)
	failure := errors.New("mirror offline")
	view.refErr = failure
	service.Appview = view
	_, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Title: "PR"})
	if !errors.Is(err, failure) || len(origin.procedureMethods) != 0 {
		t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
	}
}

func TestMergeCompletesTicketWithCAS(t *testing.T) {
	service, _, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.ticket = &ticketList(true).Items[0]
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/3m2zq4c6pmk2a": {URI: view.ticket.URI, CID: cidPointer(), Value: app.TicketRecord("PR", "", "main")}}
	service.Appview = view
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/3m2zq4c6pmk2a": {URI: "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a", CID: cidPointer(), Value: app.TicketRecord("PR", "", "main")}}
	result, err := service.MergePull(context.Background(), app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a"})
	if err != nil || !result.Merged || !result.StatusRecorded {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	input := origin.procedureInputs[0]
	if input["swapRecord"] != testCID || input["record"].(map[string]any)["state"] != "completed" {
		t.Fatalf("completion=%+v", input)
	}
}

func TestExplicitCreatePolicyPreservesPendingAttestationWarning(t *testing.T) {
	service, pds, origin := migrationService(t)
	pds.getErr = &atclient.APIError{StatusCode: 404, Name: "RecordNotFound"}
	pds.putHook = func(_ context.Context) {
		if len(pds.puts) == 0 {
			pds.putErr = errors.New("PDS unavailable for attestation")
		} else {
			pds.putErr = nil
		}
	}
	origin.records = map[string]*atproto.GetRecordOutput{tangled.RepoCollection + "/self": {CID: cidPointer(), Value: manifestValue()}}
	result, err := service.CreateRepo(context.Background(), app.CreateRepoInput{Name: "Example", ContributionPolicy: "members"})
	if err != nil || len(result.Warnings) != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if origin.procedureInputs[0]["record"].(map[string]any)["contributionPolicy"] != "members" {
		t.Fatal("explicit policy was not applied")
	}
	pending, err := service.ListPendingAttestations(context.Background())
	if err != nil || len(pending.Items) != 1 {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
}

func TestFosterReadsStopAfterOriginUpgradeAndNeverHideProbeFailures(t *testing.T) {
	for _, test := range []struct {
		name       string
		legacy     bool
		probeErr   error
		wantFoster bool
	}{
		{name: "legacy origin", legacy: true, wantFoster: true},
		{name: "upgraded origin"},
		{name: "unavailable origin", probeErr: errors.New("origin offline")},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			service.FosterKnot = "foster.example"
			origin.legacy = test.legacy
			origin.probeErr = test.probeErr
			item := ticketList(false).Items[0]
			view := service.Appview.(testAppview)
			view.ticket = &item
			service.Appview = view
			origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/3m2zq4c6pmk2a": {URI: item.URI, CID: cidPointer(), Value: app.TicketRecord("Foster title", "", "")}}
			result, err := service.ViewIssue(context.Background(), migrationTarget(), "3m2zq4c6pmk2a")
			if test.probeErr != nil {
				if !errors.Is(err, test.probeErr) {
					t.Fatalf("err=%v", err)
				}
			} else {
				if err != nil || result.Author.DID != "did:plc:alice" {
					t.Fatalf("result=%+v err=%v", result, err)
				}
				if (result.Title == "Foster title") != test.wantFoster {
					t.Fatalf("unexpected read source: %+v", result)
				}
			}
			usedFoster := false
			for _, host := range service.Knot.(*testKnotFactory).hosts {
				usedFoster = usedFoster || host == "foster.example"
			}
			if usedFoster != test.wantFoster || len(origin.procedureMethods) != 0 {
				t.Fatalf("foster=%v writes=%v", usedFoster, origin.procedureMethods)
			}
		})
	}
}

func TestForkPullReadsAndMergesFromSourceRepository(t *testing.T) {
	service, _, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.ticket = &ticketList(true).Items[0]
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/3m2zq4c6pmk2a": {URI: view.ticket.URI, CID: cidPointer(), Value: app.TicketRecord("PR", "", "main")}}
	var patch tangled.Patch
	if err := json.Unmarshal([]byte(`{"uri":"at://did:plc:repo/org.tangled.review.patch/patch","cid":"`+testCID+`","value":{"base":{"oid":"base"},"head":{"oid":"head"},"source":{"repo":"did:plc:fork","branch":"feature"}}}`), &patch); err != nil {
		t.Fatal(err)
	}
	view.patches = []tangled.Patch{patch}
	view.formatHook = func(repo, base, head string) {
		if repo != "did:plc:fork" || base != "base" || head != "head" {
			t.Errorf("patch repo=%s base=%s head=%s", repo, base, head)
		}
	}
	view.mergeHook = func(_ string, input any) {
		body := input.(map[string]any)
		if body["source"].(map[string]string)["repo"] != "did:plc:fork" || body["target"].(map[string]string)["repo"] != "did:plc:repo" {
			t.Errorf("merge=%+v", body)
		}
	}
	service.Appview = view
	if _, err := service.PullPatch(context.Background(), migrationTarget(), "3m2zq4c6pmk2a"); err != nil {
		t.Fatal(err)
	}
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/3m2zq4c6pmk2a": {URI: "at://did:plc:repo/" + tangled.IssueCollection + "/3m2zq4c6pmk2a", CID: cidPointer(), Value: app.TicketRecord("PR", "", "main")}}
	result, err := service.MergePull(context.Background(), app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a"})
	if err != nil || !result.Merged || !result.StatusRecorded {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestMirrorLagPreservesErrorsAndDoesNotCompletePull(t *testing.T) {
	service, _, origin := migrationService(t)
	view := service.Appview.(testAppview)
	view.ticket = &ticketList(true).Items[0]
	origin.records = map[string]*atproto.GetRecordOutput{tangled.IssueCollection + "/3m2zq4c6pmk2a": {URI: view.ticket.URI, CID: cidPointer(), Value: app.TicketRecord("PR", "", "main")}}
	failure := &atclient.APIError{StatusCode: 404, Name: "RevisionNotFound"}
	view.formatErr, view.mergeErr = failure, failure
	service.Appview = view
	_, diffErr := service.PullPatch(context.Background(), migrationTarget(), "3m2zq4c6pmk2a")
	_, mergeErr := service.MergePull(context.Background(), app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a"})
	for _, err := range []error{diffErr, mergeErr} {
		if !errors.Is(err, failure) || !strings.Contains(err.Error(), "mirror has not caught up") {
			t.Fatalf("err=%v", err)
		}
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("completed unmerged ticket: %v", origin.procedureMethods)
	}
}

func TestCreateRepoReportsDurableCreationAfterLocalFailure(t *testing.T) {
	for _, clone := range []bool{true, false} {
		t.Run(fmt.Sprintf("clone=%t", clone), func(t *testing.T) {
			service, pds, origin := migrationService(t)
			pds.getErr = &atclient.APIError{StatusCode: 404, Name: "RecordNotFound"}
			view := service.Appview.(testAppview)
			view.awaitErr = errors.New("index unavailable")
			service.Appview = view
			failure := errors.New("git unavailable")
			git := service.Git.(*testGit)
			input := app.CreateRepoInput{Name: "Example", Clone: clone, CloneProtocol: "https"}
			if clone {
				git.cloneErr = failure
			} else {
				git.pushErr = failure
				input.PushPath = t.TempDir()
			}
			result, err := service.CreateRepo(context.Background(), input)
			if !errors.Is(err, failure) || result == nil || result.URI == "" || !result.Declared || len(result.Warnings) != 1 {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if result.Cloned || result.Pushed || origin.createCalls != 1 || len(pds.puts) != 1 {
				t.Fatalf("result=%+v creates=%d writes=%d", result, origin.createCalls, len(pds.puts))
			}
		})
	}
}

func TestCreateRepoPolicyFailuresPreserveRecoveryState(t *testing.T) {
	for _, test := range []struct {
		name    string
		failure error
		cleanup error
		deletes int
		partial bool
	}{
		{"rejected", &atclient.APIError{StatusCode: 403, Name: "AccessDenied"}, nil, 1, false},
		{"cleanup failed", &atclient.APIError{StatusCode: 403, Name: "AccessDenied"}, errors.New("cleanup offline"), 1, true},
		{"uncertain write", errors.New("response lost"), nil, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, pds, origin := migrationService(t)
			pds.getErr = &atclient.APIError{StatusCode: 404, Name: "RecordNotFound"}
			origin.records = map[string]*atproto.GetRecordOutput{tangled.RepoCollection + "/self": {CID: cidPointer(), Value: manifestValue()}}
			origin.procedureErr, origin.deleteErr = test.failure, test.cleanup
			result, err := service.CreateRepo(context.Background(), app.CreateRepoInput{Name: "Example", ContributionPolicy: "members"})
			if !errors.Is(err, test.failure) || (result != nil) != test.partial || origin.deleteCalls != test.deletes || len(pds.puts) != 0 {
				t.Fatalf("result=%+v err=%v deletes=%d writes=%d", result, err, origin.deleteCalls, len(pds.puts))
			}
			if result != nil && (result.RepoDID == "" || result.Declared || result.URI == "") {
				t.Fatalf("missing partial receipt: %+v", result)
			}
		})
	}
}
