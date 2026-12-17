package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

type identityResolver interface {
	ResolveHandle(context.Context, string) (*identity.Identity, error)
	ResolveDID(context.Context, string) (*identity.Identity, error)
	ResolvePDS(context.Context, string) (string, error)
}

type appviewClient interface {
	ListCommentsPage(context.Context, string, string) (*tangled.CommentPage, error)
	ListComments(context.Context, string) ([]tangled.CommentView, error)
	ListReactions(context.Context, string) ([]tangled.ReactionView, error)
	GetTicket(context.Context, string) (*tangled.ListItem, error)
	AwaitRecord(context.Context, string, string) error
	ListPatches(context.Context, string) ([]tangled.Patch, error)
	FormatPatch(context.Context, string, string, string) ([]byte, error)
	GetRef(context.Context, string, string) (string, error)
	GetMergeBase(context.Context, []string, string, string) (string, error)
	Merge(context.Context, string, any) error
	GetRepo(context.Context, string) (*tangled.Repo, error)
	GetRepoByDID(context.Context, string) (*tangled.Repo, error)
	GetBlob(context.Context, string, string) ([]byte, error)
	GetBlobAt(context.Context, string, string, string) ([]byte, error)
	GetTree(context.Context, string, string, string) (*tangled.GitTree, error)
	ListCommitsByRef(context.Context, string, string, string, int) (*tangled.GitCommitList, error)
	ListBranches(context.Context, string, int) (*tangled.GitBranchList, error)
	ListTags(context.Context, string, int, string) (*tangled.GitTagList, error)
	GetArchive(context.Context, string, string, string, string) (io.ReadCloser, error)
	ListRepos(context.Context, string) (*tangled.RepoList, error)
	ListArtifacts(context.Context, string, tangled.ArtifactListOpts) (*tangled.ArtifactList, error)
	ListIssues(context.Context, string, tangled.ListOpts) (*tangled.List, error)
	ListPulls(context.Context, string, tangled.ListOpts) (*tangled.List, error)
	SearchTickets(context.Context, string, tangled.TicketSearchOpts, bool) (*tangled.List, error)
	ListCollaborators(context.Context, string) (*tangled.CollaboratorList, error)
	GetProfile(context.Context, string) (*tangled.ActorProfileRecord, error)
	GetProfileActivity(context.Context, string, int) (*tangled.ProfileActivityOutput, error)
	SearchActorsTypeahead(context.Context, string, int) ([]tangled.ActorMatch, error)
	ListLabelDefinitions(context.Context, string) (*tangled.LabelDefinitionList, error)
	ListLabelDefinitionsWithOptions(context.Context, string, tangled.LabelDefinitionListOpts) (*tangled.LabelDefinitionList, error)
	Search(context.Context, string, int64) (*tangled.SearchResult, error)
	CountStars(context.Context, string) (int64, error)
	CreateViewerToken(context.Context, string) (*tangled.ViewerToken, error)
	GetPocketRecord(context.Context, string, string, string) (*tangled.PocketRecord, error)
	PutPocketRecord(context.Context, string, string, string, any) error
	DeletePocketRecord(context.Context, string, string, string) error
	DoXRPC(context.Context, tangled.XRPCRequest) (*tangled.XRPCResponse, error)
}

type pdsClient interface {
	CreateRecord(context.Context, atproto.PutRecordInput) (string, string, error)
	PutRecord(context.Context, atproto.PutRecordInput) (string, string, error)
	DeleteRecord(context.Context, atproto.DeleteRecordInput) error
	UploadBlob(context.Context, []byte, string) (*atproto.Blob, error)
	GetRecord(context.Context, string, string, string) (*atproto.GetRecordOutput, error)
	ListRecords(context.Context, string, string, atproto.ListRecordsOpts) (*atproto.ListRecordsOutput, error)
	ListAllRecords(context.Context, string, string, atproto.ListRecordsOpts) ([]atproto.RecordItem, error)
	GetServiceAuth(context.Context, string, string) (string, error)
	GetLatestCommit(context.Context, string) (*atproto.LatestCommit, error)
}

type sessionProvider interface {
	CurrentDID(context.Context) (string, error)
	AuthenticatedPDS(context.Context) (pdsClient, string, error)
	PublicPDS(context.Context, string) (pdsClient, string, error)
	APIClient(context.Context) (*atclient.APIClient, error)
	OAuthSessionHasScope(context.Context, string) (hasScope, isOAuth bool, err error)
}

