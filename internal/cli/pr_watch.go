package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type pullWatchService interface {
	TargetFromCWD(context.Context) (app.Target, error)
	WatchPullBatch(context.Context, app.PullWatchInput) (*app.PullWatchResult, error)
}

func newPRWatchCommand(service pullWatchService) *cobra.Command {
	var repository, cursor string
	var interval, timeout time.Duration
	var batch bool
	var maxEvents, maxBytes int
	command := &cobra.Command{
		Use: "watch <record-key|url|at-uri>", Short: "Watch pull request activity",
		Long: `Watch pull request records, discussion, patch rounds, and Spindle workflow changes.

Accepts a record key, Tangled web URL, or at:// URI.

JSON output is one event per line. Each event includes a continuation cursor.
Use --batch for one bounded JSON result containing events and a cursor, suitable
for MCP callers. Resume with --cursor on the same host and state directory.

The initial snapshot discovers current items. For public repositories, subsequent
ticket, patch round, comment, reaction, and attestation events stream live over
Jetstream (configured via --jetstream / TG_JETSTREAM, empty to disable), while
Spindle CI status polls on --interval. Private repositories and Jetstream outages
fall back automatically to Bobbin and Knot polling (note that polling cannot
discover new reactions or attestations during a Jetstream outage; those rely on
stream replay after recovery). Logs are available separately through pipeline
logs. Collection runs only while this command runs.

Sessions expire after seven days and retain at most 16 MiB each, with 32 sessions
per state directory. Errors and source coverage appear in structured output.
An oversized event leaves the cursor unchanged; increase --max-bytes to retry.

Without --repo or a repository-qualified reference, tg uses the origin remote in the current directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, rkey, err := resolveTicketFlag(cmd.Context(), repository, args[0], app.TicketKindPull, service)
			if err != nil {
				return err
			}
			input := app.PullWatchInput{Target: target, Rkey: rkey, Cursor: cursor, Timeout: timeout, Interval: interval, MaxEvents: maxEvents, MaxBytes: maxBytes}
			if batch {
				return runPRWatchBatch(cmd, service, input)
			}
			return runPRWatchStream(cmd, service, input)
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	command.Flags().StringVar(&cursor, "cursor", "", "Resume a retained watch session")
	command.Flags().BoolVar(&batch, "batch", false, "Return one bounded result instead of streaming")
	command.Flags().DurationVar(&interval, "interval", 5*time.Second, "Minimum time between observations")
	command.Flags().DurationVar(&timeout, "timeout", 20*time.Second, "Maximum collection time per batch (up to 1m)")
	command.Flags().IntVar(&maxEvents, "max-events", 100, "Maximum events per batch (up to 10000)")
	command.Flags().IntVar(&maxBytes, "max-bytes", 1<<20, "Maximum encoded event bytes per batch (up to 16777216)")
	return command
}

func runPRWatchBatch(cmd *cobra.Command, service pullWatchService, input app.PullWatchInput) error {
	result, err := service.WatchPullBatch(cmd.Context(), input)
	if err != nil {
		return err
	}
	return output(cmd, result, func(result *app.PullWatchResult) {
		for _, event := range result.Events {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s\n", event.ObservedAt, event.Type, event.Source)
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Cursor: %s\n", result.Cursor)
	})
}

func runPRWatchStream(cmd *cobra.Command, service pullWatchService, input app.PullWatchInput) error {
	mode, err := resolveOutputMode(cmd)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(cmd.OutOrStdout())
	for {
		result, err := service.WatchPullBatch(cmd.Context(), input)
		if err != nil {
			return err
		}
		if err = writePRWatchEvents(cmd, encoder, result.Events, mode); err != nil {
			return err
		}
		if err = checkPRWatchErrors(result); err != nil {
			return err
		}
		input.Cursor = result.Cursor
	}
}

func writePRWatchEvents(cmd *cobra.Command, encoder *json.Encoder, events []app.PullWatchEvent, mode resolvedOutputMode) error {
	for _, event := range events {
		var err error
		switch mode.kind {
		case outputJSON:
			err = encoder.Encode(event)
		case outputMarkdown:
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "- %s **%s** (%s) %s\n", markdownCode(event.ObservedAt), event.Type, markdownCode(event.Source), markdownCode(string(event.Data)))
		case outputTemplate:
			if mode.inline {
				err = renderDynamicInlineTemplate(cmd, mode, event, templateMeta{})
			} else {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s %s\n", event.ObservedAt, event.Type, event.Source, event.Data)
			}
		case outputHuman:
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s %s\n", event.ObservedAt, event.Type, event.Source, event.Data)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func checkPRWatchErrors(result *app.PullWatchResult) error {
	for _, failure := range result.Errors {
		if failure.Code == "event_too_large" {
			return fmt.Errorf("event_too_large: %s (%s); resume with --cursor %s", failure.Message, failure.EventID, result.Cursor)
		}
	}
	return nil
}
