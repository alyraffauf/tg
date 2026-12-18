package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

const (
	// MaxSecretKeyBytes matches Tangled's org.tangled.secret.* lexicon limit.
	MaxSecretKeyBytes = 50
	// MaxSecretValueBytes matches Tangled's org.tangled.secret.addSecret lexicon limit.
	MaxSecretValueBytes = 4096
)

// ValidateSecretKey checks that key matches Tangled spindle's environment
// variable identifier rules (1..50 bytes, ^[a-zA-Z_][a-zA-Z0-9_]*$).
func ValidateSecretKey(key string) error {
	if key == "" {
		return errors.New("secret key cannot be empty")
	}
	if len(key) > MaxSecretKeyBytes {
		return fmt.Errorf("secret key exceeds maximum length of %d bytes", MaxSecretKeyBytes)
	}
	for i := range len(key) {
		ch := key[i]
		isLetter := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isDigit := ch >= '0' && ch <= '9'
		if i == 0 {
			if !isLetter && ch != '_' {
				return fmt.Errorf("invalid secret key %q: must start with an ASCII letter or underscore and contain only ASCII letters, digits, and underscores", key)
			}
			continue
		}
		if !isLetter && !isDigit && ch != '_' {
			return fmt.Errorf("invalid secret key %q: must start with an ASCII letter or underscore and contain only ASCII letters, digits, and underscores", key)
		}
	}
	return nil
}

// ValidateSecretValue checks that value is non-empty valid UTF-8 within
// Tangled's secret value byte limit. Errors never echo the value.
func ValidateSecretValue(value string) error {
	if value == "" {
		return errors.New("secret value cannot be empty")
	}
	if !utf8.ValidString(value) {
		return errors.New("secret value must be valid UTF-8")
	}
	if len(value) > MaxSecretValueBytes {
		return fmt.Errorf("secret value exceeds maximum length of %d bytes", MaxSecretValueBytes)
	}
	return nil
}

// ListSecrets lists the CI pipeline secret metadata for a repository.
// Values are write-only on the spindle and are never returned.
func (s *Service) ListSecrets(ctx context.Context, target Target) (*SecretListResult, error) {
	client, repoDID, err := s.authenticatedSecretClient(ctx, target, "org.tangled.secret.listSecrets")
	if err != nil {
		return nil, err
	}
	output, err := client.ListSecrets(ctx, repoDID)
	if err != nil {
		return nil, err
	}
	if output == nil {
		return &SecretListResult{Items: []SecretItem{}}, nil
	}
	items := make([]SecretItem, 0, len(output.Secrets))
	for _, secret := range output.Secrets {
		items = append(items, SecretItem{
			Key:       secret.Key,
			CreatedAt: secret.CreatedAt,
			CreatedBy: s.resolveAuthor(ctx, secret.CreatedBy),
		})
	}
	return &SecretListResult{Items: items}, nil
}

// AddSecret adds a write-only CI pipeline secret to a repository's spindle.
func (s *Service) AddSecret(ctx context.Context, target Target, key, value string) (*SecretAddResult, error) {
	if err := ValidateSecretKey(key); err != nil {
		return nil, err
	}
	if err := ValidateSecretValue(value); err != nil {
		return nil, err
	}
	client, repoDID, err := s.authenticatedSecretClient(ctx, target, "org.tangled.secret.addSecret")
	if err != nil {
		return nil, err
	}
	if err := client.AddSecret(ctx, spindle.AddSecretInput{
		Repo:  repoDID,
		Key:   key,
		Value: value,
	}); err != nil {
		if apiErr, ok := errors.AsType[*atclient.APIError](err); ok && apiErr.Name == "SecretAlreadyExists" {
			return nil, fmt.Errorf("secret %q already exists; delete it and add it again to update: %w", key, err)
		}
		return nil, err
	}
	return &SecretAddResult{Key: key, Added: true}, nil
}

