// Package tangled provides a client for the Bobbin appview XRPC API.
package tangled

import (
	"context"
	"log/slog"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
)

// Tangled is a client for the read-only bobbin XRPC API at api.tangled.org.
type Tangled struct {
	Client *atclient.APIClient
	Logger *slog.Logger

	// Optional overrides for AwaitRecord retry behavior (defaults apply when zero/nil).
	AwaitBudget       time.Duration
	AwaitInitialDelay time.Duration
	AwaitMaxDelay     time.Duration
	AwaitNow          func() time.Time
	AwaitSleep        func(context.Context, time.Duration) error
}
