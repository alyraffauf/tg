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
			return output(cmd, info, func(result *app.SpindleInfoResult) {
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
	if info.Healthy {
		healthValue = fmt.Sprintf("ok (HTTP %d, %dms)", info.HealthStatus, info.HealthLatencyMs)
	} else if info.HealthError != "" {
		healthValue = "unhealthy (" + info.HealthError + ")"
	}
	fields := []detailField{
		{"Host", info.Host},
	}
	if info.DID != "" {
		fields = append(fields, detailField{"DID", info.DID})
	}
	if info.Version != "" {
		fields = append(fields, detailField{"Version", info.Version})
	}
	if len(info.Capabilities) > 0 {
		fields = append(fields, detailField{"Capabilities", strings.Join(info.Capabilities, ", ")})
	}
	if info.ContactEmail != "" {
		fields = append(fields, detailField{"Contact", info.ContactEmail})
	}
	if info.PrivacyPolicy != "" {
		fields = append(fields, detailField{"Privacy Policy", info.PrivacyPolicy})
	}
	if info.TermsOfService != "" {
		fields = append(fields, detailField{"Terms of Service", info.TermsOfService})
	}
	fields = append(fields, detailField{"Health", healthValue})
	renderDetail(writer, fields, "")
}