type gitClient interface {
	MergeBase(context.Context, string, string, string) (string, error)
	CommitMessage(context.Context, string, string) (string, error)
	CloneRepo(context.Context, gitutil.CloneRepoParams) error
	PushNewRepo(context.Context, gitutil.PushNewRepoParams) error
	CheckoutPatch(context.Context, gitutil.CheckoutPatchParams) error
	GeneratePatch(context.Context, string, string, string) ([]byte, error)
	RepoKind(context.Context, string) (gitutil.RepoKind, error)
	CurrentBranch(context.Context, string) (string, error)
	CandidateBranches(context.Context, string, string) ([]string, error)
	ResolveCommit(context.Context, string, string) (string, error)
	ResolvePullBase(context.Context, string, string) (gitutil.PullBase, error)
	DefaultPullBase(context.Context, string) (gitutil.PullBase, error)
	DetectRepoCandidatesFromCWD(context.Context) ([]gitutil.RepoContext, error)
	DetectPushRepoCandidates(context.Context, string, string) ([]gitutil.RepoContext, error)
	EnsureGitRepository(context.Context) error
	ConfigureGitAuth(context.Context, gitutil.ConfigureGitAuthParams) error
	CheckHTTPSPushRemotes(context.Context, string) (gitutil.PushRemoteStatus, error)
	PinnedAccount(context.Context) (string, error)
	InspectRemotes(context.Context) (gitutil.RemoteInspection, error)
	SetPreferredRemote(context.Context, string) ([]string, error)
	UnsetPreferredRemote(context.Context) (gitutil.PreferredRemoteClear, error)
}

type knotClient interface {
	ListRecordVersions(context.Context, string, string) (*knot.RecordVersions, error)
	GetRecordVersion(context.Context, string, string) (json.RawMessage, error)
	UploadBlob(context.Context, []byte, string) (*atproto.Blob, error)
	DescribeKnot(context.Context) (*knot.Description, error)
	GetImportStatus(context.Context, string) (*knot.ImportStatus, error)
	Procedure(context.Context, string, any, any) error
	GetRecord(context.Context, string, string, string) (*atproto.GetRecordOutput, error)
	ListRecords(context.Context, string, string, atproto.ListRecordsOpts) (*atproto.ListRecordsOutput, error)
	Health(context.Context) (*knot.Health, error)
	ListMembers(context.Context, string, int, string) (*knot.MemberList, error)
	GetTree(context.Context, string, string, string) (*knot.GitTree, error)
	ListCommits(context.Context, string, string, string, int) (*knot.GitCommitList, error)
	ListBranches(context.Context, string, int) (*knot.GitBranchList, error)
	ListTags(context.Context, string, int, string) (*knot.GitTagList, error)
	GetArchive(context.Context, string, string, string, string) (io.ReadCloser, error)
	CreateRepo(context.Context, knot.CreateRepoInput) (string, error)
	DeleteRepo(context.Context, knot.DeleteRepoInput) error
	SetDefaultBranch(context.Context, knot.SetDefaultBranchInput) error
	GetDefaultBranch(context.Context, string) (*knot.DefaultBranch, error)
	GetGitRefs(context.Context, string) (*knot.GitRefs, error)
	RefreshLease(context.Context, string) ([]knot.SpaceLease, error)
	MintLink(context.Context, string, string, map[string]any) (*knot.MintedLink, error)
	GetLatestCommit(context.Context, string) (*atproto.LatestCommit, error)
}

type knotClientFactory interface {
	New(string, string) knotClient
	NewPublic(string) knotClient
	NewRestricted(string, bool) knotClient
}

type pipelineClient interface {
	QueryPipelines(context.Context, string, string, ...string) (*spindle.QueryPipelinesOutput, error)
	QueryPipelinesWithOptions(context.Context, spindle.QueryPipelinesInput) (*spindle.QueryPipelinesOutput, error)
	QueryPipelinesByCommits(context.Context, string, []string, []string, string) (*spindle.QueryPipelinesOutput, error)
	QueryLatestPipeline(context.Context, string) (*spindle.QueryPipelinesOutput, error)
	GetPipeline(context.Context, string, ...string) (*spindle.Pipeline, error)
	CancelPipeline(context.Context, spindle.CancelPipelineInput) error
	TriggerPipeline(context.Context, spindle.TriggerPipelineInput) (*spindle.TriggerPipelineOutput, error)
	ApprovePipeline(context.Context, spindle.ApprovePipelineInput) error
	RetryPipeline(context.Context, spindle.RetryPipelineInput) (*spindle.RetryPipelineOutput, error)
	ListSecrets(context.Context, string) (*spindle.ListSecretsOutput, error)
	AddSecret(context.Context, spindle.AddSecretInput) error
	RemoveSecret(context.Context, spindle.RemoveSecretInput) error
	DeclareRepo(context.Context, string) error
	DescribeSpindle(context.Context) (*spindle.Description, error)
	Health(context.Context) (*spindle.Health, error)
	SubscribePipelineLogs(context.Context, string, []string, func(spindle.PipelineLogEvent) error, ...string) error
	SubscribePipelineLogsWithOptions(context.Context, string, spindle.SubscribeLogsOptions, func(spindle.PipelineLogEvent) error) error
}

