package spindle

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

var errSecretRedirectBlocked = errors.New("redirects are not allowed for secret requests")

// Secret is metadata for one repository CI secret returned by org.tangled.secret.listSecrets.
// Secret values are write-only and are never returned by the spindle.
type Secret struct {
	Key       string `json:"key"`
	CreatedAt string `json:"createdAt"`
	CreatedBy string `json:"createdBy"`
}

// ListSecretsOutput is returned by org.tangled.secret.listSecrets.
type ListSecretsOutput struct {
	Secrets []Secret `json:"secrets"`
}

// AddSecretInput is the request body for org.tangled.secret.addSecret.
type AddSecretInput struct {
	Repo  string `json:"repo"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

// RemoveSecretInput is the request body for org.tangled.secret.removeSecret.
type RemoveSecretInput struct {
	Repo string `json:"repo"`
	Key  string `json:"key"`
}

func (c *Client) secretAPIClient() (*atclient.APIClient, error) {
	parsed, err := url.Parse(c.Host)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("invalid spindle host %q", c.Host)
	}
	if parsed.Scheme != "https" {
		return nil, fmt.Errorf("refusing to access CI secrets over non-HTTPS spindle URL %q", c.Host)
	}
	var httpClient http.Client
	if c.Client != nil {
		httpClient = *c.Client
	}
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errSecretRedirectBlocked
	}
	clone := *c.APIClient
	clone.Client = &httpClient
	return &clone, nil
}

// ListSecrets lists the CI secret metadata configured for repoDID.
func (c *Client) ListSecrets(ctx context.Context, repoDID string) (*ListSecretsOutput, error) {
	apiClient, err := c.secretAPIClient()
	if err != nil {
		return nil, err
	}
	var output ListSecretsOutput
	if err := apiClient.Get(ctx, nsidListSecrets, map[string]any{"repo": repoDID}, &output); err != nil {
		if errors.Is(err, errSecretRedirectBlocked) {
			return nil, fmt.Errorf("list secrets for %q: %w", repoDID, errSecretRedirectBlocked)
		}
		return nil, fmt.Errorf("list secrets for %q: %w", repoDID, err)
	}
	return &output, nil
}

// AddSecret stores a write-only CI secret on the spindle.
func (c *Client) AddSecret(ctx context.Context, input AddSecretInput) error {
	apiClient, err := c.secretAPIClient()
	if err != nil {
		return err
	}
	if err := apiClient.Post(ctx, nsidAddSecret, input, nil); err != nil {
		return sanitizeSecretAddError(input.Key, input.Value, err)
	}
	return nil
}

func allowedSecretAddErrorName(name string) string {
	switch name {
	case "InvalidRequest",
		"RepoNotFound",
		"SecretAlreadyExists",
		"AccessControl",
		"AuthorityUnavailable",
		"Auth",
		"MissingActorDid",
		"OwnerPaused",
		"ExpiredToken",
		"InvalidToken":
		return name
	default:
		return ""
	}
}

func sanitizeSecretAddError(key, value string, err error) error {
	if errors.Is(err, errSecretRedirectBlocked) {
		return fmt.Errorf("add secret %q: %w", key, errSecretRedirectBlocked)
	}
	if apiErr, ok := errors.AsType[*atclient.APIError](err); ok {
		// Allowlist known Spindle error codes and drop all untrusted server
		// error/message text so a server cannot echo the submitted secret value.
		sanitized := &atclient.APIError{
			StatusCode: apiErr.StatusCode,
			Name:       allowedSecretAddErrorName(apiErr.Name),
		}
		return fmt.Errorf("add secret %q: %w", key, sanitized)
	}
	if value != "" && strings.Contains(err.Error(), value) {
		return fmt.Errorf("add secret %q: %s", key, strings.ReplaceAll(err.Error(), value, "[REDACTED]"))
	}
	return fmt.Errorf("add secret %q: %w", key, err)
}

// RemoveSecret deletes a CI secret from the spindle.
func (c *Client) RemoveSecret(ctx context.Context, input RemoveSecretInput) error {
	apiClient, err := c.secretAPIClient()
	if err != nil {
		return err
	}
	if err := apiClient.Post(ctx, nsidRemoveSecret, input, nil); err != nil {
		if errors.Is(err, errSecretRedirectBlocked) {
			return fmt.Errorf("remove secret %q: %w", input.Key, errSecretRedirectBlocked)
		}
		return fmt.Errorf("remove secret %q: %w", input.Key, err)
	}
	return nil
}
