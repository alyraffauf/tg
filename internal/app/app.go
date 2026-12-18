// Package app contains tg's frontend-independent operations and data types.
package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/tangled"
)

type Service struct {
	watchNow             func() time.Time
	watchDirectory       string
	watchScope           string
	fosterKnot           string
	readVia              string
	jetstreamURL         string
	webURL               string
	attestationDirectory string
	skillDirectory       string
	appviewHost          string
	readAuthMode         tangled.ReadAuthMode
	viewerMu             sync.Mutex
	viewerCache          viewerTokenCache
	resolver             identityResolver
	publicResolver       identityResolver
	appview              appviewClient
	sessions             sessionProvider
	auth                 *atproto.AuthManager
	git                  gitClient
	knot                 knotClientFactory
	spindle              spindleClientFactory
	jetstream            jetstreamSubscriber
	httpClient           *http.Client
	logger               *slog.Logger
	writePolicySet       bool
	writePolicyCfg       WritePolicy
	writeSleep           func(context.Context, time.Duration) error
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
	Stdout         io.Writer
	Stderr         io.Writer
	RequestTimeout time.Duration
	Loggers        *Loggers
	Quiet          bool
}

// NewWithStreams creates production dependencies with configurable command
// output streams.
func NewWithStreams(appviewHost string, stdout, stderr io.Writer) *Service {
	return NewWithOptions(appviewHost, Options{Stdout: stdout, Stderr: stderr})
}

// NewWithOptions creates production dependencies with configurable command
// streams and request timeout. A non-positive RequestTimeout uses
// DefaultRequestTimeout.
func NewWithOptions(appviewHost string, opts Options) *Service {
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
	gitClient.Logger = gitLogger
	gitClient.Quiet = opts.Quiet
	service := &Service{
		watchScope:     appviewHost,
		appviewHost:    appviewHost,
		resolver:       resolver,
		publicResolver: publicResolver,
		sessions:       productionSessions{auth: auth, resolver: resolver, httpClient: httpClient},
		auth:           auth,
		git:            gitClient,
		knot:           productionKnotFactory{httpClient: httpClient, httpLogger: httpLogger},
		spindle:        productionSpindleFactory{httpClient: httpClient, httpLogger: httpLogger},
		httpClient:     httpClient,
		logger:         appLogger,
	}
	service.appview = &tangled.Tangled{
		Client: &atclient.APIClient{
			Client: tangled.NewViewerHTTPClient(httpClient),
			Host:   appviewHost,
			Auth: tangled.ViewerAuth{
				Mode:         service.readAuthModeValue,
				Token:        service.viewerToken,
				Proxy:        service.proxyBobbinRead,
				ServiceToken: service.bobbinReadServiceToken,
			},
		},
		Logger: tangledLogger,
	}
	return service
}

func (s *Service) requestTimeout() time.Duration {
	if s != nil && s.httpClient != nil && s.httpClient.Timeout > 0 {
		return s.httpClient.Timeout
	}
	return DefaultRequestTimeout
}

// SetOAuthCallbackURL configures the loopback redirect URI used for the next
// OAuth login. Should be called with the address of a freshly bound local
// listener before StartLogin.
func (s *Service) SetOAuthCallbackURL(callbackURL string) {
	s.auth.SetCallbackURL(callbackURL)
}

// SetAccount selects the account used by subsequent service operations.
func (s *Service) SetAccount(selector string) {
	s.auth.SetAccount(selector)
	s.clearViewerTokenCache()
}

// SetPinnedAccount configures the per-checkout pinned account (from git config
// tangled.user). Explicit SetAccount calls take precedence over it.
func (s *Service) SetPinnedAccount(selector string) {
	s.auth.SetPinnedAccount(selector)
	s.clearViewerTokenCache()
}

// ApplyPinnedAccount reads tangled.user from the current Git checkout's local
// config and applies it as the service's pinned account when present. Errors
// reading local Git config are ignored so commands outside a repository or
// with broken Git configs keep working.
func (s *Service) ApplyPinnedAccount(ctx context.Context) string {
	if s.git == nil {
		return ""
	}
	pinned, err := s.git.PinnedAccount(ctx)
	if err != nil || pinned == "" {
		return ""
	}
	s.SetPinnedAccount(pinned)
	return pinned
}

// SetActAs temporarily delegates operations in this process to orgSelector
// while retaining the current account as controller.
func (s *Service) SetActAs(orgSelector string) {
	s.auth.SetActAs(orgSelector)
	s.clearViewerTokenCache()
}

// SetReadAuth configures how Bobbin GET reads authenticate: viewer (default),
// proxied (PDS atproto-proxy), signed (service-auth Bearer), or none (anonymous).
func (s *Service) SetReadAuth(raw string) error {
	mode, err := tangled.ParseReadAuthMode(raw)
	if err != nil {
		return err
	}
	s.viewerMu.Lock()
	s.readAuthMode = mode
	s.viewerMu.Unlock()
	return nil
}

func (s *Service) readAuthModeValue() tangled.ReadAuthMode {
	s.viewerMu.Lock()
	defer s.viewerMu.Unlock()
	if s.readAuthMode == "" {
		return tangled.ReadAuthViewer
	}
	return s.readAuthMode
}

// SetFosterKnot configures an explicit read-only migration host.
func (s *Service) SetFosterKnot(raw string) error {
	if raw == "" {
		s.fosterKnot = ""
		return nil
	}
	if !strings.HasPrefix(raw, "https://") {
		raw = "https://" + raw
	}
	endpoint, err := parseKnotServiceEndpoint(raw)
	if err != nil {
		return err
	}
	s.fosterKnot = endpoint.Authority
	return nil
}

// SetJetstream configures the Jetstream WebSocket endpoint used by pr watch
// for public repositories. An empty string disables Jetstream and uses polling.
func (s *Service) SetJetstream(raw string) error {
	if strings.TrimSpace(raw) == "" {
		s.jetstreamURL = ""
		s.jetstream = nil
		return nil
	}
	client, err := tangled.NewJetstreamClient(raw)
	if err != nil {
		return err
	}
	s.jetstreamURL = client.Endpoint
	s.jetstream = client
	return nil
}

// SetWritePolicy configures bounded retries, backoff, and attestation failure
// handling for knot writes, merges, and attestations.
func (s *Service) SetWritePolicy(policy WritePolicy) error {
	if err := ValidateWritePolicy(policy); err != nil {
		return err
	}
	s.writePolicyCfg = policy.normalized()
	s.writePolicySet = true
	return nil
}

// SetReadVia configures how repositories and tickets are read: "bobbin"
// (default) or "knot" (resolve bare repository DIDs directly to their Knot).
func (s *Service) SetReadVia(raw string) error {
	mode := strings.ToLower(strings.TrimSpace(raw))
	switch mode {
	case "", "bobbin":
		s.readVia = ""
		return nil
	case "knot":
		s.readVia = "knot"
		return nil
	default:
		return fmt.Errorf("invalid --via mode %q (expected \"bobbin\" or \"knot\")", raw)
	}
}
