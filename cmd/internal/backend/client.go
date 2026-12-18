// Package backend provides tg’s service clients, shared domain types and read and write policies.
package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/internal/logutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

type Client struct {
	WatchNow             func() time.Time
	WatchDirectory       string
	WatchScope           string
	FosterKnot           string
	ReadVia              string
	JetstreamURL         string
	webURL               string
	AttestationDirectory string
	skillDirectory       string
	AppviewHost          string
	readAuthMode         tangled.ReadAuthMode
	viewerMu             sync.Mutex
	viewerCache          viewerTokenCache
	Resolver             IdentityResolver
	publicResolver       IdentityResolver
	Appview              AppviewClient
	Sessions             SessionProvider
	Auth                 *atproto.AuthManager
	Git                  gitClient
	Knot                 knotClientFactory
	Spindle              spindleClientFactory
	Jetstream            jetstreamSubscriber
	HTTPClient           *http.Client
	logger               *slog.Logger
	writePolicySet       bool
	writePolicyCfg       WritePolicy
	WriteSleep           func(context.Context, time.Duration) error
	writeNow             func() time.Time
	writeRandFloat       func() float64
	avatarHTTPClient     *http.Client
}

// DefaultKnot is used when repository creation does not specify a knot.
const DefaultKnot = knot.DefaultKnot

// DefaultJetstream is Tangled's public Jetstream endpoint used by pr watch.
const DefaultJetstream = tangled.DefaultJetstream

// DefaultRequestTimeout is the default deadline for network requests and
// identity resolution.
const DefaultRequestTimeout = 30 * time.Second

// Options configures production dependencies created by NewWithOptions.
type Options struct {
	WorkingDirectory string
	Stdout           io.Writer
	Stderr           io.Writer
	RequestTimeout   time.Duration
	Loggers          *Loggers
	Quiet            bool
}

// Init creates production dependencies with configurable command
// streams and request timeout. A non-positive RequestTimeout uses
// DefaultRequestTimeout.
func (s *Client) Init(appviewHost string, opts Options) {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	timeout := opts.RequestTimeout
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	var appLogger, atprotoLogger, tangledLogger, gitLogger, httpLogger *slog.Logger
	if opts.Loggers != nil {
		appLogger = opts.Loggers.App
		atprotoLogger = opts.Loggers.ATProto
		tangledLogger = opts.Loggers.Tangled
		gitLogger = opts.Loggers.Git
		httpLogger = opts.Loggers.HTTP
	}
	if tangledLogger == nil {
		tangledLogger = slog.Default()
	}
	httpClient := atproto.NewHTTPClientWithLogger(timeout, httpLogger)
	resolver := &atproto.Resolver{
		Directory: atproto.NewDirectoryWithLogger(timeout, httpLogger),
		Timeout:   timeout,
		Logger:    atprotoLogger,
	}
	publicResolver := &atproto.Resolver{
		Directory: atproto.NewPublicDirectoryWithLogger(timeout, httpLogger),
		Timeout:   timeout,
		Logger:    atprotoLogger,
	}
	auth := atproto.NewAuthManagerWithLogger(httpClient, atprotoLogger, httpLogger)
	gitClient := gitutil.NewClient(stdout, stderr)
	gitClient.Dir = opts.WorkingDirectory
	gitClient.Logger = gitLogger
	gitClient.Quiet = opts.Quiet
	*s = Client{
		WatchScope:     appviewHost,
		AppviewHost:    appviewHost,
		Resolver:       resolver,
		publicResolver: publicResolver,
		Sessions:       ProductionSessions{auth: auth, Resolver: resolver, HTTPClient: httpClient},
		Auth:           auth,
		Git:            gitClient,
		Knot:           productionKnotFactory{httpClient: httpClient, httpLogger: httpLogger},
		Spindle:        ProductionSpindleFactory{HTTPClient: httpClient, httpLogger: httpLogger},
		HTTPClient:     httpClient,
		logger:         appLogger,
	}
	s.Appview = &tangled.Tangled{
		Client: &atclient.APIClient{
			Client: tangled.NewViewerHTTPClient(httpClient),
			Host:   appviewHost,
			Auth: tangled.ViewerAuth{
				Mode:         s.ReadAuthModeValue,
				Token:        s.ViewerToken,
				Proxy:        s.ProxyBobbinRead,
				ServiceToken: s.BobbinReadServiceToken,
			},
		},
		Logger: tangledLogger,
	}
}

