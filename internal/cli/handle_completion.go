package cli

import (
	"context"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

const (
	handleCompletionTimeout = 2 * time.Second
	handleCompletionLimit   = 20
)

type handleSearcher interface {
	SearchActors(ctx context.Context, prefix string, limit int) (*app.ActorSearchResult, error)
}

func completeHandleArgAt(service *app.Service, index int) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	var searcher handleSearcher
	if service != nil {
		searcher = service
	}
	return completeHandleArgWith(searcher, index)
}

func completeHandleArgWith(searcher handleSearcher, index int) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) != index {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return completeHandles(cmd, searcher, toComplete)
	}
}

func completeHandleFlag(service *app.Service) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	var searcher handleSearcher
	if service != nil {
		searcher = service
	}
	return completeHandleFlagWith(searcher)
}

func completeHandleFlagWith(searcher handleSearcher) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return completeHandles(cmd, searcher, toComplete)
	}
}

func completeAssigneeFlagWith(searcher handleSearcher) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	searcher = nonNilHandleSearcher(searcher)
	return func(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return completeAssignees(cmd, searcher, toComplete)
	}
}

func nonNilHandleSearcher(searcher handleSearcher) handleSearcher {
	if s, ok := searcher.(*app.Service); ok && s == nil {
		return nil
	}
	return searcher
}

func completeAssignees(cmd *cobra.Command, searcher handleSearcher, toComplete string) ([]string, cobra.ShellCompDirective) {
	searcher = nonNilHandleSearcher(searcher)
	trimmed := strings.TrimSpace(toComplete)
	var completions []string
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(trimmed, "@") && (lower == "" || lower == "m" || lower == "me") {
		completions = append(completions, "me")
	}
	handles, directive := completeHandles(cmd, searcher, toComplete)
	completions = append(completions, handles...)
	return completions, directive
}

func completeHandles(cmd *cobra.Command, searcher handleSearcher, toComplete string) ([]string, cobra.ShellCompDirective) {
	if searcher == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	trimmed := strings.TrimSpace(toComplete)
	hasAt := strings.HasPrefix(trimmed, "@")
	prefix := strings.TrimPrefix(trimmed, "@")
	if prefix == "" || strings.HasPrefix(prefix, "did:") || strings.Contains(prefix, "/") {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	parentCtx := context.Background()
	if cmd != nil && cmd.Context() != nil {
		parentCtx = cmd.Context()
	}
	ctx, cancel := context.WithTimeout(parentCtx, handleCompletionTimeout)
	defer cancel()

	result, err := searcher.SearchActors(ctx, prefix, handleCompletionLimit)
	if err != nil || result == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	seen := make(map[string]bool, len(result.Actors))
	completions := make([]string, 0, len(result.Actors))
	for _, actor := range result.Actors {
		handle := sanitizeCompletionHandle(actor.Handle)
		if handle == "" || seen[handle] {
			continue
		}
		seen[handle] = true
		if hasAt {
			completions = append(completions, "@"+handle)
		} else {
			completions = append(completions, handle)
		}
	}
	return completions, cobra.ShellCompDirectiveNoFileComp
}

func sanitizeCompletionHandle(raw string) string {
	h, err := syntax.ParseHandle(strings.TrimSpace(raw))
	if err != nil || h.IsInvalidHandle() {
		return ""
	}
	return h.String()
}