type spindleClientFactory interface {
	New(string) (pipelineClient, error)
	NewPublicOnly(string) (pipelineClient, error)
	NewWithToken(string, string) (pipelineClient, error)
}

type jetstreamSubscriber interface {
	Subscribe(context.Context, tangled.JetstreamOptions, func(tangled.JetstreamEvent) error) error
}

type productionSessions struct {
	auth       *atproto.AuthManager
	resolver   identityResolver
	httpClient *http.Client
}

func (s productionSessions) AuthenticatedPDS(ctx context.Context) (pdsClient, string, error) {
	client, did, err := s.auth.APIClient(ctx)
	if err != nil {
		if isNotAuthenticated(err) {
			return nil, "", ErrNotAuthenticated
		}
		return nil, "", fmt.Errorf("resume auth session: %w", err)
	}
	return &atproto.ATProto{Client: client}, did.String(), nil
}

func (s productionSessions) PublicPDS(ctx context.Context, handle string) (pdsClient, string, error) {
	var ident *identity.Identity
	var err error
	if strings.HasPrefix(handle, "did:") {
		ident, err = s.resolver.ResolveDID(ctx, handle)
	} else {
		ident, err = s.resolver.ResolveHandle(ctx, handle)
	}
	if err != nil {
		return nil, "", fmt.Errorf("resolve handle %q: %w", handle, err)
	}
	pdsURL, err := s.resolver.ResolvePDS(ctx, ident.DID.String())
	if err != nil {
		return nil, "", fmt.Errorf("resolve PDS for %q: %w", handle, err)
	}
	return &atproto.ATProto{Client: &atclient.APIClient{Client: s.httpClient, Host: pdsURL}}, ident.DID.String(), nil
}

func (s productionSessions) APIClient(ctx context.Context) (*atclient.APIClient, error) {
	client, _, err := s.auth.APIClient(ctx)
	if err != nil {
		if isNotAuthenticated(err) {
			return nil, ErrNotAuthenticated
		}
		return nil, fmt.Errorf("resume auth session: %w", err)
	}
	return client, nil
}

func (s productionSessions) OAuthSessionHasScope(ctx context.Context, scope string) (hasScope, isOAuth bool, err error) {
	return s.auth.OAuthSessionHasScope(ctx, scope)
}

func (s productionSessions) PeekViewerAuthReady(ctx context.Context) (string, error) {
	return s.auth.PeekViewerAuthReady(ctx)
}

type productionKnotFactory struct {
	httpClient *http.Client
	httpLogger *slog.Logger
}

type productionSpindleFactory struct {
	httpClient *http.Client
	httpLogger *slog.Logger
}

func (f productionSpindleFactory) New(host string) (pipelineClient, error) {
	return spindle.New(host, f.httpClient)
}

func (f productionSpindleFactory) NewPublicOnly(host string) (pipelineClient, error) {
	timeout := DefaultRequestTimeout
	if f.httpClient != nil && f.httpClient.Timeout > 0 {
		timeout = f.httpClient.Timeout
	}
	return spindle.New(host, atproto.NewPublicHTTPClientWithLogger(timeout, f.httpLogger))
}

func (f productionSpindleFactory) NewWithToken(host, token string) (pipelineClient, error) {
	return spindle.NewWithToken(host, token, f.httpClient)
}

func (f productionKnotFactory) New(host, token string) knotClient {
	return knot.NewWithClient(host, token, f.httpClient)
}

func (f productionKnotFactory) NewPublic(host string) knotClient {
	return knot.NewPublicWithClient(host, f.httpClient)
}

func (f productionKnotFactory) NewRestricted(host string, allowPrivate bool) knotClient {
	timeout := DefaultRequestTimeout
	if f.httpClient != nil && f.httpClient.Timeout > 0 {
		timeout = f.httpClient.Timeout
	}
	return knot.NewPublicWithClient(host, atproto.NewRestrictedHTTPClientWithLogger(timeout, allowPrivate, f.httpLogger))
}

func isNotAuthenticated(err error) bool {
	return errors.Is(err, ErrNotAuthenticated) || errors.Is(err, atproto.ErrNotAuthenticated)
}

var (
	_ identityResolver    = (*atproto.Resolver)(nil)
	_ appviewClient       = (*tangled.Tangled)(nil)
	_ gitClient           = (*gitutil.Client)(nil)
	_ pdsClient           = (*atproto.ATProto)(nil)
	_ knotClient          = (*knot.Client)(nil)
	_ pipelineClient      = (*spindle.Client)(nil)
	_ jetstreamSubscriber = (*tangled.JetstreamClient)(nil)
)

func (s productionSessions) CurrentDID(ctx context.Context) (string, error) {
	did, err := s.auth.CurrentDID(ctx)
	if err != nil {
		if isNotAuthenticated(err) {
			return "", ErrNotAuthenticated
		}
		return "", err
	}
	return did.String(), nil
}