func (s *Client) RequestTimeout() time.Duration {
	if s != nil && s.HTTPClient != nil && s.HTTPClient.Timeout > 0 {
		return s.HTTPClient.Timeout
	}
	return DefaultRequestTimeout
}

// SetOAuthCallbackURL configures the loopback redirect URI used for the next
// OAuth login. Should be called with the address of a freshly bound local
// listener before StartLogin.
func (s *Client) SetOAuthCallbackURL(callbackURL string) {
	s.Auth.SetCallbackURL(callbackURL)
}

// SetAccount selects the account used by subsequent service operations.
func (s *Client) SetAccount(selector string) {
	s.Auth.SetAccount(selector)
	s.ClearViewerTokenCache()
}

// SetPinnedAccount configures the per-checkout pinned account (from git config
// tangled.user). Explicit SetAccount calls take precedence over it.
func (s *Client) SetPinnedAccount(selector string) {
	s.Auth.SetPinnedAccount(selector)
	s.ClearViewerTokenCache()
}

// ApplyPinnedAccount reads tangled.user from the current Git checkout's local
// config and applies it as the service's pinned account when present. Errors
// reading local Git config are ignored so commands outside a repository or
// with broken Git configs keep working.
func (s *Client) ApplyPinnedAccount(ctx context.Context) string {
	if s.Git == nil {
		return ""
	}
	pinned, err := s.Git.PinnedAccount(ctx)
	if err != nil || pinned == "" {
		return ""
	}
	s.SetPinnedAccount(pinned)
	return pinned
}

// SetActAs temporarily delegates operations in this process to orgSelector
// while retaining the current account as controller.
func (s *Client) SetActAs(orgSelector string) {
	s.Auth.SetActAs(orgSelector)
	s.ClearViewerTokenCache()
}

// SetReadAuth configures how Bobbin GET reads authenticate: viewer (default),
// proxied (PDS atproto-proxy), signed (service-auth Bearer), or none (anonymous).
func (s *Client) SetReadAuth(raw string) error {
	mode, err := tangled.ParseReadAuthMode(raw)
	if err != nil {
		return err
	}
	s.viewerMu.Lock()
	s.readAuthMode = mode
	s.viewerMu.Unlock()
	return nil
}

func (s *Client) ReadAuthModeValue() tangled.ReadAuthMode {
	s.viewerMu.Lock()
	defer s.viewerMu.Unlock()
	if s.readAuthMode == "" {
		return tangled.ReadAuthViewer
	}
	return s.readAuthMode
}

// SetFosterKnot configures an explicit read-only migration host.
func (s *Client) SetFosterKnot(raw string) error {
	if raw == "" {
		s.FosterKnot = ""
		return nil
	}
	if !strings.HasPrefix(raw, "https://") {
		raw = "https://" + raw
	}
	endpoint, err := ParseKnotServiceEndpoint(raw)
	if err != nil {
		return err
	}
	s.FosterKnot = endpoint.Authority
	return nil
}

// SetJetstream configures the Jetstream WebSocket endpoint used by pr watch
// for public repositories. An empty string disables Jetstream and uses polling.
func (s *Client) SetJetstream(raw string) error {
	if strings.TrimSpace(raw) == "" {
		s.JetstreamURL = ""
		s.Jetstream = nil
		return nil
	}
	client, err := tangled.NewJetstreamClient(raw)
	if err != nil {
		return err
	}
	s.JetstreamURL = client.Endpoint
	s.Jetstream = client
	return nil
}

// SetWritePolicy configures bounded retries, backoff, and attestation failure
// handling for knot writes, merges, and attestations.
func (s *Client) SetWritePolicy(policy WritePolicy) error {
	if err := ValidateWritePolicy(policy); err != nil {
		return err
	}
	s.writePolicyCfg = policy.normalized()
	s.writePolicySet = true
	return nil
}

