// Package cli implements the Cobra command-line interface for tg.
package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/alyraffauf/tg/internal/app"
)

var defaultLoggerMu sync.Mutex

const (
	// oauthCallbackHost is the loopback address the OAuth callback server
	// binds. The port is allocated dynamically per login (RFC 8252), not pinned
	// here, to avoid clashes with other local services.
	oauthCallbackHost = "127.0.0.1"
	oauthCallbackPath = "/callback"

	// version is the CLI version reported by --version and the man page
	// header. It is bumped by `just release` at tag time; on master between
	// releases it reads as the last released version.
	version = "0.12.0"
)

type rootDefaults struct {
	knot            string
	sshPort         string
	protocol        string
	explicitAccount string
	accountExplicit bool
	quiet           bool
	logger          *slog.Logger
	templates       templateConfig
	resolved        *resolvedConfig
}

func NewRoot(service *app.Service) *cobra.Command {
	return newRoot(service, "", "22", "ssh")
}

func newRoot(service *app.Service, defaultKnot, defaultSSHPort, defaultProtocol string) *cobra.Command {
	return newRootWithDefaults(service, rootDefaults{
		knot:      defaultKnot,
		sshPort:   defaultSSHPort,
		protocol:  defaultProtocol,
		templates: templateConfig{Default: "default"},
	})
}

