package app

import (
	"context"
	"net/url"

	"github.com/alyraffauf/tg/atproto"
)

// ErrAuthFactorTokenRequired is returned when password login requires a
// two-factor authentication code.
var ErrAuthFactorTokenRequired = atproto.ErrAuthFactorTokenRequired

// LoginOptions configures how a login session is stored and activated.
type LoginOptions struct {
	UseInsecureFileStore bool
	NoSwitch             bool
}

func (o LoginOptions) atproto() atproto.LoginOptions {
	return atproto.LoginOptions{
		UseInsecureFileStore: o.UseInsecureFileStore,
		NoSwitch:             o.NoSwitch,
	}
}

// LoginWithPasswordWithFactor authenticates an account with a password and an
// optional two-factor authentication code, returning the logged-in DID.
func (s *Service) LoginWithPasswordWithFactor(ctx context.Context, identifier, password, authFactorToken string, opts LoginOptions) (string, error) {
	s.clearViewerTokenCache()
	did, err := s.auth.LoginWithPasswordWithOptions(ctx, identifier, password, authFactorToken, opts.atproto())
	s.clearViewerTokenCache()
	if err != nil {
		return "", err
	}
	return did.String(), nil
}

// StartLogin starts an OAuth login flow.
func (s *Service) StartLogin(ctx context.Context, identifier string, opts LoginOptions) (string, error) {
	return s.auth.StartLoginWithOptions(ctx, identifier, opts.atproto())
}

// FinishLogin completes an OAuth login flow from callback query parameters and
// returns the logged-in DID.
func (s *Service) FinishLogin(ctx context.Context, query url.Values) (string, error) {
	s.clearViewerTokenCache()
	did, err := s.auth.FinishLoginWithDID(ctx, query)
	s.clearViewerTokenCache()
	if err != nil {
		return "", err
	}
	return did.String(), nil
}

// VerifyLogin confirms that the stored session for did can be loaded from the
// target store without changing the active account.
func (s *Service) VerifyLogin(ctx context.Context, did string, useInsecureFileStore bool) (string, error) {
	verified, err := s.auth.VerifyLogin(ctx, did, useInsecureFileStore)
	if err != nil {
		return "", err
	}
	return verified.String(), nil
}

// CancelLogin discards a pending OAuth login flow.
func (s *Service) CancelLogin() {
	s.auth.CancelLogin()
}
