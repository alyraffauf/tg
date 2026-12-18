package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newStreamCommand(service *app.Service) *cobra.Command {
	var repoFlag string
	var actors []string
	var collections []string
	var issueRKey string
	var pullRKey string
	var since string
	var limit int
	var timeout time.Duration
	var noReconnect bool
	var pretty bool

	command := &cobra.Command{
		Use:   "stream",
		Short: "Stream live Tangled events from Jetstream",
		Long:  "Subscribe to Tangled's Jetstream firehose with optional repository, actor, ticket, collection, cursor, timeout, and reconnect controls. Defaults to org.tangled.* when no DID or collection filter is provided. Without --issue/--pr, --repo and --actor combine as a union of DIDs; with --issue or --pr, --actor restricts matches within that ticket scope.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, ticketRKey, detectTarget, err := resolveStreamTicketTarget(cmd.Context(), service, repoFlag, issueRKey, pullRKey)
			if err != nil {
				return err
			}
			if err = validateStreamFlags(cmd, pretty, timeout); err != nil {
				return err
			}
			mode, err := resolveStreamOutputMode(cmd, pretty)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			encoder := json.NewEncoder(out)

			return service.StreamEvents(cmd.Context(), app.StreamOptions{
				Target:       target,
				DetectTarget: detectTarget,
				Actors:       actors,
				Collections:  collections,
				TicketRKey:   ticketRKey,
				Since:        since,
				Limit:        limit,
				Timeout:      timeout,
				NoReconnect:  noReconnect,
			}, func(event app.StreamEvent) error {
				return writeStreamEvent(cmd, out, encoder, event, mode, pretty)
			})
		},
	}

	command.Flags().StringVarP(&repoFlag, "repo", "R", "", "Filter events for a repository (handle/repo or did:plc:...)")
	command.Flags().StringArrayVar(&actors, "actor", nil, "Filter events by account handle or DID (repeatable)")
	_ = command.RegisterFlagCompletionFunc("actor", completeHandleFlag(service))
	command.Flags().StringArrayVar(&collections, "collection", nil, "Filter by shorthand (refs, ticket, comment, reaction, artifact, patch), NSID, or prefix.* (repeatable or comma-separated)")
	_ = command.RegisterFlagCompletionFunc("collection", func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return completeStreamCollections(toComplete), cobra.ShellCompDirectiveNoSpace | cobra.ShellCompDirectiveNoFileComp
	})
	command.Flags().StringVar(&issueRKey, "issue", "", "Scope stream to activity on a single issue (record key, Tangled URL, or at:// URI)")
	command.Flags().StringVar(&pullRKey, "pr", "", "Scope stream to activity on a single pull request (record key, Tangled URL, or at:// URI)")
	command.Flags().StringVar(&since, "since", "", "Replay from RFC3339 timestamp or Unix microsecond cursor")
	command.Flags().IntVar(&limit, "limit", 0, "Stop after emitting this many events (0 for unlimited)")
	command.Flags().DurationVar(&timeout, "timeout", 0, "Stop and exit with status 8 if the stream does not finish within this duration (e.g. 30s, 2m)")
	command.Flags().BoolVar(&noReconnect, "no-reconnect", false, "Exit when the connection closes instead of reconnecting")
	command.Flags().BoolVar(&pretty, "pretty", false, "Pretty-print each event as indented JSON (implies --json)")
	return command
}

func resolveStreamTicketTarget(ctx context.Context, service *app.Service, repoFlag, issueRKey, pullRKey string) (*app.Target, string, bool, error) {
	if issueRKey != "" && pullRKey != "" {
		return nil, "", false, errors.New("--issue and --pr cannot be used together")
	}
	if issueRKey != "" {
		target, rkey, err := service.ResolveOptionalTicketRef(ctx, repoFlag, issueRKey, app.TicketKindIssue)
		if err != nil {
			return nil, "", false, err
		}
		return target, rkey, target == nil, nil
	}
	if pullRKey != "" {
		target, rkey, err := service.ResolveOptionalTicketRef(ctx, repoFlag, pullRKey, app.TicketKindPull)
		if err != nil {
			return nil, "", false, err
		}
		return target, rkey, target == nil, nil
	}
	if repoFlag != "" {
		parsed, err := app.ParseTarget(repoFlag)
		if err != nil {
			return nil, "", false, err
		}
		return &parsed, "", false, nil
	}
	return nil, "", false, nil
}

