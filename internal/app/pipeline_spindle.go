package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// SpindleInfoOptions configures spindle inspection policy.
type SpindleInfoOptions struct {
	// PublicOnly restricts probes to HTTPS endpoints on public IP addresses
	// without following redirects, unless explicitly approved in
	// TG_SPINDLE_ALLOW_PRIVATE.
	PublicOnly bool
}

// SpindleInfo describes the spindle configured for a repository (or an explicit
// spindle hostname/DID) and probes its health endpoint.
func (s *Service) SpindleInfo(ctx context.Context, target *Target, host string, opts ...SpindleInfoOptions) (*SpindleInfoResult, error) {
	var options SpindleInfoOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	resolvedHost, err := s.resolveSpindleHost(ctx, target, host)
	if err != nil {
		return nil, err
	}
	client, err := s.spindleInfoClient(resolvedHost, options.PublicOnly)
	if err != nil {
		return nil, err
	}
	description, descErr := client.DescribeSpindle(ctx)
	health, healthErr := client.Health(ctx)
	if descErr != nil && healthErr != nil {
		return nil, fmt.Errorf("inspect spindle %q: %w", resolvedHost, descErr)
	}
	result := &SpindleInfoResult{
		Host:         resolvedHost,
		Capabilities: []string{},
	}
	if description != nil {
		result.DID = description.DID
		result.Version = description.Version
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

func (s *Service) spindleInfoClient(resolvedHost string, publicOnly bool) (pipelineClient, error) {
	if publicOnly && !isApprovedPrivateSpindle(resolvedHost, os.Getenv("TG_SPINDLE_ALLOW_PRIVATE")) {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(resolvedHost)), "http://") {
			return nil, fmt.Errorf("restricted spindle probe requires https (approve %q in TG_SPINDLE_ALLOW_PRIVATE to allow private endpoints)", resolvedHost)
		}
		client, err := s.spindle.NewPublicOnly(resolvedHost)
		if err != nil {
			return nil, fmt.Errorf("connect to spindle: %w", err)
		}
		return client, nil
	}
	client, err := s.spindle.New(resolvedHost)
	if err != nil {
		return nil, fmt.Errorf("connect to spindle: %w", err)
	}
	return client, nil
}

func isApprovedPrivateSpindle(resolvedHost, allowlist string) bool {
	if strings.TrimSpace(allowlist) == "" {
		return false
	}
	targetScheme, targetHost, ok := normalizeSpindleOrigin(resolvedHost)
	if !ok {
		return false
	}
	for entry := range strings.SplitSeq(allowlist, ",") {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		hasScheme := strings.Contains(trimmed, "://")
		entryScheme, entryHost, entryOK := normalizeSpindleOrigin(trimmed)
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

func normalizeSpindleOrigin(raw string) (scheme, host string, ok bool) {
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

func (s *Service) resolveSpindleHost(ctx context.Context, target *Target, host string) (string, error) {
	raw := strings.TrimSpace(host)
	if raw == "" {
		if target == nil {
			return "", errors.New("spindle host or repository target is required")
		}
		resolved, _, err := s.pipelineTarget(ctx, *target)
		return resolved, err
	}
	if strings.HasPrefix(raw, "did:") {
		ident, err := s.resolver.ResolveDID(ctx, raw)
		if err != nil {
			return "", fmt.Errorf("resolve spindle DID: %w", err)
		}
		service := ident.Services["tangled_spindle"]
		if service.Type != "TangledSpindle" || service.URL == "" {
			return "", errors.New("spindle DID has no TangledSpindle service")
		}
		return service.URL, nil
	}
	return raw, nil
}
