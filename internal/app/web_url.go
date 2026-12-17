package app

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// DefaultWebURL is Tangled's default web frontend base URL for generated links.
const DefaultWebURL = "https://tangled.org"

// ValidateWebURL checks that raw is an http:// or https:// base URL without
// credentials, query parameters, or fragments, and returns it normalized with
// a lowercase host and no trailing slashes.
func ValidateWebURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("invalid web URL: must not be empty")
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", errors.New("invalid web URL: must not contain whitespace")
	}
	if strings.Contains(trimmed, "#") {
		return "", errors.New("invalid web URL: must not include query parameters or fragments")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid web URL: %w", err)
	}
	if err = validateParsedWebURL(parsed); err != nil {
		return "", err
	}
	parsed.Host = strings.ToLower(parsed.Host)
	return strings.TrimRight(parsed.String(), "/"), nil
}

func validateParsedWebURL(parsed *url.URL) error {
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("invalid web URL: must use http or https scheme")
	}
	if parsed.Opaque != "" {
		return errors.New("invalid web URL: must include a host")
	}
	if parsed.User != nil {
		return errors.New("invalid web URL: must not include credentials")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return errors.New("invalid web URL: must not include query parameters or fragments")
	}
	return validateWebURLHost(parsed)
}

func validateWebURLHost(parsed *url.URL) error {
	hostname := parsed.Hostname()
	if hostname == "" {
		return errors.New("invalid web URL: must include a host")
	}
	if strings.HasPrefix(parsed.Host, "[") {
		addr, err := netip.ParseAddr(hostname)
		if err != nil || !addr.Is6() {
			return fmt.Errorf("invalid web URL: invalid IPv6 host %q", hostname)
		}
	} else if strings.ContainsAny(hostname, ":[]") {
		return fmt.Errorf("invalid web URL: invalid host %q", hostname)
	}
	if strings.HasSuffix(parsed.Host, ":") {
		return errors.New("invalid web URL: empty port")
	}
	if port := parsed.Port(); port != "" {
		portNum, err := strconv.Atoi(port)
		if err != nil || portNum < 1 || portNum > 65535 {
			return fmt.Errorf("invalid web URL: invalid port %q", port)
		}
	}
	return nil
}

// SetWebURL configures the base URL used for generated Tangled web links.
func (s *Service) SetWebURL(raw string) error {
	normalized, err := ValidateWebURL(raw)
	if err != nil {
		return err
	}
	s.webURL = normalized
	return nil
}

// WebURL returns the configured base URL for generated web links, defaulting
// to DefaultWebURL.
func (s *Service) WebURL() string {
	if s == nil || s.webURL == "" {
		return DefaultWebURL
	}
	return s.webURL
}

// RepoWebURL returns the web URL for a repository owned by handle.
func (s *Service) RepoWebURL(handle, name string) string {
	return s.WebURL() + "/" + url.PathEscape(handle) + "/" + url.PathEscape(name)
}

// BlobWebURL returns the hosted web URL for an uploaded blob owned by owner.
func (s *Service) BlobWebURL(owner, cid string) string {
	return s.WebURL() + "/blob/" + url.PathEscape(owner) + "/" + url.PathEscape(cid)
}
