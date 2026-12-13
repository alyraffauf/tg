package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// SpindleInfo describes the spindle configured for a repository (or an explicit
// spindle hostname/DID) and probes its health endpoint.
func (s *Service) SpindleInfo(ctx context.Context, target *Target, host string) (*SpindleInfoResult, error) {
	resolvedHost, err := s.resolveSpindleHost(ctx, target, host)
	if err != nil {
		return nil, err
	}
	client, err := s.spindle.New(resolvedHost)
	if err != nil {
		return nil, fmt.Errorf("connect to spindle: %w", err)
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