func validateStreamFlags(cmd *cobra.Command, pretty bool, timeout time.Duration) error {
	mdOut, _ := cmd.Flags().GetBool("markdown")
	if pretty && mdOut {
		return errors.New("--pretty and --markdown cannot be used together")
	}
	if pretty && cmd.Flags().Changed("template") {
		return errors.New("--pretty and --template cannot be used together")
	}
	if cmd.Flags().Changed("timeout") && timeout <= 0 {
		return errors.New("stream --timeout must be greater than zero")
	}
	return nil
}

func resolveStreamOutputMode(cmd *cobra.Command, pretty bool) (resolvedOutputMode, error) {
	if pretty {
		return resolvedOutputMode{kind: outputJSON, choice: "json"}, nil
	}
	return resolveOutputMode(cmd)
}

func writeStreamEvent(cmd *cobra.Command, out io.Writer, encoder *json.Encoder, event app.StreamEvent, mode resolvedOutputMode, pretty bool) error {
	if pretty {
		return renderJSON(out, event)
	}
	switch mode.kind {
	case outputJSON:
		return encoder.Encode(event)
	case outputMarkdown:
		return renderStreamEventMarkdown(out, event)
	case outputTemplate:
		if mode.inline {
			return renderDynamicInlineTemplate(cmd, mode, event, templateMeta{})
		}
		return renderStreamEvent(out, event)
	case outputHuman:
		return renderStreamEvent(out, event)
	}
	return nil
}

func completeStreamCollections(toComplete string) []string {
	prefix := ""
	current := toComplete
	used := map[string]bool{}
	if idx := strings.LastIndex(toComplete, ","); idx >= 0 {
		prefix = toComplete[:idx+1]
		current = toComplete[idx+1:]
		for part := range strings.SplitSeq(toComplete[:idx], ",") {
			if name := strings.ToLower(strings.TrimSpace(part)); name != "" {
				used[name] = true
			}
		}
	}
	currentLower := strings.ToLower(strings.TrimSpace(current))
	shorthands := app.StreamCollectionShorthands()
	candidates := make([]string, 0, len(shorthands))
	for _, item := range shorthands {
		if used[item.Name] || used[strings.ToLower(item.Collection)] {
			continue
		}
		if strings.HasPrefix(item.Name, currentLower) {
			candidates = append(candidates, prefix+item.Name+"\t"+item.Collection)
		}
	}
	return candidates
}

func renderStreamEvent(writer io.Writer, event app.StreamEvent) error {
	caps := detectTerminalCaps(writer)
	if caps.richLayout() {
		return renderInteractiveStreamEvent(writer, caps, event)
	}
	return renderPlainStreamEvent(writer, event)
}

func renderPlainStreamEvent(writer io.Writer, event app.StreamEvent) error {
	ts := terminalCommentText(localTimestamp(event.Time))
	if ts == "" {
		ts = "-"
	}
	switch event.Kind {
	case "commit":
		line := fmt.Sprintf("%s  commit/%s  %s", ts, terminalCommentText(event.Operation), terminalCommentText(event.URI))
		if event.CID != "" {
			line += "  " + terminalCommentText(event.CID)
		}
		_, err := fmt.Fprintln(writer, line)
		return err
	case "identity":
		_, err := fmt.Fprintf(writer, "%s  identity  %s  handle=%s\n", ts, terminalCommentText(event.DID), terminalCommentText(event.Handle))
		return err
	case "account":
		active := false
		if event.Active != nil {
			active = *event.Active
		}
		line := fmt.Sprintf("%s  account  %s  active=%t", ts, terminalCommentText(event.DID), active)
		if event.Status != "" {
			line += "  status=" + terminalCommentText(event.Status)
		}
		_, err := fmt.Fprintln(writer, line)
		return err
	default:
		_, err := fmt.Fprintf(writer, "%s  %s  %s\n", ts, terminalCommentText(event.Kind), terminalCommentText(event.DID))
		return err
	}
}

