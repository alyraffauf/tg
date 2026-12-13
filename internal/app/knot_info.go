package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/alyraffauf/tg/knot"
)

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
func (s *Service) KnotInfo(ctx context.Context, hostOrDID string, opts ...KnotProbeOptions) (*KnotInfoResult, error) {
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
func (s *Service) KnotMembers(ctx context.Context, hostOrDID string, opts ...KnotProbeOptions) (*KnotMemberListResult, error) {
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

func (s *Service) resolverForProbe(publicOnly bool) identityResolver {
	if publicOnly && s.publicResolver != nil {
		return s.publicResolver
	}
	return s.resolver
}

func resolveHandleForDID(ctx context.Context, resolver identityResolver, did string) string {
	if resolver == nil || did == "" {
		return ""
	}
	ident, err := resolver.ResolveDID(ctx, did)
	if err != nil || ident == nil || ident.Handle.IsInvalidHandle() {
		return ""
	}
	return ident.Handle.String()
}

func resolveKnotProbeHost(ctx context.Context, resolver identityResolver, raw string) (string, error) {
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
		endpoint, err := parseKnotServiceEndpoint(service.URL)
		if err != nil {
			return "", err
		}
		return endpoint.Authority, nil
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "http://") {
		return "", fmt.Errorf("knot endpoint must use https, got %q", trimmed)
	}
	if strings.Contains(trimmed, "://") {
		endpoint, err := parseKnotServiceEndpoint(trimmed)
		if err != nil {
			return "", err
		}
		return endpoint.Authority, nil
	}
	return parseKnotHostname(trimmed)
}

func (s *Service) knotProbeClient(host string, publicOnly bool) knotClient {
	if publicOnly {
		allowPrivate := isApprovedPrivateEndpoint(host, os.Getenv("TG_KNOT_ALLOW_PRIVATE"))
		return s.knot.NewRestricted(host, allowPrivate)
	}
	return s.knot.NewPublic(host)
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
