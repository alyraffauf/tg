package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

// InspectIdentity resolves a DID or handle and classifies it as account, repo,
// knot, or spindle based on its DID document services.
func (s *Service) InspectIdentity(ctx context.Context, raw string) (*IdentityResult, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	if trimmed == "" {
		return nil, errors.New("DID or handle is required")
	}
	var ident *identity.Identity
	var err error
	if strings.HasPrefix(trimmed, "did:") {
		if _, parseErr := syntax.ParseDID(trimmed); parseErr != nil {
			return nil, fmt.Errorf("invalid DID %q: %w", trimmed, parseErr)
		}
		ident, err = s.resolver.ResolveDID(ctx, trimmed)
	} else {
		ident, err = s.resolver.ResolveHandle(ctx, trimmed)
	}
	if err != nil {
		return nil, err
	}
	return classifyIdentity(ident), nil
}

func classifyIdentity(ident *identity.Identity) *IdentityResult {
	did := ident.DID.String()
	handle := ""
	if !ident.Handle.IsInvalidHandle() && ident.Handle.String() != "" {
		handle = ident.Handle.String()
	}

	services, pds, knotHost, spindleHost := extractIdentityServices(ident.Services)
	kind := identityKind(did, knotHost, spindleHost)

	return &IdentityResult{
		DID:      did,
		Kind:     kind,
		Handle:   handle,
		PDS:      pds,
		Knot:     knotHost,
		Spindle:  spindleHost,
		Services: services,
	}
}

func extractIdentityServices(raw map[string]identity.ServiceEndpoint) ([]IdentityService, string, string, string) {
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	services := make([]IdentityService, 0, len(keys))
	var pds, knotHost, spindleHost string
	for _, key := range keys {
		svc := raw[key]
		id := key
		if !strings.HasPrefix(id, "#") {
			id = "#" + id
		}
		services = append(services, IdentityService{
			ID:       id,
			Type:     svc.Type,
			Endpoint: svc.URL,
		})
		switch {
		case key == "atproto_pds" && svc.Type == "AtprotoPersonalDataServer":
			pds = svc.URL
		case key == "tangled_knot" && svc.Type == "TangledKnot":
			knotHost = hostFromURL(svc.URL)
		case key == "tangled_spindle" && svc.Type == "TangledSpindle":
			spindleHost = hostFromURL(svc.URL)
		}
	}
	return services, pds, knotHost, spindleHost
}

func identityKind(did, knotHost, spindleHost string) string {
	if didWebHost, ok := didWebHostname(did); ok {
		if knotHost != "" && strings.EqualFold(didWebHost, knotHost) {
			return "knot"
		}
		if spindleHost != "" && strings.EqualFold(didWebHost, spindleHost) {
			return "spindle"
		}
	}
	if knotHost != "" {
		return "repo"
	}
	return "account"
}

func hostFromURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Host)
}

func didWebHostname(did string) (string, bool) {
	rest, ok := strings.CutPrefix(did, "did:web:")
	if !ok || rest == "" {
		return "", false
	}
	decoded, err := url.PathUnescape(rest)
	if err != nil || decoded == "" {
		return "", false
	}
	return strings.ToLower(decoded), true
}
