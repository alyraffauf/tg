package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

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

	command := &cobra.Command{
		Use:   "stream",
		Short: "Stream live Tangled events from Jetstream",
		Long:  "Subscribe to Tangled's Jetstream firehose with optional repository, actor, ticket, collection, and cursor filters. Defaults to org.tangled.* when no DID or collection filter is provided. Without --issue/--pr, --repo and --actor combine as a union of DIDs; with --issue or --pr, --actor restricts matches within that ticket scope.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if issueRKey != "" && pullRKey != "" {
				return errors.New("--issue and --pr cannot be used together")
			}
			ticketRKey := issueRKey
			if pullRKey != "" {
				ticketRKey = pullRKey
			}
			var target *app.Target
			if repoFlag != "" || ticketRKey != "" {
				resolved, err := resolveTargetFlag(cmd.Context(), repoFlag, service)
				if err != nil {
					return err
				}
				target = &resolved
			}

			jsonOut, _ := cmd.Flags().GetBool("json")
			mdOut, _ := cmd.Flags().GetBool("markdown")
			out := cmd.OutOrStdout()
			encoder := json.NewEncoder(out)

			return service.StreamEvents(cmd.Context(), app.StreamOptions{
				Target:      target,
				Actors:      actors,
				Collections: collections,
				TicketRKey:  ticketRKey,
				Since:       since,
				Limit:       limit,
			}, func(event app.StreamEvent) error {
				switch {
				case jsonOut:
					return encoder.Encode(event)
				case mdOut:
					return renderStreamEventMarkdown(out, event)
				default:
					return renderStreamEvent(out, event)
				}
			})
		},
	}

	command.Flags().StringVarP(&repoFlag, "repo", "R", "", "Filter events for a repository (handle/repo or did:plc:...)")
	command.Flags().StringArrayVar(&actors, "actor", nil, "Filter events by account handle or DID (repeatable)")
	_ = command.RegisterFlagCompletionFunc("actor", completeHandleFlag(service))
	command.Flags().StringArrayVar(&collections, "collection", nil, "Filter by NSID or prefix.* collection pattern (repeatable)")
	command.Flags().StringVar(&issueRKey, "issue", "", "Scope stream to activity on a single issue rkey")
	command.Flags().StringVar(&pullRKey, "pr", "", "Scope stream to activity on a single pull request rkey")
	command.Flags().StringVar(&since, "since", "", "Replay from RFC3339 timestamp or Unix microsecond cursor")
	command.Flags().IntVar(&limit, "limit", 0, "Stop after emitting this many events (0 for unlimited)")
	return command
}

func renderStreamEvent(writer io.Writer, event app.StreamEvent) error {
	caps := detectTerminalCaps(writer)
	if caps.interactive {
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
			body += "  " + theme.subtle.Render(shortCommit(sanitizeTerminalText(event.CID)))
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
