package app

import (
	"context"
	"net/url"

	"github.com/alyraffauf/tg/atproto"
)

// ErrAuthFactorTokenRequired is returned when password login requires a
// two-factor authentication code.
var ErrAuthFactorTokenRequired = atproto.ErrAuthFactorTokenRequired

// LoginWithPassword authenticates an account with an app password. When
// useInsecureFileStore is true, the session is stored in plaintext instead of the keyring.
func (s *Service) LoginWithPassword(ctx context.Context, identifier, password string, useInsecureFileStore bool) error {
	return s.LoginWithPasswordWithFactor(ctx, identifier, password, "", useInsecureFileStore)
}

// LoginWithPasswordWithFactor authenticates an account with a password and an
// optional two-factor authentication code.
func (s *Service) LoginWithPasswordWithFactor(ctx context.Context, identifier, password, authFactorToken string, useInsecureFileStore bool) error {
	s.clearViewerTokenCache()
	err := s.auth.LoginWithPasswordWithFactor(ctx, identifier, password, authFactorToken, useInsecureFileStore)
	s.clearViewerTokenCache()
	return err
}

// StartLogin starts an OAuth login flow.
func (s *Service) StartLogin(ctx context.Context, identifier string, useInsecureFileStore bool) (string, error) {
	return s.auth.StartLogin(ctx, identifier, useInsecureFileStore)
}

// FinishLogin completes an OAuth login flow from callback query parameters.
func (s *Service) FinishLogin(ctx context.Context, query url.Values) error {
	s.clearViewerTokenCache()
	err := s.auth.FinishLogin(ctx, query)
	s.clearViewerTokenCache()
	return err
}

// CancelLogin discards a pending OAuth login flow.
func (s *Service) CancelLogin() {
	s.auth.CancelLogin()
}