func newRootWithDefaults(service *app.Service, defaults rootDefaults) *cobra.Command {
	rt := templateRuntime{config: defaults.templates, webURL: service.WebURL()}
	rootCmd := &cobra.Command{
		Use:           "tg",
		Short:         "Use Tangled from the command line",
		Version:       version,
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			runtimeForCmd := rt
			if cmd.Flags().Changed("web-url") {
				rawWebURL, _ := cmd.Flags().GetString("web-url")
				validated, err := app.ValidateWebURL(rawWebURL)
				if err != nil {
					return err
				}
				runtimeForCmd.webURL = validated
			}
			cmd.SetContext(withTemplateRuntime(cmd.Context(), runtimeForCmd))
			if defaults.logger != nil {
				jsonOutput, _ := cmd.Flags().GetBool("json")
				markdownOutput, _ := cmd.Flags().GetBool("markdown")
				defaults.logger.DebugContext(cmd.Context(), "running command",
					"command", cmd.CommandPath(),
					"quiet", isQuiet(cmd),
					"json", jsonOutput,
					"markdown", markdownOutput,
				)
			}
			return validateExplicitTemplateSyntax(cmd)
		},
	}
	configureRootWithDefaults(rootCmd, defaults.quiet)
	_ = rootCmd.RegisterFlagCompletionFunc("act-as", completeHandleFlag(service))
	_ = rootCmd.RegisterFlagCompletionFunc("color", completeStaticValues("auto", "always", "never"))
	_ = rootCmd.RegisterFlagCompletionFunc("hyperlinks", completeStaticValues("auto", "always", "never"))
	_ = rootCmd.RegisterFlagCompletionFunc("graphics", completeStaticValues("auto", "kitty", "none"))
	_ = rootCmd.RegisterFlagCompletionFunc("template", func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		ctx := withTemplateRuntime(context.Background(), rt)
		dummy := &cobra.Command{}
		dummy.SetContext(ctx)
		return completeTemplateFlag(dummy, nil, toComplete)
	})
	_ = rootCmd.RegisterFlagCompletionFunc("interactive", completeStaticValues("auto", "always", "never"))

	auth := newAuthCommand(service)
	auth.AddCommand(newAuthLoginCommand(service), newAuthLogoutCommand(service), newAuthStatusCommand(service), newAuthDirCommand(service), newAuthTokenCommand(service), newAuthListCommand(service), newAuthSwitchCommand(service), newAuthActAsCommand(service), newAuthExitOrgCommand(service), newAuthSetupGitCommand(service, defaults.explicitAccount, defaults.accountExplicit), newAuthGitCredentialCommand(service), newAttestationsCommand(service))
	rootCmd.AddCommand(auth)

	issue := newIssueCommand(service)
	issue.AddCommand(newIssueListCommand(service), newIssueViewCommand(service), newIssueCreateCommand(service), newIssueCommentCommand(service), newIssueAssignCommand(service), newIssueCloseCommand(service), newIssueCompleteCommand(service), newIssueReopenCommand(service), newIssueEditCommand(service), newIssueLabelCommand(service), newIssueDeleteCommand(service))
	rootCmd.AddCommand(issue)

	pull := newPRCommand(service)
	pull.AddCommand(newPRWatchCommand(service), newPRListCommand(service), newPRViewCommand(service), newPRChecksCommand(service), newPRCreateCommand(service), newPRCommentCommand(service), newPRCommentPinCommand(service), newPRAssignCommand(service), newPRDiffCommand(service), newPRCheckoutCommand(service), newPRCloseCommand(service), newPRReopenCommand(service), newPREditCommand(service), newPRLabelCommand(service), newPRUpdateCommand(service), newPRMergeCommand(service), newPRMarkMergedCommand(service), newPRDeleteCommand(service))
	rootCmd.AddCommand(pull)

	reaction := newReactionCommand()
	reaction.AddCommand(newReactionCreateCommand(service), newReactionDeleteCommand(service))
	rootCmd.AddCommand(reaction)

	repo := newRepoCommand(service)
	repo.AddCommand(newRepoViewCommand(service), newRepoCloneCommand(service, defaults.protocol), newRepoCreateCommand(service.CreateRepo, defaults.knot, defaults.sshPort, defaults.protocol), newRepoListCommand(service), newRepoSearchCommand(service), newRepoEditCommand(service), newRepoSetDefaultCommand(service), newRepoSetDefaultBranchCommand(service), newRepoDeleteCommand(service), newRepoForkCommand(service), newRepoCollaboratorsCommand(service), newRepoPermissionsCommand(service), newRepoTreeCommand(service), newRepoBlobCommand(service), newRepoCommitsCommand(service), newRepoBranchesCommand(service), newRepoArchiveCommand(service))
	rootCmd.AddCommand(repo)

	label := newLabelCommand(service)
	label.AddCommand(newLabelListCommand(service), newLabelCreateCommand(service), newLabelEditCommand(service), newLabelDeleteCommand(service))
	rootCmd.AddCommand(label)

	pipeline := newPipelineCommand(service)
	pipeline.AddCommand(newPipelineListCommand(service), newPipelineViewCommand(service), newPipelineStatusCommand(service), newPipelineCancelCommand(service), newPipelineTriggerCommand(service), newPipelineApproveCommand(service), newPipelineRetryCommand(service), newPipelineLogsCommand(service), newPipelineSpindleCommand(service))
	rootCmd.AddCommand(pipeline)

	secrets := newSecretCommand(service)
	secrets.AddCommand(newSecretListCommand(service), newSecretAddCommand(service), newSecretDeleteCommand(service))
	rootCmd.AddCommand(secrets)

	artifact := newArtifactCommand(service)
	artifact.AddCommand(newArtifactListCommand(service), newArtifactUploadCommand(service), newArtifactDeleteCommand(service))
	rootCmd.AddCommand(artifact)

	keys := newSSHKeyCommand(service)
	keys.AddCommand(newSSHKeyAddCommand(service), newSSHKeyListCommand(service), newSSHKeyDeleteCommand(service))
	rootCmd.AddCommand(keys)

	rootCmd.AddCommand(newCommentCommand(service))

	stringsCmd := newStringCommand(service)
	stringsCmd.AddCommand(newStringCreateCommand(service), newStringListCommand(service), newStringViewCommand(service), newStringDeleteCommand(service))
	rootCmd.AddCommand(stringsCmd, newConfigCommand(service, defaults.resolved), newActorCommand(service), newKnotCommand(service), newIdentityCommand(service), newRecordCommand(service), newStreamCommand(service), newAPICommand(service), newBrowseCommand(service), newSkillCommand(service), newCompletionCommand(service), newManCommand(service))
	return rootCmd
}

