package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newPipelineSpindleCommand(service *app.Service) *cobra.Command {
	var host string
	var publicOnly bool
	command := &cobra.Command{
		Use:   "spindle [handle/repo]",
		Short: "Inspect a repository's CI spindle and health",
		Long: `Describe a repository's configured CI spindle and probe its health endpoint.

Pass --host with a spindle hostname, URL, or DID to inspect a spindle directly
without resolving a repository. Without arguments or --host, tg uses the origin
remote in the current directory.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if host != "" && len(args) > 0 {
				return errors.New("cannot specify both --host and a repository argument")
			}
			var target *app.Target
			if host == "" {
				resolved, err := resolveTarget(cmd.Context(), args, service)
				if err != nil {
					return err
				}
				target = &resolved
			}
			info, err := service.SpindleInfo(cmd.Context(), target, host, app.SpindleInfoOptions{PublicOnly: publicOnly})
			if err != nil {
				return err
			}
			return outputPaged(cmd, info, func(result *app.SpindleInfoResult) {
				renderSpindleInfo(cmd.OutOrStdout(), result)
			})
		},
	}
	command.Flags().StringVar(&host, "host", "", "Spindle hostname, URL, or DID to inspect directly")
	command.Flags().BoolVar(&publicOnly, "public-only", false, "Restrict probes to public HTTPS endpoints (unless approved in TG_SPINDLE_ALLOW_PRIVATE)")
	_ = command.Flags().MarkHidden("public-only")
	return command
}

func renderSpindleInfo(writer io.Writer, info *app.SpindleInfoResult) {
	healthValue := "unhealthy"
	state := "unhealthy"
	var meta []string
	if info.Healthy {
		state = "healthy"
		healthValue = fmt.Sprintf("ok (HTTP %d, %dms)", info.HealthStatus, info.HealthLatencyMs)
		meta = append(meta, fmt.Sprintf("HTTP %d", info.HealthStatus), fmt.Sprintf("%dms", info.HealthLatencyMs))
	} else if info.HealthError != "" {
		healthValue = "unhealthy (" + info.HealthError + ")"
		meta = append(meta, sanitizeTerminalText(info.HealthError))
	}
	if info.Version != "" {
		meta = append(meta, "v"+strings.TrimPrefix(sanitizeTerminalText(info.Version), "v"))
	}

	plainFields := []detailField{
		{"Host", info.Host},
	}
	var fields []detailField
	if info.DID != "" {
		plainFields = append(plainFields, detailField{"DID", info.DID})
		fields = append(fields, detailField{"DID", sanitizeTerminalText(info.DID)})
	}
	if info.Version != "" {
		plainFields = append(plainFields, detailField{"Version", info.Version})
	}
	if len(info.Capabilities) > 0 {
		caps := strings.Join(info.Capabilities, ", ")
		plainFields = append(plainFields, detailField{"Capabilities", caps})
		fields = append(fields, detailField{"Capabilities", sanitizeTerminalText(caps)})
	}
	if info.ContactEmail != "" {
		plainFields = append(plainFields, detailField{"Contact", info.ContactEmail})
		fields = append(fields, detailField{"Contact", sanitizeTerminalText(info.ContactEmail)})
	}
	if info.PrivacyPolicy != "" {
		plainFields = append(plainFields, detailField{"Privacy Policy", info.PrivacyPolicy})
		fields = append(fields, detailField{"Privacy Policy", sanitizeTerminalText(info.PrivacyPolicy)})
	}
	if info.TermsOfService != "" {
		plainFields = append(plainFields, detailField{"Terms of Service", info.TermsOfService})
		fields = append(fields, detailField{"Terms of Service", sanitizeTerminalText(info.TermsOfService)})
	}
	plainFields = append(plainFields, detailField{"Health", healthValue})

	renderDetailDocument(writer, detailDocument{
		title:       sanitizeTerminalText(info.Host),
		state:       state,
		meta:        meta,
		fields:      fields,
		plainFields: plainFields,
	})
}