func renderInteractiveStreamEvent(writer io.Writer, caps terminalCaps, event app.StreamEvent) error {
	theme := newTheme(caps)
	ts := sanitizeTerminalText(localTimestamp(event.Time))
	if ts == "" {
		ts = "—"
	}
	tsRendered := theme.muted.Render(ts)

	var body string
	switch event.Kind {
	case "commit":
		op := sanitizeTerminalText(event.Operation)
		badge := renderStreamOpBadge(theme, op)
		body = badge + "  " + theme.identifier.Render(sanitizeTerminalText(event.URI))
		if event.CID != "" {
			body += "  " + theme.subtle.Render(sanitizeTerminalText(event.CID))
		}
	case "identity":
		badge := theme.renderPill("identity", theme.mergedColor)
		body = badge + "  " + theme.bold.Render(sanitizeTerminalText(event.Handle)) + "  " + theme.muted.Render(sanitizeTerminalText(event.DID))
	case "account":
		active := event.Active != nil && *event.Active
		badge := theme.renderPill("account", theme.draftColor)
		meta := fmt.Sprintf("active=%t", active)
		if event.Status != "" {
			meta += "  status=" + sanitizeTerminalText(event.Status)
		}
		body = badge + "  " + theme.identifier.Render(sanitizeTerminalText(event.DID)) + "  " + theme.muted.Render(meta)
	default:
		badge := theme.renderPill(sanitizeTerminalText(event.Kind), nil)
		body = badge + "  " + theme.identifier.Render(sanitizeTerminalText(event.DID))
	}
	return writeStyledWithCaps(writer, caps, tsRendered+"  "+body+"\n")
}

func renderStreamOpBadge(theme uiTheme, op string) string {
	symbol := "●"
	switch strings.ToLower(op) {
	case "create":
		symbol = "+"
	case "update":
		symbol = "~"
	case "delete":
		symbol = "-"
	}
	label := symbol + " " + op
	if !theme.caps.colorEnabled {
		return label
	}
	if c := theme.stateColor(op); c != nil {
		return lipgloss.NewStyle().Foreground(c).Bold(true).Render(label)
	}
	return theme.muted.Render(label)
}

func renderStreamEventMarkdown(writer io.Writer, event app.StreamEvent) error {
	var parts []string
	if event.Time != "" {
		parts = append(parts, escapeMarkdownInline(event.Time))
	}
	switch event.Kind {
	case "commit":
		parts = append(parts, markdownCode("commit/"+event.Operation), markdownCode(event.URI))
		if event.CID != "" {
			parts = append(parts, markdownCode(event.CID))
		}
	case "identity":
		parts = append(parts, markdownCode("identity"), markdownCode(event.DID))
		if event.Handle != "" {
			parts = append(parts, "handle="+escapeMarkdownInline(event.Handle))
		}
	case "account":
		active := false
		if event.Active != nil {
			active = *event.Active
		}
		parts = append(parts, markdownCode("account"), markdownCode(event.DID), fmt.Sprintf("active=%t", active))
		if event.Status != "" {
			parts = append(parts, "status="+escapeMarkdownInline(event.Status))
		}
	default:
		parts = append(parts, markdownCode(event.Kind), markdownCode(event.DID))
	}
	_, err := fmt.Fprintf(writer, "- %s\n", strings.Join(parts, " "))
	return err
}
