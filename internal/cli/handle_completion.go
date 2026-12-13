package cli

import (
	"context"
	"strings"
	"time"
	"unicode"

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
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ""
		}
	}
	return trimmed
}