// SetReadVia configures how repositories and tickets are read: "bobbin"
// (default) or "knot" (resolve bare repository DIDs directly to their Knot).
func (s *Client) SetReadVia(raw string) error {
	mode := strings.ToLower(strings.TrimSpace(raw))
	switch mode {
	case "", "bobbin":
		s.ReadVia = ""
		return nil
	case "knot":
		s.ReadVia = "knot"
		return nil
	default:
		return fmt.Errorf("invalid --via mode %q (expected \"bobbin\" or \"knot\")", raw)
	}
}

type IdentityResolver interface {
	ResolveHandle(context.Context, string) (*identity.Identity, error)
	ResolveDID(context.Context, string) (*identity.Identity, error)
	ResolvePDS(context.Context, string) (string, error)
}

type AppviewClient interface {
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

type PDSClient interface {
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

type SessionProvider interface {
	CurrentDID(context.Context) (string, error)
	AuthenticatedPDS(context.Context) (PDSClient, string, error)
	PublicPDS(context.Context, string) (PDSClient, string, error)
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

type KnotClient interface {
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
	New(string, string) KnotClient
	NewPublic(string) KnotClient
	NewRestricted(string, bool) KnotClient
}

type PipelineClient interface {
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
	New(string) (PipelineClient, error)
	NewPublicOnly(string) (PipelineClient, error)
	NewWithToken(string, string) (PipelineClient, error)
}

type jetstreamSubscriber interface {
	Subscribe(context.Context, tangled.JetstreamOptions, func(tangled.JetstreamEvent) error) error
}

type ProductionSessions struct {
	auth       *atproto.AuthManager
	Resolver   IdentityResolver
	HTTPClient *http.Client
}

func (s ProductionSessions) AuthenticatedPDS(ctx context.Context) (PDSClient, string, error) {
	client, did, err := s.auth.APIClient(ctx)
	if err != nil {
		if IsNotAuthenticated(err) {
			return nil, "", ErrNotAuthenticated
		}
		return nil, "", fmt.Errorf("resume auth session: %w", err)
	}
	return &atproto.ATProto{Client: client}, did.String(), nil
}

func (s ProductionSessions) PublicPDS(ctx context.Context, handle string) (PDSClient, string, error) {
	var ident *identity.Identity
	var err error
	if strings.HasPrefix(handle, "did:") {
		ident, err = s.Resolver.ResolveDID(ctx, handle)
	} else {
		ident, err = s.Resolver.ResolveHandle(ctx, handle)
	}
	if err != nil {
		return nil, "", fmt.Errorf("resolve handle %q: %w", handle, err)
	}
	pdsURL, err := s.Resolver.ResolvePDS(ctx, ident.DID.String())
	if err != nil {
		return nil, "", fmt.Errorf("resolve PDS for %q: %w", handle, err)
	}
	return &atproto.ATProto{Client: &atclient.APIClient{Client: s.HTTPClient, Host: pdsURL}}, ident.DID.String(), nil
}

func (s ProductionSessions) APIClient(ctx context.Context) (*atclient.APIClient, error) {
	client, _, err := s.auth.APIClient(ctx)
	if err != nil {
		if IsNotAuthenticated(err) {
			return nil, ErrNotAuthenticated
		}
		return nil, fmt.Errorf("resume auth session: %w", err)
	}
	return client, nil
}

func (s ProductionSessions) OAuthSessionHasScope(ctx context.Context, scope string) (hasScope, isOAuth bool, err error) {
	return s.auth.OAuthSessionHasScope(ctx, scope)
}

func (s ProductionSessions) PeekViewerAuthReady(ctx context.Context) (string, error) {
	return s.auth.PeekViewerAuthReady(ctx)
}

type productionKnotFactory struct {
	httpClient *http.Client
	httpLogger *slog.Logger
}

type ProductionSpindleFactory struct {
	HTTPClient *http.Client
	httpLogger *slog.Logger
}

func (f ProductionSpindleFactory) New(host string) (PipelineClient, error) {
	return spindle.New(host, f.HTTPClient)
}

func (f ProductionSpindleFactory) NewPublicOnly(host string) (PipelineClient, error) {
	timeout := DefaultRequestTimeout
	if f.HTTPClient != nil && f.HTTPClient.Timeout > 0 {
		timeout = f.HTTPClient.Timeout
	}
	return spindle.New(host, atproto.NewPublicHTTPClientWithLogger(timeout, f.httpLogger))
}

func (f ProductionSpindleFactory) NewWithToken(host, token string) (PipelineClient, error) {
	return spindle.NewWithToken(host, token, f.HTTPClient)
}

func (f productionKnotFactory) New(host, token string) KnotClient {
	return knot.NewWithClient(host, token, f.httpClient)
}

func (f productionKnotFactory) NewPublic(host string) KnotClient {
	return knot.NewPublicWithClient(host, f.httpClient)
}

func (f productionKnotFactory) NewRestricted(host string, allowPrivate bool) KnotClient {
	timeout := DefaultRequestTimeout
	if f.httpClient != nil && f.httpClient.Timeout > 0 {
		timeout = f.httpClient.Timeout
	}
	return knot.NewPublicWithClient(host, atproto.NewRestrictedHTTPClientWithLogger(timeout, allowPrivate, f.httpLogger))
}

func IsNotAuthenticated(err error) bool {
	return errors.Is(err, ErrNotAuthenticated) || errors.Is(err, atproto.ErrNotAuthenticated)
}

var (
	_ IdentityResolver    = (*atproto.Resolver)(nil)
	_ AppviewClient       = (*tangled.Tangled)(nil)
	_ gitClient           = (*gitutil.Client)(nil)
	_ PDSClient           = (*atproto.ATProto)(nil)
	_ KnotClient          = (*knot.Client)(nil)
	_ PipelineClient      = (*spindle.Client)(nil)
	_ jetstreamSubscriber = (*tangled.JetstreamClient)(nil)
)

func (s ProductionSessions) CurrentDID(ctx context.Context) (string, error) {
	did, err := s.auth.CurrentDID(ctx)
	if err != nil {
		if IsNotAuthenticated(err) {
			return "", ErrNotAuthenticated
		}
		return "", err
	}
	return did.String(), nil
}

// LevelTrace is tg's trace diagnostic log level (more detailed than slog.LevelDebug).
const LevelTrace = logutil.LevelTrace

// LogConfig controls graduated diagnostic logging and TG_LOG filtering.
type LogConfig = logutil.Config

// Loggers bundles component-scoped redacting loggers for tg and Indigo.
type Loggers = logutil.Loggers

// ConfigureLogging builds component-scoped redacting loggers writing to out.
func ConfigureLogging(out io.Writer, cfg LogConfig) (*Loggers, error) {
	return logutil.New(out, cfg)
}

// ValidateLogFilter validates a TG_LOG filter string without allocating loggers.
func ValidateLogFilter(raw string) error {
	_, err := logutil.ParseFilter(raw)
	return err
}

// NewDefaultErrorLogger returns a redacting ERROR-level logger for startup defaults.
func NewDefaultErrorLogger(out io.Writer) *slog.Logger {
	return logutil.NewDefaultErrorLogger(out)
}

var ErrNotAuthenticated = errors.New("not authenticated")

const (
	SessionStatusActive  = atproto.SessionStatusActive
	SessionStatusExpired = atproto.SessionStatusExpired
	SessionStatusUnknown = atproto.SessionStatusUnknown
)

func (s *Client) AuthenticatedPDS(ctx context.Context) (PDSClient, string, error) {
	return s.Sessions.AuthenticatedPDS(ctx)
}

func (s *Client) publicPDS(ctx context.Context, handle string) (PDSClient, string, error) {
	return s.Sessions.PublicPDS(ctx, handle)
}

// CurrentDID returns the DID for the active account.
func (s *Client) CurrentDID(ctx context.Context) (string, error) {
	did, err := s.Auth.CurrentDID(ctx)
	if err != nil {
		return "", err
	}
	return did.String(), nil
}

// AccountOrSelf keeps an explicit target or returns the selected DID. A
// self-read does not require the account to have a verified public handle.
func (s *Client) AccountOrSelf(ctx context.Context, account string) (string, error) {
	if account != "" {
		return strings.TrimPrefix(account, "@"), nil
	}
	did, err := s.CurrentDID(ctx)
	if err != nil {
		if errors.Is(err, atproto.ErrNotAuthenticated) {
			return "", errors.New("not logged in; provide a handle or run \"tg auth login\"")
		}
		return "", fmt.Errorf("resume OAuth session: %w", err)
	}
	return did, nil
}

// HandleOrSelf returns handle when non-empty, otherwise the authenticated
// user's handle.
func (s *Client) HandleOrSelf(ctx context.Context, handle string) (string, error) {
	if handle != "" {
		return handle, nil
	}
	did, err := s.AccountOrSelf(ctx, "")
	if err != nil {
		return "", err
	}
	ident, err := s.Resolver.ResolveDID(ctx, did)
	if err != nil {
		return "", fmt.Errorf("resolve your DID: %w", err)
	}
	return ident.Handle.String(), nil
}

type viewerTokenCache struct {
	generation  uint64
	did         string
	token       string
	expiresAt   time.Time
	unsupported bool
}

type viewerAuthPeeker interface {
	PeekViewerAuthReady(context.Context) (string, error)
}

func (s *Client) ClearViewerTokenCache() {
	s.viewerMu.Lock()
	s.viewerCache = viewerTokenCache{generation: s.viewerCache.generation + 1}
	s.viewerMu.Unlock()
}

func (s *Client) appviewServiceDID() (string, error) {
	raw := strings.TrimSpace(s.AppviewHost)
	if raw == "" {
		return "", errors.New("appview host is empty")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("invalid appview host %q", s.AppviewHost)
	}
	return ServiceDID(parsed.Host), nil
}

func (s *Client) bobbinProxyAudience() (string, error) {
	did, err := s.appviewServiceDID()
	if err != nil {
		return "", err
	}
	return did + "#tangled_bobbin", nil
}

func (s *Client) ProxyBobbinRead(req *http.Request, endpoint syntax.NSID) (*http.Response, bool, error) {
	pdsClient, err := s.Sessions.APIClient(req.Context())
	if err != nil {
		if IsNotAuthenticated(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	proxyAud, err := s.bobbinProxyAudience()
	if err != nil {
		return nil, false, err
	}
	pdsURL, err := url.Parse(strings.TrimRight(pdsClient.Host, "/"))
	if err != nil || pdsURL.Scheme == "" || pdsURL.Host == "" {
		return nil, false, fmt.Errorf("invalid PDS host %q", pdsClient.Host)
	}
	proxyReq := req.Clone(req.Context())
	proxyReq.URL.Scheme = pdsURL.Scheme
	proxyReq.URL.Host = pdsURL.Host
	proxyReq.Host = pdsURL.Host
	proxyReq.RequestURI = ""
	proxyReq.Header.Del("Authorization")
	proxyReq.Header.Del("X-Tangled-Viewer")
	proxyReq.Header.Set("Atproto-Proxy", proxyAud)
	if s.logger != nil {
		s.logger.Log(req.Context(), LevelTrace, "proxying bobbin read via PDS", "endpoint", string(endpoint), "proxy", proxyAud, "pds", pdsURL.Host)
	}
	httpClient := pdsClient.Client
	if httpClient == nil {
		httpClient = s.HTTPClient
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	httpClient = tangled.NewViewerHTTPClient(httpClient)
	if pdsClient.Auth != nil {
		resp, doErr := pdsClient.Auth.DoWithAuth(httpClient, proxyReq, endpoint)
		return resp, doErr == nil, doErr
	}
	resp, doErr := httpClient.Do(proxyReq) //nolint:gosec // PDS host comes from the authenticated session
	return resp, doErr == nil, doErr
}

func (s *Client) BobbinReadServiceToken(ctx context.Context, endpoint syntax.NSID) (string, error) {
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		if IsNotAuthenticated(err) {
			return "", nil
		}
		return "", err
	}
	aud, err := s.bobbinProxyAudience()
	if err != nil {
		return "", err
	}
	if s.logger != nil {
		s.logger.Log(ctx, LevelTrace, "minting bobbin read service token", "endpoint", string(endpoint), "aud", aud)
	}
	token, err := pds.GetServiceAuth(ctx, aud, string(endpoint))
	if err != nil {
		return "", WrapPrivateAuthError(fmt.Sprintf("could not sign %s for Bobbin", endpoint), err)
	}
	return token, nil
}

// ViewerToken returns a cached Bobbin viewer token for optional-auth reads, or
// an empty string when unauthenticated, when an older OAuth session lacks the
// required grants, or when the appview does not support viewer tokens.
func (s *Client) ViewerToken(ctx context.Context) (string, error) {
	activeDID, ready := s.activeViewerDID(ctx)
	if !ready {
		return "", nil
	}

	started := s.WatchTime()
	token, gen, cached, unsupported := s.cachedViewerToken(activeDID, started)
	if unsupported {
		return "", nil
	}
	if cached {
		return token, nil
	}
	return s.mintViewerToken(ctx, activeDID, started, gen), nil
}

func (s *Client) activeViewerDID(ctx context.Context) (string, bool) {
	peeker, ok := s.Sessions.(viewerAuthPeeker)
	if !ok {
		return "", true
	}
	did, err := peeker.PeekViewerAuthReady(ctx)
	if err != nil || did == "" {
		return "", false
	}
	return did, true
}

func (s *Client) cachedViewerToken(activeDID string, started time.Time) (token string, gen uint64, cached, unsupported bool) {
	s.viewerMu.Lock()
	defer s.viewerMu.Unlock()
	gen = s.viewerCache.generation
	if s.viewerCache.unsupported {
		return "", gen, false, true
	}
	if s.viewerCache.token != "" && (activeDID == "" || s.viewerCache.did == activeDID) && started.Add(time.Minute).Before(s.viewerCache.expiresAt) {
		return s.viewerCache.token, gen, true, false
	}
	return "", gen, false, false
}

func (s *Client) mintViewerToken(ctx context.Context, activeDID string, started time.Time, gen uint64) string {
	pds, did, err := s.AuthenticatedPDS(ctx)
	if err != nil || (activeDID != "" && did != activeDID) {
		return ""
	}
	aud, err := s.appviewServiceDID()
	if err != nil {
		return ""
	}
	if s.logger != nil {
		s.logger.Log(ctx, LevelTrace, "minting bobbin viewer token", "did", did, "aud", aud)
	}
	serviceToken, err := pds.GetServiceAuth(ctx, aud, "org.tangled.temp.viewer.createToken")
	if err != nil {
		return ""
	}
	minted, err := s.Appview.CreateViewerToken(ctx, serviceToken)
	if err != nil {
		if isViewerTokenUnsupported(err) {
			s.viewerMu.Lock()
			if s.viewerCache.generation == gen {
				s.viewerCache.unsupported = true
			}
			s.viewerMu.Unlock()
		}
		return ""
	}
	expiresAt, ok := viewerTokenExpiry(started, minted)
	if !ok {
		return ""
	}
	s.viewerMu.Lock()
	defer s.viewerMu.Unlock()
	if s.viewerCache.generation != gen {
		return ""
	}
	s.viewerCache = viewerTokenCache{
		generation: gen,
		did:        did,
		token:      minted.Token,
		expiresAt:  expiresAt,
	}
	return minted.Token
}

// viewerTokenExpiry computes the local expiry time for a minted viewer token.
// When Bobbin includes issuedAt, lifetime is anchored to the local clock so
// clock skew between client and server does not misclassify token expiry.
func viewerTokenExpiry(started time.Time, minted *tangled.ViewerToken) (time.Time, bool) {
	if minted == nil {
		return time.Time{}, false
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, minted.ExpiresAt)
	if err != nil {
		return time.Time{}, false
	}
	if minted.IssuedAt != "" {
		issuedAt, err := time.Parse(time.RFC3339Nano, minted.IssuedAt)
		if err != nil {
			return time.Time{}, false
		}
		lifetime := expiresAt.Sub(issuedAt)
		if lifetime <= 0 {
			return time.Time{}, false
		}
		return started.Add(lifetime), true
	}
	if !expiresAt.After(started) {
		return time.Time{}, false
	}
	return expiresAt, true
}

func isViewerTokenUnsupported(err error) bool {
	var apiErr *atclient.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode == http.StatusNotFound ||
		apiErr.StatusCode == http.StatusNotImplemented ||
		apiErr.Name == "MethodNotImplemented" ||
		apiErr.Name == "MethodNotFound" ||
		apiErr.Name == "XRPCNotSupported"
}

func WrapPrivateAuthError(action string, err error) error {
	if isPermissionError(err) {
		return fmt.Errorf("%s; run \"tg auth login\" again: %w", action, err)
	}
	return fmt.Errorf("%s: %w", action, err)
}

func isPermissionError(err error) bool {
	if errors.Is(err, atproto.ErrOAuthScopeMismatch) || errors.Is(err, ErrNotAuthenticated) {
		return true
	}
	if apiErr, ok := errors.AsType[*atclient.APIError](err); ok {
		return apiErr.StatusCode == http.StatusUnauthorized ||
			apiErr.StatusCode == http.StatusForbidden ||
			apiErr.Name == "InvalidToken" ||
			apiErr.Name == "ExpiredToken" ||
			apiErr.Name == "ScopeMissingError"
	}
	return false
}

func (s *Client) GetPocketDeclaration(ctx context.Context, pds PDSClient, rkey string) (*tangled.PocketRecord, error) {
	return s.getPocketRecord(ctx, pds, tangled.DeclarationCollection, rkey)
}

func (s *Client) getPocketRecord(ctx context.Context, pds PDSClient, collection, rkey string) (*tangled.PocketRecord, error) {
	token, err := pds.GetServiceAuth(ctx, tangled.DefaultPocketAudience, "com.bad-example.pocket.getRecord")
	if err != nil {
		return nil, WrapPrivateAuthError("could not authorize reading from Pocket", err)
	}
	return s.Appview.GetPocketRecord(ctx, token, collection, rkey)
}

func (s *Client) PutPocketRecord(ctx context.Context, pds PDSClient, collection, rkey string, record any) error {
	token, err := pds.GetServiceAuth(ctx, tangled.DefaultPocketAudience, "com.bad-example.pocket.putRecord")
	if err != nil {
		return WrapPrivateAuthError("could not authorize writing to Pocket", err)
	}
	return s.Appview.PutPocketRecord(ctx, token, collection, rkey, record)
}

func (s *Client) DeletePocketRecord(ctx context.Context, pds PDSClient, collection, rkey string) error {
	token, err := pds.GetServiceAuth(ctx, tangled.DefaultPocketAudience, "com.bad-example.pocket.deleteRecord")
	if err != nil {
		return WrapPrivateAuthError("could not authorize deleting from Pocket", err)
	}
	err = s.Appview.DeletePocketRecord(ctx, token, collection, rkey)
	if IsRecordNotFound(err) {
		return nil
	}
	return err
}

// KnotReader returns a public Knot client for public repositories and a
// repo-addressed service-auth client for private repositories.
func (s *Client) KnotReader(ctx context.Context, repo *tangled.Repo) (KnotClient, error) {
	return s.KnotReaderForHost(ctx, repo.Value.Knot, StringValue(repo.Value.RepoDid), repo.IsPrivate(), "com.atproto.repo.getRecord")
}

func (s *Client) KnotReaderForHost(ctx context.Context, host, repoDID string, private bool, method string) (KnotClient, error) {
	if !private {
		return s.Knot.NewPublic(host), nil
	}
	pds, _, err := s.AuthenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return nil, WrapPrivateAuthError(fmt.Sprintf("could not authorize %s on private repository", method), err)
	}
	return s.Knot.New(host, token), nil
}

// WriteTokenAudienceFor picks repoDID when the Knot advertises
// knot-repo-write-tokens, falling back to the Knot service DID on older Knots.
func WriteTokenAudienceFor(description *knot.Description, knotHost, repoDID string) string {
	if repoDID != "" && description.HasCapability(knot.CapabilityRepoWriteTokens) {
		return repoDID
	}
	return ServiceDID(knotHost)
}

func (s *Client) WriteTokenAudience(ctx context.Context, knotHost, repoDID string) string {
	if repoDID == "" {
		return ServiceDID(knotHost)
	}
	description, err := s.Knot.NewPublic(knotHost).DescribeKnot(ctx)
	if err != nil {
		return ServiceDID(knotHost)
	}
	return WriteTokenAudienceFor(description, knotHost, repoDID)
}

// RequirePrivateReposCapability checks support before sending private data.
// Older Knots ignore createRepo's private field and create a public repository.
func (s *Client) RequirePrivateReposCapability(ctx context.Context, host string) error {
	description, err := s.Knot.NewPublic(host).DescribeKnot(ctx)
	if err != nil {
		return fmt.Errorf("check private repository support on Knot %q: %w", host, err)
	}
	if !description.HasCapability(knot.CapabilityPrivateRepos) {
		return fmt.Errorf("knot %q does not support private repositories; choose a Knot with the %s capability", host, knot.CapabilityPrivateRepos)
	}
	return nil
}

func (s *Client) RefreshPrivateLease(ctx context.Context, pds PDSClient, knotHost, repoDID string) error {
	token, err := pds.GetServiceAuth(ctx, repoDID, "org.tangled.space.refreshLease")
	if err != nil {
		return err
	}
	_, err = s.Knot.New(knotHost, token).RefreshLease(ctx, repoDID)
	return err
}

// AwaitPrivateRepoIndexed waits for the initial private repository index.
// AwaitRecord cannot watch a private repository until Bobbin indexes it for the
// first time.
func (s *Client) AwaitPrivateRepoIndexed(ctx context.Context, repoDID string) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, err := s.Appview.GetRepoByDID(ctx, repoDID)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-ticker.C:
		}
	}
}

var declareRepoRetryDelays = []time.Duration{
	2 * time.Second,
	5 * time.Second,
}

func isSpindleRepoNotReady(err error) bool {
	apiErr, ok := errors.AsType[*atclient.APIError](err)
	return ok && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusServiceUnavailable)
}

