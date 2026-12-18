// Package cli builds and runs the tg command tree.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/cobra/doc"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/commands"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

var defaultLoggerMu sync.Mutex

type rootDefaults struct {
	knot            string
	sshPort         string
	protocol        string
	explicitAccount string
	accountExplicit bool
	quiet           bool
	logger          *slog.Logger
	templates       termui.TemplateConfig
	resolved        *termui.ResolvedConfig
}

func NewRoot(service *app.Service) *cobra.Command {
	return newRoot(service, "", "22", "ssh")
}

func newRoot(service *app.Service, defaultKnot, defaultSSHPort, defaultProtocol string) *cobra.Command {
	return newRootWithDefaults(service, rootDefaults{
		knot:      defaultKnot,
		sshPort:   defaultSSHPort,
		protocol:  defaultProtocol,
		templates: termui.TemplateConfig{Default: "default"},
	})
}

func newRootWithDefaults(service *app.Service, defaults rootDefaults) *cobra.Command {
	if service == nil {
		service = new(app.Service)
	}
	rt := termui.TemplateRuntime{Config: defaults.templates, WebURL: service.WebURL()}
	rootCmd := &cobra.Command{
		Use:           "tg",
		Short:         "Use Tangled from the command line",
		Version:       termui.Version,
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			runtimeForCmd := rt
			if cmd.Flags().Changed("web-url") {
				rawWebURL, _ := cmd.Flags().GetString("web-url")
				validated, err := backend.ValidateWebURL(rawWebURL)
				if err != nil {
					return err
				}
				runtimeForCmd.WebURL = validated
			}
			cmd.SetContext(termui.WithTemplateRuntime(cmd.Context(), runtimeForCmd))
			if defaults.logger != nil {
				jsonOutput, _ := cmd.Flags().GetBool("json")
				markdownOutput, _ := cmd.Flags().GetBool("markdown")
				defaults.logger.DebugContext(cmd.Context(), "running command",
					"command", cmd.CommandPath(),
					"quiet", termui.IsQuiet(cmd),
					"json", jsonOutput,
					"markdown", markdownOutput,
				)
			}
			return termui.ValidateExplicitTemplateSyntax(cmd)
		},
	}
	termui.ConfigureRootWithDefaults(rootCmd, defaults.quiet)
	_ = rootCmd.RegisterFlagCompletionFunc("act-as", termui.CompleteHandleFlag(service))
	_ = rootCmd.RegisterFlagCompletionFunc("color", termui.CompleteStaticValues("auto", "always", "never"))
	_ = rootCmd.RegisterFlagCompletionFunc("hyperlinks", termui.CompleteStaticValues("auto", "always", "never"))
	_ = rootCmd.RegisterFlagCompletionFunc("graphics", termui.CompleteStaticValues("auto", "kitty", "none"))
	_ = rootCmd.RegisterFlagCompletionFunc("template", func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		ctx := termui.WithTemplateRuntime(context.Background(), rt)
		dummy := &cobra.Command{}
		dummy.SetContext(ctx)
		return termui.CompleteTemplateFlag(dummy, nil, toComplete)
	})
	_ = rootCmd.RegisterFlagCompletionFunc("interactive", termui.CompleteStaticValues("auto", "always", "never"))

	rootCmd.AddCommand(
		commands.NewAuthCommand(service, defaults.explicitAccount, defaults.accountExplicit),
		commands.NewIssueCommand(service),
		commands.NewPRCommand(service),
		commands.NewReactionCommand(service),
		commands.NewRepoCommand(service, defaults.knot, defaults.sshPort, defaults.protocol),
		commands.NewLabelCommand(service),
		commands.NewPipelineCommand(service),
		commands.NewSecretCommand(service),
		commands.NewArtifactCommand(service),
		commands.NewSSHKeyCommand(service),
		commands.NewStringCommand(service),
		commands.NewCommentCommand(service),
		termui.NewConfigCommand(service, defaults.resolved),
		commands.NewActorCommand(service),
		commands.NewKnotCommand(service),
		commands.NewIdentityCommand(service),
		commands.NewRecordCommand(service),
		commands.NewStreamCommand(service),
		commands.NewAPICommand(service),
		commands.NewBrowseCommand(service),
		commands.NewSkillCommand(service),
		termui.NewCompletionCommand(service),
		newManCommand(service),
	)
	return rootCmd
}