// DeleteSecret removes a CI pipeline secret from a repository's spindle.
func (s *Service) DeleteSecret(ctx context.Context, target Target, key string) (*SecretDeleteResult, error) {
	if err := ValidateSecretKey(key); err != nil {
		return nil, err
	}
	client, repoDID, err := s.authenticatedSecretClient(ctx, target, "org.tangled.secret.removeSecret")
	if err != nil {
		return nil, err
	}
	if err := client.RemoveSecret(ctx, spindle.RemoveSecretInput{
		Repo: repoDID,
		Key:  key,
	}); err != nil {
		return nil, err
	}
	return &SecretDeleteResult{Key: key, Deleted: true}, nil
}

// authenticatedSecretClient resolves the repository's authoritative Knot
// manifest so Bobbin cannot redirect secret requests to another spindle.
func (s *Service) authenticatedSecretClient(ctx context.Context, target Target, method string) (pipelineClient, string, error) {
	repo, err := s.resolveAuthoritativeSecretRepo(ctx, target)
	if err != nil {
		return nil, "", err
	}
	host, repoDID, err := s.pipelineRepoTarget(ctx, target, repo)
	if err != nil {
		return nil, "", err
	}
	pds, _, err := s.authenticatedPDS(ctx)
	if err != nil {
		return nil, "", err
	}
	token, err := s.secretSpindleTokenForRepo(ctx, repo, pds, host, repoDID, method)
	if err != nil {
		return nil, "", err
	}
	client, err := s.spindle.NewWithToken(host, token)
	if err != nil {
		return nil, "", fmt.Errorf("connect to pipeline spindle: %w", err)
	}
	return client, repoDID, nil
}

func (s *Service) resolveAuthoritativeSecretRepo(ctx context.Context, target Target) (*tangled.Repo, error) {
	if s.readVia == "knot" || target.RepoDID != "" {
		return s.resolveRepoDirectViaKnot(ctx, target)
	}
	repo, err := s.resolveVerifiedRepo(ctx, target)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	if repoDID == "" {
		return nil, fmt.Errorf("repository %q has no repository DID", target.String())
	}
	authRepo, err := s.resolveRepoDirectViaKnot(ctx, Target{RepoDID: repoDID})
	if err != nil {
		return nil, err
	}
	if authRepo.OwnerDID != repo.OwnerDID {
		return nil, errors.New("repository manifest owner does not match verified declaration")
	}
	return authRepo, nil
}

func (s *Service) secretSpindleTokenForRepo(ctx context.Context, repo *tangled.Repo, pds pdsClient, host, repoDID, method string) (string, error) {
	audience := stringValue(repo.Value.Spindle)
	if !strings.HasPrefix(audience, "did:") {
		var err error
		audience, err = spindle.ServiceDID(host)
		if err != nil {
			return "", err
		}
	}
	capabilities, err := s.knot.NewPublic(repo.Value.Knot).DescribeKnot(ctx)
	if err != nil {
		return "", err
	}
	if slices.Contains(capabilities.Capabilities, "knot-repo-token-mint") {
		token, authErr := pds.GetServiceAuth(ctx, repoDID, "org.tangled.repo.mintToken")
		if authErr != nil {
			return "", authErr
		}
		var out struct {
			Token string `json:"token"`
		}
		if mintErr := s.knot.New(repo.Value.Knot, token).Procedure(ctx, "org.tangled.repo.mintToken", map[string]any{"repo": repoDID, "aud": audience, "lxm": method, "exp": time.Now().Unix() + 55}, &out); mintErr != nil {
			return "", mintErr
		}
		if out.Token == "" {
			return "", errors.New("knot returned an empty repository token")
		}
		return out.Token, nil
	}
	if repo.IsPrivate() {
		return "", fmt.Errorf("knot %q does not support repository token minting required for private spindle access", repo.Value.Knot)
	}
	hasScope, isOAuth, err := s.sessions.OAuthSessionHasScope(ctx, "rpc:"+method+"?aud=*")
	if err != nil {
		return "", fmt.Errorf("check OAuth permission for %s: %w", method, err)
	}
	if isOAuth && !hasScope {
		return "", fmt.Errorf("your OAuth session does not authorize %s on knots without token minting; run \"tg auth login\" again", method)
	}
	return pds.GetServiceAuth(ctx, audience, method)
}