func (s *Client) declarePrivateRepoOnce(ctx context.Context, pds PDSClient, audience, resolvedHost, repoDID string) error {
	token, err := pds.GetServiceAuth(ctx, audience, "org.tangled.ci.declareRepo")
	if err != nil {
		return err
	}
	client, err := s.Spindle.NewWithToken(resolvedHost, token)
	if err != nil {
		return err
	}
	return client.DeclareRepo(ctx, repoDID)
}

func (s *Client) DeclarePrivateRepoOnSpindle(ctx context.Context, pds PDSClient, spindleHost, repoDID string) error {
	audience := spindleHost
	if !strings.HasPrefix(audience, "did:") {
		var err error
		audience, err = spindle.ServiceDID(spindleHost)
		if err != nil {
			return err
		}
	}
	resolvedHost := spindleHost
	if strings.HasPrefix(resolvedHost, "did:") {
		ident, err := s.Resolver.ResolveDID(ctx, resolvedHost)
		if err != nil {
			return fmt.Errorf("resolve Spindle DID: %w", err)
		}
		service := ident.Services["tangled_spindle"]
		if service.Type != "TangledSpindle" || service.URL == "" {
			return errors.New("spindle DID has no TangledSpindle service")
		}
		resolvedHost = service.URL
	}
	// A newly created private repo may not be visible to the spindle yet;
	// retry transient 404/503 responses with a fresh service-auth token.
	for _, wait := range declareRepoRetryDelays {
		err := s.declarePrivateRepoOnce(ctx, pds, audience, resolvedHost, repoDID)
		if err == nil || !isSpindleRepoNotReady(err) {
			return err
		}
		if sleepErr := s.sleepWrite(ctx, wait); sleepErr != nil {
			return sleepErr
		}
	}
	return s.declarePrivateRepoOnce(ctx, pds, audience, resolvedHost, repoDID)
}
