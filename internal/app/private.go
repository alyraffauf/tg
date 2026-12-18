package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/knot"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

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

func (s *Service) clearViewerTokenCache() {
	s.viewerMu.Lock()
	s.viewerCache = viewerTokenCache{generation: s.viewerCache.generation + 1}
	s.viewerMu.Unlock()
}

func (s *Service) appviewServiceDID() (string, error) {
	raw := strings.TrimSpace(s.appviewHost)
	if raw == "" {
		return "", errors.New("appview host is empty")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("invalid appview host %q", s.appviewHost)
	}
	return serviceDID(parsed.Host), nil
}

func (s *Service) bobbinProxyAudience() (string, error) {
	did, err := s.appviewServiceDID()
	if err != nil {
		return "", err
	}
	return did + "#tangled_bobbin", nil
}

func (s *Service) proxyBobbinRead(req *http.Request, endpoint syntax.NSID) (*http.Response, bool, error) {
	pdsClient, err := s.sessions.APIClient(req.Context())
	if err != nil {
		if isNotAuthenticated(err) {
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
		httpClient = s.httpClient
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

func (s *Service) bobbinReadServiceToken(ctx context.Context, endpoint syntax.NSID) (string, error) {
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		if isNotAuthenticated(err) {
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
		return "", wrapPrivateAuthError(fmt.Sprintf("could not sign %s for Bobbin", endpoint), err)
	}
	return token, nil
}

// viewerToken returns a cached Bobbin viewer token for optional-auth reads, or
// an empty string when unauthenticated, when an older OAuth session lacks the
// required grants, or when the appview does not support viewer tokens.
func (s *Service) viewerToken(ctx context.Context) (string, error) {
	activeDID, ready := s.activeViewerDID(ctx)
	if !ready {
		return "", nil
	}

	started := s.watchTime()
	token, gen, cached, unsupported := s.cachedViewerToken(activeDID, started)
	if unsupported {
		return "", nil
	}
	if cached {
		return token, nil
	}
	return s.mintViewerToken(ctx, activeDID, started, gen), nil
}

func (s *Service) activeViewerDID(ctx context.Context) (string, bool) {
	peeker, ok := s.sessions.(viewerAuthPeeker)
	if !ok {
		return "", true
	}
	did, err := peeker.PeekViewerAuthReady(ctx)
	if err != nil || did == "" {
		return "", false
	}
	return did, true
}

func (s *Service) cachedViewerToken(activeDID string, started time.Time) (token string, gen uint64, cached, unsupported bool) {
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

func (s *Service) mintViewerToken(ctx context.Context, activeDID string, started time.Time, gen uint64) string {
	pds, did, err := s.authenticatedPDS(ctx)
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
	minted, err := s.appview.CreateViewerToken(ctx, serviceToken)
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

func wrapPrivateAuthError(action string, err error) error {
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

func (s *Service) getPocketDeclaration(ctx context.Context, pds pdsClient, rkey string) (*tangled.PocketRecord, error) {
	return s.getPocketRecord(ctx, pds, tangled.DeclarationCollection, rkey)
}

func (s *Service) getPocketRecord(ctx context.Context, pds pdsClient, collection, rkey string) (*tangled.PocketRecord, error) {
	token, err := pds.GetServiceAuth(ctx, tangled.DefaultPocketAudience, "com.bad-example.pocket.getRecord")
	if err != nil {
		return nil, wrapPrivateAuthError("could not authorize reading from Pocket", err)
	}
	return s.appview.GetPocketRecord(ctx, token, collection, rkey)
}

func (s *Service) putPocketRecord(ctx context.Context, pds pdsClient, collection, rkey string, record any) error {
	token, err := pds.GetServiceAuth(ctx, tangled.DefaultPocketAudience, "com.bad-example.pocket.putRecord")
	if err != nil {
		return wrapPrivateAuthError("could not authorize writing to Pocket", err)
	}
	return s.appview.PutPocketRecord(ctx, token, collection, rkey, record)
}

func (s *Service) deletePocketRecord(ctx context.Context, pds pdsClient, collection, rkey string) error {
	token, err := pds.GetServiceAuth(ctx, tangled.DefaultPocketAudience, "com.bad-example.pocket.deleteRecord")
	if err != nil {
		return wrapPrivateAuthError("could not authorize deleting from Pocket", err)
	}
	err = s.appview.DeletePocketRecord(ctx, token, collection, rkey)
	if isRecordNotFound(err) {
		return nil
	}
	return err
}

// knotReader returns a public Knot client for public repositories and a
// repo-addressed service-auth client for private repositories.
func (s *Service) knotReader(ctx context.Context, repo *tangled.Repo) (knotClient, error) {
	return s.knotReaderForHost(ctx, repo.Value.Knot, stringValue(repo.Value.RepoDid), repo.IsPrivate(), "com.atproto.repo.getRecord")
}

func (s *Service) knotReaderForHost(ctx context.Context, host, repoDID string, private bool, method string) (knotClient, error) {
	if !private {
		return s.knot.NewPublic(host), nil
	}
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, err
	}
	token, err := pds.GetServiceAuth(ctx, repoDID, method)
	if err != nil {
		return nil, wrapPrivateAuthError(fmt.Sprintf("could not authorize %s on private repository", method), err)
	}
	return s.knot.New(host, token), nil
}

// writeTokenAudienceFor picks repoDID when the Knot advertises
// knot-repo-write-tokens, falling back to the Knot service DID on older Knots.
func writeTokenAudienceFor(description *knot.Description, knotHost, repoDID string) string {
	if repoDID != "" && description.HasCapability(knot.CapabilityRepoWriteTokens) {
		return repoDID
	}
	return serviceDID(knotHost)
}

func (s *Service) writeTokenAudience(ctx context.Context, knotHost, repoDID string) string {
	if repoDID == "" {
		return serviceDID(knotHost)
	}
	description, err := s.knot.NewPublic(knotHost).DescribeKnot(ctx)
	if err != nil {
		return serviceDID(knotHost)
	}
	return writeTokenAudienceFor(description, knotHost, repoDID)
}

// Older Knots ignore createRepo's private field and create a public repository.
func (s *Service) requirePrivateReposCapability(ctx context.Context, host string) error {
	description, err := s.knot.NewPublic(host).DescribeKnot(ctx)
	if err != nil {
		return fmt.Errorf("check private repository support on Knot %q: %w", host, err)
	}
	if !description.HasCapability(knot.CapabilityPrivateRepos) {
		return fmt.Errorf("knot %q does not support private repositories; choose a Knot with the %s capability", host, knot.CapabilityPrivateRepos)
	}
	return nil
}

func (s *Service) refreshPrivateLease(ctx context.Context, pds pdsClient, knotHost, repoDID string) error {
	token, err := pds.GetServiceAuth(ctx, repoDID, "org.tangled.space.refreshLease")
	if err != nil {
		return err
	}
	_, err = s.knot.New(knotHost, token).RefreshLease(ctx, repoDID)
	return err
}

// AwaitRecord cannot watch a private repository until Bobbin indexes it for the
// first time.
func (s *Service) awaitPrivateRepoIndexed(ctx context.Context, repoDID string) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, err := s.appview.GetRepoByDID(ctx, repoDID)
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

func (s *Service) declarePrivateRepoOnSpindle(ctx context.Context, pds pdsClient, spindleHost, repoDID string) error {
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
		ident, err := s.resolver.ResolveDID(ctx, resolvedHost)
		if err != nil {
			return fmt.Errorf("resolve Spindle DID: %w", err)
		}
		service := ident.Services["tangled_spindle"]
		if service.Type != "TangledSpindle" || service.URL == "" {
			return errors.New("spindle DID has no TangledSpindle service")
		}
		resolvedHost = service.URL
	}
	token, err := pds.GetServiceAuth(ctx, audience, "org.tangled.ci.declareRepo")
	if err != nil {
		return err
	}
	client, err := s.spindle.NewWithToken(resolvedHost, token)
	if err != nil {
		return err
	}
	return client.DeclareRepo(ctx, repoDID)
}