func Execute() error {
	return ExecuteWith(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
}

// ExecuteWith runs the CLI with explicit arguments and I/O streams.
func ExecuteWith(arguments []string, input io.Reader, output, errorOutput io.Writer) error {
	flags, err := parseFlagSettings(arguments)
	if err != nil {
		renderError(errorOutput, err)
		return err
	}
	prevTerminalConfig := getTerminalConfig()
	defer setTerminalConfig(prevTerminalConfig)
	applyEarlyColorFlag(flags, prevTerminalConfig)
	root, cleanup, err := buildRootForFlags(flags, output, errorOutput)
	if err != nil {
		renderError(errorOutput, err)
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
	if errors.Is(err, app.ErrNotAuthenticated) {
		err = errors.New("not logged in; run \"tg auth login\" first")
	}
	if err != nil && !errors.Is(err, errPipelineFailed) {
		renderError(errorOutput, err)
	}
	return err
}

func applyEarlyColorFlag(flags flagSettings, base terminalConfig) {
	if !flags.ColorSet {
		return
	}
	if parsed, err := parseColorMode(flags.Color); err == nil {
		base.Color = parsed
		setTerminalConfig(base)
	}
}

func buildRootForFlags(flags flagSettings, output, errorOutput io.Writer) (*cobra.Command, func(), error) {
	noop := func() {}
	if flags.SkipConfigLoad {
		pathResult, pathErr := inspectConfigPath(flags)
		templates := templateConfig{Default: "default"}
		if flags.TemplateSet {
			templates.Default = flags.Template
		}
		return newRootWithDefaults(&app.Service{}, rootDefaults{
			sshPort:   "22",
			protocol:  "ssh",
			quiet:     flags.Quiet,
			templates: templates,
			resolved: &resolvedConfig{
				settings: settings{Templates: templates},
				path:     pathResult,
				pathErr:  pathErr,
			},
		}), noop, nil
	}
	resolvedCfg, err := loadResolvedConfig(flags)
	if err != nil {
		return nil, noop, err
	}
	cfg := resolvedCfg.settings
	setTerminalConfig(cfg.UI)
	loggers, err := app.ConfigureLogging(errorOutput, app.LogConfig{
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
	service := app.NewWithOptions(cfg.Appview, app.Options{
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
	root.SetContext(withUISettings(context.Background(), cfg.UISettings))
	return root, cleanup, nil
}

func configureService(service *app.Service, resolvedCfg *resolvedConfig) error {
	cfg := resolvedCfg.settings
	if cfg.AccountExplicit {
		service.SetAccount(cfg.Account)
	} else if pinned := service.ApplyPinnedAccount(context.Background()); pinned != "" {
		resolvedCfg.applyPinnedAccount(pinned)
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

func parseFlagSettings(arguments []string) (flagSettings, error) {
	root := NewRoot(nil)
	root.InitDefaultVersionFlag()
	root.InitDefaultHelpCmd()
	// Cobra registers its completion request command only during Execute.
	// Recognize it here without parsing the word currently being completed.
	completion := &cobra.Command{Use: cobra.ShellCompRequestCmd, Aliases: []string{cobra.ShellCompNoDescRequestCmd}, DisableFlagParsing: true}
	root.AddCommand(completion)
	command, args, err := root.Find(arguments)
	if err != nil {
		return flagSettings{}, err
	}
	completing := command == completion
	if completing {
		root.RemoveCommand(completion)
		if len(args) == 0 {
			return flagSettings{}, nil
		}
		command, args, err = root.Find(args[:len(args)-1])
		if err != nil {
			//nolint:nilerr // shell completion falls back to default flag settings for unrecognized partial commands
			return flagSettings{}, nil
		}
		command.FParseErrWhitelist.UnknownFlags = true
	}
	command.InitDefaultHelpFlag()
	if err := command.ParseFlags(args); err != nil && !completing {
		return flagSettings{}, err
	}
	parsed := flagSettingsFromFlagSet(root.PersistentFlags())
	if prettyOutput, _ := command.Flags().GetBool("pretty"); prettyOutput {
		parsed.StructuredOutput = true
	}
	if !completing && command.CommandPath() == "tg config path" {
		parsed.SkipConfigLoad = true
	}
	return parsed, nil
}

func flagSettingsFromFlagSet(flags *pflag.FlagSet) flagSettings {
	config, _ := flags.GetString("config")
	configFiles, _ := flags.GetStringArray("config-file")
	configOverrides, _ := flags.GetStringArray("config-set")
	appview, _ := flags.GetString("appview")
	webURL, _ := flags.GetString("web-url")
	account, _ := flags.GetString("account")
	actAs, _ := flags.GetString("act-as")
	readAuth, _ := flags.GetString("read-auth")
	anonymous, _ := flags.GetBool("anonymous")
	quiet, _ := flags.GetBool("quiet")
	verbose, _ := flags.GetCount("verbose")
	debug, _ := flags.GetBool("debug")
	foster, _ := flags.GetString("foster-knot")
	via, _ := flags.GetString("via")
	jetstream, _ := flags.GetString("jetstream")
	requestTimeout, _ := flags.GetDuration("request-timeout")
	writeRetries, _ := flags.GetInt("write-retries")
	writeBackoff, _ := flags.GetString("write-backoff")
	writeRetryDelay, _ := flags.GetDuration("write-retry-delay")
	onAttestFailure, _ := flags.GetString("on-attest-failure")
	colorFlag, _ := flags.GetString("color")
	hyperlinksFlag, _ := flags.GetString("hyperlinks")
	graphicsFlag, _ := flags.GetString("graphics")
	pager, _ := flags.GetString("pager")
	diffPager, _ := flags.GetString("diff-pager")
	noPager, _ := flags.GetBool("no-pager")
	editorCmd, _ := flags.GetString("editor")
	interactive, _ := flags.GetString("interactive")
	nonInteractive, _ := flags.GetBool("non-interactive")
	jsonOutput, _ := flags.GetBool("json")
	markdownOutput, _ := flags.GetBool("markdown")
	templateFlag, _ := flags.GetString("template")
	templateSet := flags.Changed("template")
	return flagSettings{
		ConfigPath:      config,
		ConfigSet:       flags.Changed("config"),
		ConfigFiles:     configFiles,
		ConfigOverrides: configOverrides,
		Appview:         appview, AppviewSet: flags.Changed("appview"),
		WebURL: webURL, WebURLSet: flags.Changed("web-url"),
		Account: account, AccountSet: flags.Changed("account"),
		ActAs: actAs, ActAsSet: flags.Changed("act-as"),
		ReadAuth: readAuth, ReadAuthSet: flags.Changed("read-auth"),
		Anonymous: anonymous, AnonymousSet: flags.Changed("anonymous"),
		Quiet: quiet, QuietSet: flags.Changed("quiet"),
		Verbose: verbose, VerboseSet: flags.Changed("verbose"),
		Debug: debug, DebugSet: flags.Changed("debug"),
		FosterKnot: foster, FosterKnotSet: flags.Changed("foster-knot"),
		Via: via, ViaSet: flags.Changed("via"),
		Jetstream: jetstream, JetstreamSet: flags.Changed("jetstream"),
		RequestTimeout: requestTimeout, RequestTimeoutSet: flags.Changed("request-timeout"),
		WriteRetries: writeRetries, WriteRetriesSet: flags.Changed("write-retries"),
		WriteBackoff: writeBackoff, WriteBackoffSet: flags.Changed("write-backoff"),
		WriteRetryDelay: writeRetryDelay, WriteRetryDelaySet: flags.Changed("write-retry-delay"),
		OnAttestFailure: onAttestFailure, OnAttestFailureSet: flags.Changed("on-attest-failure"),
		Color: colorFlag, ColorSet: flags.Changed("color"),
		Hyperlinks: hyperlinksFlag, HyperlinksSet: flags.Changed("hyperlinks"),
		Graphics: graphicsFlag, GraphicsSet: flags.Changed("graphics"),
		Template: templateFlag, TemplateSet: templateSet,
		JSONOutput:     jsonOutput,
		MarkdownOutput: markdownOutput,
		Pager:          pager, PagerSet: flags.Changed("pager"),
		DiffPager: diffPager, DiffPagerSet: flags.Changed("diff-pager"),
		NoPager: noPager, NoPagerSet: flags.Changed("no-pager"),
		Editor: editorCmd, EditorSet: flags.Changed("editor"),
		Interactive: interactive, InteractiveSet: flags.Changed("interactive"),
		NonInteractive: nonInteractive, NonInteractiveSet: flags.Changed("non-interactive"),
		StructuredOutput: jsonOutput || markdownOutput || (templateSet && templateFlag != "default"),
	}
}

func configureRoot(rootCmd *cobra.Command) {
	configureRootWithDefaults(rootCmd, false)
}

func configureRootWithDefaults(rootCmd *cobra.Command, defaultQuiet bool) {
	rootCmd.PersistentFlags().String("config", "", "Config file (default: $XDG_CONFIG_HOME/tg/config.toml)")
	rootCmd.PersistentFlags().StringArray("config-file", nil, "Read additional config from a TOML file, layered after the primary config (repeatable)")
	rootCmd.PersistentFlags().StringArray("config-set", nil, "Set a config option for this command as KEY=VALUE (repeatable)")
	rootCmd.PersistentFlags().Bool("json", false, "Print JSON output")
	rootCmd.PersistentFlags().Bool("markdown", false, "Print raw Markdown output (for data commands)")
	rootCmd.PersistentFlags().StringP("template", "T", "", `Output template: default, json, markdown, a named template from [templates], or a template expression (see "tg config templates")`)
	rootCmd.PersistentFlags().Bool("quiet", defaultQuiet, "Silence status messages, warnings, and hints")
	rootCmd.PersistentFlags().Count("verbose", "Print redacted diagnostic logs to stderr; repeat or pass =1..3 for more detail")
	rootCmd.PersistentFlags().Bool("debug", false, "Enable debug diagnostic logs on stderr (shorthand for --verbose=2)")
	rootCmd.PersistentFlags().String("foster-knot", "", "Foster knot origin for legacy social history reads")
	rootCmd.PersistentFlags().String("via", "bobbin", "Repository read source: bobbin (default) or knot (direct repo DID reads without Bobbin)")
	rootCmd.PersistentFlags().String("jetstream", app.DefaultJetstream, "Jetstream WebSocket URL for live public PR watch (empty to poll)")
	rootCmd.PersistentFlags().String("appview", defaultAppview, "Appview URL")
	rootCmd.PersistentFlags().String("web-url", app.DefaultWebURL, "Base URL for generated web links")
	rootCmd.PersistentFlags().String("account", "", "Account handle or DID")
	rootCmd.PersistentFlags().String("act-as", "", "Organization handle or DID to act on behalf of for this command")
	rootCmd.PersistentFlags().String("read-auth", "viewer", "Bobbin read auth mode: viewer, proxied, signed, or none")
	rootCmd.PersistentFlags().Bool("anonymous", false, "Read Bobbin publicly without viewer authentication (shorthand for --read-auth none)")
	rootCmd.PersistentFlags().Duration("request-timeout", app.DefaultRequestTimeout, "Timeout for network requests and identity resolution")
	rootCmd.PersistentFlags().Int("write-retries", app.DefaultWriteAttempts, "Maximum attempts per write step (1 disables retries; max 10)")
	rootCmd.PersistentFlags().String("write-backoff", string(app.DefaultWriteBackoff), "Retry backoff strategy for writes: none, constant, or exponential")
	rootCmd.PersistentFlags().Duration("write-retry-delay", app.DefaultWriteRetryDelay, "Initial delay before retrying a write (e.g. 250ms)")
	rootCmd.PersistentFlags().String("on-attest-failure", string(app.DefaultOnAttestFailure), "Action when write attestation fails after retries: defer, rollback, or keep")
	rootCmd.PersistentFlags().String("color", string(colorAuto), "When to colorize output: auto, always, or never")
	rootCmd.PersistentFlags().String("hyperlinks", string(hyperlinksAuto), "When to emit OSC 8 terminal hyperlinks: auto, always, or never")
	rootCmd.PersistentFlags().String("graphics", string(graphicsAuto), "Terminal graphics protocol for avatars: auto, kitty, or none")
	rootCmd.PersistentFlags().String("pager", "", "Pager command for terminal output (false, cat, or empty to disable)")
	rootCmd.PersistentFlags().String("diff-pager", "", "Pager command for diff output (defaults to pager)")
	rootCmd.PersistentFlags().Bool("no-pager", false, "Disable output paging (overrides pager and diff-pager)")
	rootCmd.PersistentFlags().String("editor", "", "Editor command for composing drafts")
	rootCmd.PersistentFlags().String("interactive", "auto", "Interactive mode: auto, always, or never")
	rootCmd.PersistentFlags().Bool("non-interactive", false, "Disable interactive prompts and editor launches (shorthand for --interactive never)")
}

func completeStaticValues(values ...string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		var matches []string
		for _, value := range values {
			if strings.HasPrefix(value, toComplete) {
				matches = append(matches, value)
			}
		}
		return matches, cobra.ShellCompDirectiveNoFileComp
	}
}