func Execute() error {
	return ExecuteWith(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
}

// ExecuteWith runs the CLI with explicit arguments and I/O streams.
func ExecuteWith(arguments []string, input io.Reader, output, errorOutput io.Writer) error {
	flags, err := parseFlagSettings(arguments)
	if err != nil {
		termui.RenderError(errorOutput, err)
		return err
	}
	prevTerminalConfig := termui.GetTerminalConfig()
	defer termui.SetTerminalConfig(prevTerminalConfig)
	applyEarlyColorFlag(flags, prevTerminalConfig)
	root, cleanup, err := buildRootForFlags(flags, output, errorOutput)
	if err != nil {
		termui.RenderError(errorOutput, err)
		return err
	}
	defer cleanup()
	root.SetArgs(arguments)
	root.SetIn(input)
	root.SetOut(output)
	root.SetErr(errorOutput)
	err = root.Execute()
	// A not-authenticated error from any service method is surfaced as the
	// familiar login hint, so individual commands don't each have to.
	if errors.Is(err, backend.ErrNotAuthenticated) {
		err = errors.New("not logged in; run \"tg auth login\" first")
	}
	if err != nil && !errors.Is(err, commands.ErrPipelineFailed) {
		termui.RenderError(errorOutput, err)
	}
	return err
}

func applyEarlyColorFlag(flags termui.FlagSettings, base termui.TerminalConfig) {
	if !flags.ColorSet {
		return
	}
	if parsed, err := termui.ParseColorMode(flags.Color); err == nil {
		base.Color = parsed
		termui.SetTerminalConfig(base)
	}
}

func buildRootForFlags(flags termui.FlagSettings, output, errorOutput io.Writer) (*cobra.Command, func(), error) {
	noop := func() {}
	if flags.SkipConfigLoad {
		pathResult, pathErr := termui.InspectConfigPath(flags)
		templates := termui.TemplateConfig{Default: "default"}
		if flags.TemplateSet {
			templates.Default = flags.Template
		}
		return newRootWithDefaults(&app.Service{}, rootDefaults{
			sshPort:   "22",
			protocol:  "ssh",
			quiet:     flags.Quiet,
			templates: templates,
			resolved: &termui.ResolvedConfig{
				Settings: termui.Settings{Templates: templates},
				Path:     pathResult,
				PathErr:  pathErr,
			},
		}), noop, nil
	}
	resolvedCfg, err := termui.LoadResolvedConfig(flags)
	if err != nil {
		return nil, noop, err
	}
	cfg := resolvedCfg.Settings
	termui.SetTerminalConfig(cfg.UI)
	loggers, err := backend.ConfigureLogging(errorOutput, backend.LogConfig{
		Verbosity: cfg.Verbose,
		Debug:     cfg.Debug,
		Filter:    cfg.Log,
	})
	if err != nil {
		return nil, noop, err
	}
	defaultLoggerMu.Lock()
	prevDefault := slog.Default()
	slog.SetDefault(loggers.Default)
	cleanup := func() {
		slog.SetDefault(prevDefault)
		defaultLoggerMu.Unlock()
	}

	loggers.CLI.Debug("configured cli",
		"appview", cfg.Appview,
		"via", cfg.Via,
		"read_auth", cfg.ReadAuth,
		"quiet", cfg.Quiet,
		"verbose", cfg.Verbose,
		"debug", cfg.Debug,
	)
	progressOutput := output
	if flags.StructuredOutput || (cfg.Templates.Default != "" && cfg.Templates.Default != "default") {
		progressOutput = errorOutput
	}
	service := app.NewWithOptions(cfg.Appview, backend.Options{
		Stdout:         progressOutput,
		Stderr:         errorOutput,
		RequestTimeout: cfg.RequestTimeout,
		Loggers:        loggers,
		Quiet:          cfg.Quiet,
	})
	if err = configureService(service, &resolvedCfg); err != nil {
		cleanup()
		return nil, noop, err
	}
	root := newRootWithDefaults(service, rootDefaults{
		knot:            cfg.Knot,
		sshPort:         cfg.SSHPort,
		protocol:        cfg.Protocol,
		explicitAccount: cfg.Account,
		accountExplicit: cfg.AccountExplicit,
		quiet:           cfg.Quiet,
		logger:          loggers.CLI,
		templates:       cfg.Templates,
		resolved:        &resolvedCfg,
	})
	root.SetContext(termui.WithUISettings(context.Background(), cfg.UISettings))
	return root, cleanup, nil
}

func configureService(service *app.Service, resolvedCfg *termui.ResolvedConfig) error {
	cfg := resolvedCfg.Settings
	if cfg.AccountExplicit {
		service.SetAccount(cfg.Account)
	} else if pinned := service.ApplyPinnedAccount(context.Background()); pinned != "" {
		resolvedCfg.ApplyPinnedAccount(pinned)
	} else if cfg.Account != "" {
		service.SetAccount(cfg.Account)
	}
	service.SetActAs(cfg.ActAs)
	if err := service.SetReadAuth(cfg.ReadAuth); err != nil {
		return err
	}
	if err := service.SetFosterKnot(cfg.FosterKnot); err != nil {
		return err
	}
	if err := service.SetJetstream(cfg.Jetstream); err != nil {
		return err
	}
	if err := service.SetReadVia(cfg.Via); err != nil {
		return err
	}
	if err := service.SetWebURL(cfg.WebURL); err != nil {
		return err
	}
	return service.SetWritePolicy(cfg.Write)
}

func parseFlagSettings(arguments []string) (termui.FlagSettings, error) {
	root := NewRoot(nil)
	root.InitDefaultVersionFlag()
	root.InitDefaultHelpCmd()
	// Cobra registers its completion request command only during Execute.
	// Recognize it here without parsing the word currently being completed.
	completion := &cobra.Command{Use: cobra.ShellCompRequestCmd, Aliases: []string{cobra.ShellCompNoDescRequestCmd}, DisableFlagParsing: true}
	root.AddCommand(completion)
	command, args, err := root.Find(arguments)
	if err != nil {
		return termui.FlagSettings{}, err
	}
	completing := command == completion
	if completing {
		root.RemoveCommand(completion)
		if len(args) == 0 {
			return termui.FlagSettings{}, nil
		}
		command, args, err = root.Find(args[:len(args)-1])
		if err != nil {
			//nolint:nilerr // shell completion falls back to default flag settings for unrecognized partial commands
			return termui.FlagSettings{}, nil
		}
		command.FParseErrWhitelist.UnknownFlags = true
	}
	command.InitDefaultHelpFlag()
	if err := command.ParseFlags(args); err != nil && !completing {
		return termui.FlagSettings{}, err
	}
	parsed := termui.FlagSettingsFromFlagSet(root.PersistentFlags())
	if prettyOutput, _ := command.Flags().GetBool("pretty"); prettyOutput {
		parsed.StructuredOutput = true
	}
	if !completing && command.CommandPath() == "tg config path" {
		parsed.SkipConfigLoad = true
	}
	return parsed, nil
}

// manCmd is hidden from `tg --help`: it is a build-time tool the Nix
// derivation invokes to generate man pages, not a user-facing command (cf.
// `gh`, which produces man pages via its Makefile rather than a visible
// subcommand).
func newManCommand(_ *app.Service) *cobra.Command {
	var markdown bool
	cmd := &cobra.Command{
		Use:    "man [directory]",
		Short:  "Generate man pages",
		Args:   cobra.ExactArgs(1),
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := args[0]
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return fmt.Errorf("create man page directory: %w", err)
			}
			if markdown {
				return doc.GenMarkdownTree(cmd.Root(), dir)
			}
			header := &doc.GenManHeader{
				Title:   "tg",
				Section: "1",
				Source:  "tg " + termui.Version,
			}
			return doc.GenManTree(cmd.Root(), header, dir)
		},
	}
	cmd.Flags().BoolVar(&markdown, "markdown", false, "Generate Markdown instead of man pages")
	return cmd
}
