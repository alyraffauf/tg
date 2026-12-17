package app

import (
	"context"
	"fmt"

	"github.com/alyraffauf/tg/internal/gitutil"
)

// SwitchAccount selects the active account by handle or DID.
func (s *Service) SwitchAccount(ctx context.Context, selector string) (*AuthAccountResult, error) {
	s.clearViewerTokenCache()
	account, err := s.auth.SelectAccount(selector)
	s.clearViewerTokenCache()
	if err != nil {
		return nil, fmt.Errorf("select account %q: %w", selector, err)
	}
	resolved := s.resolveAuthor(ctx, account.DID)
	result := &AuthAccountResult{
		Active: true, DID: account.DID, Handle: resolved.Handle, Method: account.Method,
	}
	if pinned := s.checkoutPinnedAccount(ctx); pinned != "" && !matchesPinnedAccount(pinned, account.DID, account.Handle, resolved.Handle) {
		result.Warnings = append(result.Warnings, fmt.Sprintf("this checkout pins %s in .git/config (%s); run \"tg auth setup-git --account %s\" to update it", pinned, gitutil.PinnedAccountConfigKey, resolved.Handle))
	}
	return result, nil
}
