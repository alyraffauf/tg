package commands

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
)

func NewAuthCommand(service *app.Service, explicitAccount string, accountExplicit bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Log in and manage accounts",
	}
	cmd.AddCommand(
		newAuthLoginCommand(service),
		newAuthLogoutCommand(service),
		newAuthStatusCommand(service),
		NewAuthDirCommand(service),
		newAuthTokenCommand(service),
		newAuthListCommand(service),
		newAuthSwitchCommand(service),
		newAuthActAsCommand(service),
		newAuthExitOrgCommand(service),
		NewAuthSetupGitCommand(service, explicitAccount, accountExplicit),
		NewAuthGitCredentialCommand(service),
		newAttestationsCommand(service),
	)
	return cmd
}

func newAttestationsCommand(service *app.Service) *cobra.Command {
	parent := &cobra.Command{Use: "attestations", Short: "Inspect and retry pending claims for saved knot changes"}
	parent.AddCommand(&cobra.Command{Use: "list", Aliases: []string{"pending"}, Short: "List pending attestations for the active account", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		result, err := service.ListPendingAttestations(cmd.Context())
		if err != nil {
			return err
		}
		return termui.OutputPaged(cmd, result, func(result *backend.AttestationListResult) {
			for _, item := range result.Items {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), item.Subject.URI)
			}
		})
	}})
	parent.AddCommand(&cobra.Command{Use: "retry", Aliases: []string{"flush"}, Short: "Retry pending attestations for the active account", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		if err := termui.PreflightDynamicTemplate(cmd, &backend.AttestationRetryResult{}); err != nil {
			return err
		}
		result, err := service.RetryPendingAttestations(cmd.Context())
		if err != nil {
			return err
		}
		return termui.OutputStatus(cmd, result, func(result *backend.AttestationRetryResult) {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Attested %d changes; %d pending\n", result.Retried, result.Pending)
		})
	}})
	return parent
}

func NewAuthDirCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "dir",
		Short: "Print the directory where file-backed credentials are stored",
		Long: `Print the directory where tg stores file-backed credentials when using --insecure
($XDG_DATA_HOME/tg, or ~/.local/share/tg by default).

By default, tg stores OAuth and app-password sessions in the OS keyring rather
than on disk.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := service.AuthDir()
			if err != nil {
				return err
			}
			return termui.Output(cmd, result, func(r *backend.AuthDirResult) {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), r.Path)
			})
		},
	}
}

func NewAuthGitCredentialCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "git-credential <operation>",
		Short: "Authenticate HTTPS pushes from Git",
		Long: `Use tg as a Git credential helper for HTTPS pushes.

Run "tg auth setup-git" inside a checkout to configure Git automatically for
the repository's Knot, or configure it manually:

    git config --local --replace-all credential.https://<knot>.helper ""
    git config --local --add credential.https://<knot>.helper "!tg auth git-credential"

Then use an HTTPS remote:

    git remote set-url origin https://tangled.org/<repo-did>

tg returns a short-lived token for the repository's Knot. It does not store the
token.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch args[0] {
			case "get":
				return gitCredentialGet(cmd, service)
			case "store", "erase":
				if in := cmd.InOrStdin(); in != nil {
					_, _ = io.Copy(io.Discard, in)
				}
				return nil
			default:
				return fmt.Errorf("unknown git-credential operation %q (want get, store, or erase)", args[0])
			}
		},
	}
}

func gitCredentialGet(cmd *cobra.Command, service *app.Service) error {
	credentialAttributes, err := readCredentialInput(cmd.InOrStdin())
	if err != nil {
		return err
	}
	if !isHTTPSCredentialRequest(credentialAttributes) {
		return nil
	}
	credentials, err := service.GitCredential(cmd.Context(), credentialAttributes["host"], credentialAttributes["path"])
	if err != nil {
		// Tell Git not to fall through to interactive prompts or other helpers.
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "quit=1")
		return err
	}
	if !credentials.MatchesRequestedHost {
		return nil
	}
	out := cmd.OutOrStdout()
	if credentials.Handle != "" {
		if _, err = fmt.Fprintf(out, "username=%s\n", credentials.Handle); err != nil {
			return err
		}
	}
	if _, err = fmt.Fprintf(out, "password=%s\n", credentials.Token); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out)
	return err
}

// readCredentialInput parses git's key=value credential attributes from stdin,
// stopping at a blank line or EOF.
func readCredentialInput(input io.Reader) (map[string]string, error) {
	credentialAttributes := make(map[string]string)
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			break
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			credentialAttributes[key] = value
		}
	}
	return credentialAttributes, scanner.Err()
}

func isHTTPSCredentialRequest(credentialAttributes map[string]string) bool {
	return strings.EqualFold(credentialAttributes["protocol"], "https") && strings.TrimSpace(credentialAttributes["host"]) != ""
}

func newAuthListCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List logged-in accounts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			results, err := service.AuthAccounts(cmd.Context())
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, results, func(items []backend.AuthAccountResult) {
				renderAuthAccountList(cmd.OutOrStdout(), items)
			})
		},
	}
}

func renderAuthAccountList(writer io.Writer, items []backend.AuthAccountResult) {
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{termui.FormatAuthAccountActive(item), item.Handle, item.DID, item.Method})
	}
	termui.RenderTable(writer, []string{"ACTIVE", "HANDLE", "DID", "METHOD"}, rows, "No accounts.")
}

const oauthCallbackReadHeaderTimeout = 10 * time.Second

var launchBrowser = openBrowser

type authLoginFlags struct {
	passwordStdin        bool
	useInsecureFileStore bool
	noSwitch             bool
	noBrowser            bool
	authFactorToken      string
}

func newAuthLoginCommand(service *app.Service) *cobra.Command {
	var flags authLoginFlags

	command := &cobra.Command{
		Use:               "login <handle> [app-password]",
		Short:             "Log in with OAuth or an app password",
		Long:              `Log in with OAuth, or pass an app password. By default, logging in opens a browser for OAuth and makes the account the default. Use --no-browser to print the login URL without opening a browser, and --no-switch to add the account without changing the default account. If the browser cannot be opened, or when logging in over SSH, paste the callback URL after authorizing. Use --insecure to store credentials in plaintext when no OS keyring is available.`,
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightSlottedTemplate(cmd, termui.SlotAuthStatus, "Login"); err != nil {
				return err
			}
			identifier := strings.TrimPrefix(args[0], "@")
			password, usePassword, err := loginPassword(args, flags.passwordStdin, cmd.InOrStdin())
			if err != nil {
				return err
			}
			if usePassword {
				return runAuthLoginPassword(cmd, service, identifier, password, flags)
			}
			if strings.TrimSpace(flags.authFactorToken) != "" {
				return errors.New("--auth-factor-token is only used with password login")
			}
			return runAuthLoginOAuth(cmd, service, identifier, flags)
		},
	}
	command.Flags().BoolVar(&flags.passwordStdin, "password-stdin", false, "Read the app password from standard input")
	command.Flags().StringVar(&flags.authFactorToken, "auth-factor-token", "", "Two-factor authentication code for password login")
	command.Flags().BoolVar(&flags.useInsecureFileStore, "insecure", false, "Store credentials in ~/.local/share/tg/credentials.json instead of the system keyring.")
	command.Flags().BoolVar(&flags.noSwitch, "no-switch", false, "Add the account without making it the default")
	command.Flags().BoolVar(&flags.noBrowser, "no-browser", false, "Print the login URL instead of opening a browser")
	return command
}

func runAuthLoginPassword(cmd *cobra.Command, service *app.Service, identifier, password string, flags authLoginFlags) error {
	opts := backend.LoginOptions{
		UseInsecureFileStore: flags.useInsecureFileStore,
		NoSwitch:             flags.noSwitch,
	}
	did, err := service.LoginWithPasswordWithFactor(cmd.Context(), identifier, password, flags.authFactorToken, opts)
	if errors.Is(err, backend.ErrAuthFactorTokenRequired) && strings.TrimSpace(flags.authFactorToken) == "" {
		if flags.passwordStdin || !termui.CanPrompt(cmd) {
			return errors.New("two-factor authentication code required; re-run with --auth-factor-token <code>")
		}
		code, promptErr := promptAuthFactorToken(cmd.InOrStdin(), cmd.ErrOrStderr())
		if promptErr != nil {
			return fmt.Errorf("two-factor authentication code required: %w", promptErr)
		}
		did, err = service.LoginWithPasswordWithFactor(cmd.Context(), identifier, password, code, opts)
	}
	if err != nil {
		return err
	}
	return confirmAndRenderLogin(cmd, service, did, flags.useInsecureFileStore)
}

func promptAuthFactorToken(reader io.Reader, writer io.Writer) (string, error) {
	_, _ = fmt.Fprint(writer, "Two-factor authentication code: ")
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	code := strings.TrimSpace(line)
	if code == "" {
		return "", errors.New("no code provided; pass --auth-factor-token <code>")
	}
	return code, nil
}

func runAuthLoginOAuth(cmd *cobra.Command, service *app.Service, identifier string, flags authLoginFlags) error {
	if termui.UISettingsFromCommand(cmd).Interactive == termui.InteractiveNever {
		return errors.New("OAuth login requires an interactive session; pass an app password or --password-stdin")
	}
	var finishOnce sync.Once
	var finishDID string
	var finishErr error
	finishLogin := func(ctx context.Context, query url.Values) error {
		finishOnce.Do(func() { finishDID, finishErr = service.FinishLogin(ctx, query) })
		return finishErr
	}

	ctx := cmd.Context()
	server, resultChannel, err := runCallbackServer(ctx, service, finishLogin)
	if err != nil {
		return err
	}
	defer func() { _ = server.Shutdown(context.Background()) }()

	opts := backend.LoginOptions{
		UseInsecureFileStore: flags.useInsecureFileStore,
		NoSwitch:             flags.noSwitch,
	}
	loginURL, err := service.StartLogin(ctx, identifier, opts)
	if err != nil {
		service.CancelLogin()
		return err
	}
	defer service.CancelLogin()

	transient := termui.NewTransientOutput(loginProgressWriter(cmd))
	promptOut := transient.Tee(cmd.ErrOrStderr())
	writeLoginURL(transient, loginURL, flags.noBrowser)

	if err = waitForOAuthLogin(ctx, cmd, server.Addr, loginURL, flags.noBrowser, transient, promptOut, resultChannel, finishLogin); err != nil {
		return err
	}
	// The login URL is single-use and the prompts are answered, so
	// leave only the result on screen.
	transient.Erase()
	return confirmAndRenderLogin(cmd, service, finishDID, flags.useInsecureFileStore)
}

func loginProgressWriter(cmd *cobra.Command) io.Writer {
	if mode, err := termui.ResolveOutputMode(cmd); err == nil && mode.Kind != termui.OutputHuman {
		return cmd.ErrOrStderr()
	}
	return cmd.OutOrStdout()
}

func waitForOAuthLogin(
	ctx context.Context,
	cmd *cobra.Command,
	serverAddr, loginURL string,
	noBrowser bool,
	transient *termui.TransientOutput,
	promptOut io.Writer,
	resultChannel chan error,
	finishLogin func(context.Context, url.Values) error,
) error {
	var browserResult chan error
	if !noBrowser {
		browserResult = make(chan error, 1)
		go func(result chan<- error) { result <- launchBrowser(ctx, loginURL) }(browserResult)
	}
	manualCallback := make(chan url.Values, 1)

	prompting := false
	promptForCallback := func() {
		prompting = true
		go readManualOAuthCallback(transient.CountEcho(cmd.InOrStdin()), promptOut, "http://"+serverAddr+termui.OAuthCallbackPath, manualCallback)
	}
	// Offer the paste prompt up front when --no-browser is set, or over SSH on
	// a terminal where a browser on the user's own machine cannot reach the
	// callback server on this host.
	if noBrowser || (isSSHSession() && termui.CanPrompt(cmd)) {
		_, _ = fmt.Fprintln(promptOut, "If the page fails to load after authorizing, copy the full URL from your browser's address bar and paste it here.")
		promptForCallback()
	}

	for {
		select {
		case browserErr := <-browserResult:
			browserResult = nil
			if browserErr != nil && !prompting {
				if !termui.CanPrompt(cmd) {
					return fmt.Errorf("could not open browser (%w) and standard input is not interactive; run in an interactive terminal to paste the callback URL, or pass an app password or --password-stdin", browserErr)
				}
				_, _ = fmt.Fprintln(promptOut, "Could not open browser. Open the URL above, then after authorizing copy the full callback URL from your browser's address bar and paste it here.")
				promptForCallback()
			}
		case query := <-manualCallback:
			return finishLogin(ctx, query)
		case callbackErr := <-resultChannel:
			return callbackErr
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func readManualOAuthCallback(
	input io.Reader,
	promptOut io.Writer,
	expectedURL string,
	manualCallback chan<- url.Values,
) {
	query, err := promptOAuthCallback(input, promptOut, expectedURL)
	if err != nil {
		return
	}
	manualCallback <- query
}

func confirmAndRenderLogin(cmd *cobra.Command, service *app.Service, did string, useInsecureFileStore bool) error {
	verifiedDID, err := service.VerifyLogin(cmd.Context(), did, useInsecureFileStore)
	if err != nil {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Login completed but session could not be confirmed.")
		return err
	}
	return RenderAuthLoginOutput(cmd, verifiedDID)
}

// writeLoginURL prints the OAuth login URL, announcing the browser launch
// unless noBrowser is set.
func writeLoginURL(out *termui.TransientOutput, loginURL string, noBrowser bool) {
	if noBrowser {
		_, _ = fmt.Fprintf(out, "Visit this URL to complete login:\n%s\n", termui.RenderHyperlink(out.Theme, loginURL))
		return
	}
	_, _ = fmt.Fprintf(out, "Opening browser to complete login...\nIf it doesn't open, visit this URL:\n%s\n", termui.RenderHyperlink(out.Theme, loginURL))
}

// isSSHSession reports whether tg runs in a shell reached over SSH.
func isSSHSession() bool {
	for _, name := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if value, ok := termui.LookupEnv(name); ok && value != "" {
			return true
		}
	}
	return false
}

func RenderAuthLoginOutput(cmd *cobra.Command, did string) error {
	result := &backend.AuthStatusResult{
		Authenticated: true,
		Status:        "authenticated",
		DID:           did,
	}
	return termui.OutputWithMarkdown(cmd, result, func(w io.Writer, res *backend.AuthStatusResult) error {
		return termui.RenderMarkdownFields(w, "Logged in", []termui.DetailField{{Label: "DID", Value: termui.MarkdownCode(res.DID)}})
	}, func(res *backend.AuthStatusResult) {
		if termui.IsQuiet(cmd) {
			return
		}
		renderAuthLogin(cmd.OutOrStdout(), res.DID)
	})
}

func renderAuthLogin(writer io.Writer, did string) {
	styles := authOutputStylesFor(writer)
	writeAuthHeading(writer, styles, styles.active, "✓", "Logged in")
	writeAuthDetail(writer, styles, "DID", styles.dim.Render(did))
}

func loginPassword(args []string, fromStdin bool, stdin io.Reader) (string, bool, error) {
	if !fromStdin {
		if len(args) < 2 {
			return "", false, nil
		}
		return args[1], true, nil
	}
	if len(args) == 2 {
		return "", false, errors.New("app password argument and --password-stdin cannot be used together")
	}
	data, err := io.ReadAll(stdin)
	if err != nil {
		return "", false, fmt.Errorf("read app password from stdin: %w", err)
	}
	password := strings.TrimSpace(string(data))
	if password == "" {
		return "", false, errors.New("app password from stdin is empty")
	}
	return password, true, nil
}

func promptOAuthCallback(reader io.Reader, writer io.Writer, expectedURL string) (url.Values, error) {
	buffered := bufio.NewReader(reader)
	for {
		_, _ = fmt.Fprint(writer, "Callback URL: ")
		line, readErr := buffered.ReadString('\n')
		if readErr != nil && readErr != io.EOF {
			return nil, fmt.Errorf("read callback URL: %w", readErr)
		}
		if readErr == io.EOF && strings.TrimSpace(line) == "" {
			return nil, io.EOF
		}
		query, err := parseOAuthCallback(line, expectedURL)
		if err == nil {
			return query, nil
		}
		_, _ = fmt.Fprintln(writer, err)
		if readErr == io.EOF {
			return nil, io.EOF
		}
	}
}

func parseOAuthCallback(line, expectedURL string) (url.Values, error) {
	callback, err := url.Parse(strings.TrimSpace(line))
	if err != nil {
		return nil, fmt.Errorf("parse callback URL: %w", err)
	}
	expected, err := url.Parse(expectedURL)
	if err != nil {
		return nil, err
	}
	if callback.Scheme != expected.Scheme || callback.Host != expected.Host || callback.Path != expected.Path || callback.User != nil || callback.Fragment != "" {
		return nil, fmt.Errorf("callback URL must start with %s", expectedURL)
	}
	query, err := url.ParseQuery(callback.RawQuery)
	if err != nil {
		return nil, fmt.Errorf("parse callback query: %w", err)
	}
	if query.Get("state") == "" || (query.Get("code") == "" && query.Get("error") == "") {
		return nil, errors.New("callback URL must include state and code or error parameters")
	}
	return query, nil
}

func runCallbackServer(ctx context.Context, service *app.Service, finishLogin func(context.Context, url.Values) error) (*http.Server, chan error, error) {
	resultChannel := make(chan error, 1)

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", termui.OAuthCallbackHost+":0")
	if err != nil {
		return nil, nil, fmt.Errorf("bind callback listener: %w", err)
	}

	// Register the actual bound port as the OAuth redirect URI before starting
	// the login flow. RFC 8252 loopback redirects allow any port; binding an
	// ephemeral one avoids clashes with other local services.
	callbackURL := "http://" + listener.Addr().String() + termui.OAuthCallbackPath
	service.SetOAuthCallbackURL(callbackURL)

	serveMux := http.NewServeMux()
	serveMux.HandleFunc(termui.OAuthCallbackPath, func(w http.ResponseWriter, r *http.Request) {
		if err := finishLogin(r.Context(), r.URL.Query()); err != nil {
			select {
			case resultChannel <- err:
			default:
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case resultChannel <- nil:
		default:
		}
		_, _ = fmt.Fprintln(w, "Authenticated successfully. You can close this tab.")
	})

	server := &http.Server{
		Addr:              listener.Addr().String(),
		Handler:           serveMux,
		ReadHeaderTimeout: oauthCallbackReadHeaderTimeout,
	}

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			resultChannel <- fmt.Errorf("callback server: %w", err)
		}
	}()

	return server, resultChannel, nil
}

func openBrowser(ctx context.Context, url string) error {
	var cmd string
	var args []string

	switch runtime.GOOS {
	case "darwin":
		cmd = "open"
		args = []string{url}
	case "windows":
		cmd = "cmd"
		args = []string{"/c", "start", url}
	default:
		if isWSL() {
			cmd = "powershell.exe"
			args = []string{"-NoProfile", "-Command", "Start-Process -FilePath $args[0]", url}
		} else {
			cmd = "xdg-open"
			args = []string{url}
		}
	}

	//nolint:gosec // opens system browser with the OAuth login URL using OS launcher commands
	return exec.CommandContext(ctx, cmd, args...).Run()
}

func isWSL() bool {
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		return true
	}
	data, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return false
	}
	s := strings.ToLower(string(data))
	return strings.Contains(s, "microsoft") || strings.Contains(s, "wsl")
}

func newAuthLogoutCommand(service *app.Service) *cobra.Command {
	var logoutAll bool

	command := &cobra.Command{
		Use:   "logout",
		Short: "Log out of an account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.AuthLogoutResult{}); err != nil {
				return err
			}
			result, err := service.Logout(cmd.Context(), logoutAll)
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(r *backend.AuthLogoutResult) {
				renderAuthLogout(cmd.OutOrStdout(), r)
			})
		},
	}
	command.Flags().BoolVar(&logoutAll, "all", false, "Log out all accounts")
	return command
}

func renderAuthLogout(writer io.Writer, result *backend.AuthLogoutResult) {
	styles := authOutputStylesFor(writer)
	if result.WasLoggedIn {
		writeAuthHeading(writer, styles, styles.active, "✓", "Logged out")
		return
	}
	writeAuthHeading(writer, styles, styles.inactive, "○", "Not logged in")
}

func newAuthActAsCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:               "act-as <handle-or-did>",
		Short:             "Act on behalf of an organization account",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.AuthDelegationResult{}); err != nil {
				return err
			}
			result, err := service.ActAs(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(item *backend.AuthDelegationResult) {
				renderAuthDelegation(cmd.OutOrStdout(), item)
			})
		},
	}
}

func newAuthExitOrgCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "exit-org",
		Short: "Stop acting as an organization and return to the controller account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.AuthDelegationResult{}); err != nil {
				return err
			}
			result, err := service.ExitOrg(cmd.Context())
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(item *backend.AuthDelegationResult) {
				renderAuthDelegation(cmd.OutOrStdout(), item)
			})
		},
	}
}

func renderAuthDelegation(writer io.Writer, result *backend.AuthDelegationResult) {
	styles := authOutputStylesFor(writer)
	if result.ExitedOrgDID != "" {
		writeAuthHeading(writer, styles, styles.active, "✓", "Returned to controller account")
		writeAuthDetail(writer, styles, "Account", styles.value.Render(termui.TerminalCommentText(result.Handle)))
		writeAuthDetail(writer, styles, "DID", styles.dim.Render(termui.TerminalCommentText(result.DID)))
		writeAuthDetail(writer, styles, "Exited", styles.dim.Render(termui.TerminalCommentText(result.ExitedOrgDID)))
		return
	}
	writeAuthHeading(writer, styles, styles.active, "✓", "Acting as organization")
	writeAuthDetail(writer, styles, "Account", styles.value.Render(termui.TerminalCommentText(result.Handle)))
	writeAuthDetail(writer, styles, "DID", styles.dim.Render(termui.TerminalCommentText(result.DID)))
	if result.ControllerHandle != "" {
		writeAuthDetail(writer, styles, "Controller", styles.value.Render(termui.TerminalCommentText(result.ControllerHandle)))
	}
	if result.ControllerDID != "" {
		writeAuthDetail(writer, styles, "Controller DID", styles.dim.Render(termui.TerminalCommentText(result.ControllerDID)))
	}
}

func NewAuthSetupGitCommand(service *app.Service, explicitAccount string, accountExplicit bool) *cobra.Command {
	var repository string
	command := &cobra.Command{
		Use:   "setup-git",
		Short: "Configure Git HTTPS credentials for this checkout",
		Long: `Configure Git to push to this repository over HTTPS using tg as the credential helper.

This writes credential.https://<knot>.helper and credential.https://<knot>.useHttpPath
to the repository's local Git config so Git calls "tg auth git-credential" on
HTTPS pushes and requests a fresh short-lived service-auth token from your PDS.

By default, pushes use the active account. Pass --account (or set TG_ACCOUNT)
to pin a logged-in account in the repository's local Git config (tangled.user)
so future tg commands and HTTPS pushes use that account automatically. Because
Git's --local config is shared across linked worktrees by default, the pin
applies to all worktrees of the same clone (matching the official tangled CLI).

Examples:
  tg auth setup-git
  tg auth setup-git --account alice.work.example.com
  tg auth setup-git --repo alice.example/project --account alice.example`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.AuthSetupGitResult{}); err != nil {
				return err
			}
			pinAccount, err := resolveSetupGitPinAccount(cmd, explicitAccount, accountExplicit)
			if err != nil {
				return err
			}
			var target backend.Target
			if repository != "" {
				target, err = backend.ParseTarget(repository)
				if err != nil {
					return err
				}
			}
			result, err := service.SetupGit(cmd.Context(), backend.SetupGitInput{
				Target:     target,
				PinAccount: pinAccount,
			})
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(item *backend.AuthSetupGitResult) {
				renderAuthSetupGit(cmd.OutOrStdout(), item)
			})
		},
	}
	command.Flags().StringVarP(&repository, "repo", "R", "", "Target repository as handle/repo")
	return command
}

func resolveSetupGitPinAccount(cmd *cobra.Command, explicitAccount string, accountExplicit bool) (string, error) {
	if flag := cmd.Flags().Lookup("account"); flag != nil && flag.Changed {
		value := strings.TrimSpace(flag.Value.String())
		if value == "" {
			return "", errors.New("--account cannot be empty")
		}
		return value, nil
	}
	if accountExplicit {
		value := strings.TrimSpace(explicitAccount)
		if value == "" {
			return "", errors.New("--account cannot be empty")
		}
		return value, nil
	}
	return "", nil
}

func renderAuthSetupGit(writer io.Writer, result *backend.AuthSetupGitResult) {
	styles := authOutputStylesFor(writer)
	writeAuthHeading(writer, styles, styles.active, "✓", "Configured Git HTTPS credentials")
	writeAuthDetail(writer, styles, "Repository", termui.TerminalCommentText(result.Repo))
	writeAuthDetail(writer, styles, "Knot", styles.value.Render(termui.TerminalCommentText(result.Knot)))
	configs := result.CredentialConfigs
	if len(configs) == 0 && result.CredentialConfig != "" {
		configs = []string{result.CredentialConfig}
	}
	for _, cfg := range configs {
		writeAuthDetail(writer, styles, "Config", styles.dim.Render(termui.TerminalCommentText(cfg)))
	}
	usePathConfigs := result.UseHTTPPathConfigs
	if len(usePathConfigs) == 0 && result.UseHTTPPathConfig != "" {
		usePathConfigs = []string{result.UseHTTPPathConfig}
	}
	for _, cfg := range usePathConfigs {
		writeAuthDetail(writer, styles, "HTTP Path", styles.dim.Render(termui.TerminalCommentText(cfg+" = true")))
	}
	writeAuthDetail(writer, styles, "Helper", styles.dim.Render(termui.TerminalCommentText(result.Helper)))
	if result.PinnedDID != "" {
		account := result.PinnedHandle
		if account == "" {
			account = result.PinnedDID
		}
		writeAuthDetail(writer, styles, "Pinned", styles.value.Render(termui.TerminalCommentText(account)))
		writeAuthDetail(writer, styles, "Pinned DID", styles.dim.Render(termui.TerminalCommentText(result.PinnedDID)))
		writeAuthDetail(writer, styles, "Pin Scope", styles.dim.Render("local Git config (tangled.user)"))
	}
}

func newAuthStatusCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the active account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := service.AuthStatus(cmd.Context())
			if err != nil {
				return err
			}
			return termui.OutputPaged(cmd, result, func(r *backend.AuthStatusResult) {
				out := cmd.OutOrStdout()
				var avatars *termui.AvatarSet
				if r.Authenticated {
					avatars = termui.LoadAvatarsForWriter(cmd.Context(), service, out, []string{r.DID, r.ControllerDID})
					avatars.Transmit(out)
				}
				renderAuthStatusWithAvatars(out, r, avatars)
			})
		},
	}
}

func RenderAuthStatus(writer io.Writer, result *backend.AuthStatusResult) {
	renderAuthStatusWithAvatars(writer, result, nil)
}

func renderAuthStatusWithAvatars(writer io.Writer, result *backend.AuthStatusResult, avatars *termui.AvatarSet) {
	styles := authOutputStylesFor(writer)
	if !result.Authenticated {
		writeAuthHeading(writer, styles, styles.inactive, "○", "Not logged in")
		writeAuthDetail(writer, styles, "Action", "tg auth login <handle>")
		return
	}

	switch result.Status {
	case backend.SessionStatusActive:
		writeAuthHeading(writer, styles, styles.active, "✓", "Authenticated")
		writeAuthIdentity(writer, styles, result, avatars)
		writeAuthDetail(writer, styles, "Session", "Active")
	case backend.SessionStatusExpired:
		writeAuthHeading(writer, styles, styles.warning, "!", "Session expired")
		writeAuthIdentity(writer, styles, result, avatars)
		writeAuthDetail(writer, styles, "Action", "tg auth login "+result.Handle)
	case backend.SessionStatusUnknown:
		writeAuthHeading(writer, styles, styles.warning, "?", "Could not verify session")
		writeAuthIdentity(writer, styles, result, avatars)
		writeAuthDetail(writer, styles, "Reason", "Network error")
		writeAuthDetail(writer, styles, "Retry", "tg auth status")
	}
}

type authOutputStyles struct {
	caps     termui.TerminalCaps
	active   lipgloss.Style
	inactive lipgloss.Style
	warning  lipgloss.Style
	label    lipgloss.Style
	value    lipgloss.Style
	dim      lipgloss.Style
}

func authOutputStylesFor(writer io.Writer) authOutputStyles {
	theme := termui.ThemeFor(writer)
	return authOutputStyles{
		caps:     theme.Caps,
		active:   theme.Active,
		inactive: theme.Muted,
		warning:  theme.Warning,
		label:    theme.Muted,
		value:    theme.Bold,
		dim:      theme.Muted,
	}
}

func writeAuthHeading(writer io.Writer, styles authOutputStyles, style lipgloss.Style, icon, text string) {
	_ = termui.WriteStyledWithCaps(writer, styles.caps, fmt.Sprintf("%s %s\n", style.Render(icon), style.Render(text)))
}

func writeAuthIdentity(writer io.Writer, styles authOutputStyles, result *backend.AuthStatusResult, avatars *termui.AvatarSet) {
	if result.Handle != "" {
		writeAuthDetail(writer, styles, "Account", avatars.Prefix(result.DID, styles.value.Render(termui.TerminalCommentText(result.Handle))))
	}
	if result.DID != "" {
		writeAuthDetail(writer, styles, "DID", styles.dim.Render(termui.TerminalCommentText(result.DID)))
	}
	if result.Pinned {
		writeAuthDetail(writer, styles, "Pinned", styles.dim.Render(".git/config (tangled.user)"))
	}
	if result.ControllerHandle != "" {
		writeAuthDetail(writer, styles, "Controller", avatars.Prefix(result.ControllerDID, styles.value.Render(termui.TerminalCommentText(result.ControllerHandle))))
	}
	if result.ControllerDID != "" {
		writeAuthDetail(writer, styles, "Controller DID", styles.dim.Render(termui.TerminalCommentText(result.ControllerDID)))
	}
}

func writeAuthDetail(writer io.Writer, styles authOutputStyles, label, value string) {
	_ = termui.WriteStyledWithCaps(writer, styles.caps, fmt.Sprintf("  %s  %s\n", styles.label.Render(label), value))
}

func newAuthSwitchCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "switch <handle-or-did>",
		Short: "Select the active account",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightDynamicTemplate(cmd, &backend.AuthAccountResult{}); err != nil {
				return err
			}
			result, err := service.SwitchAccount(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(item *backend.AuthAccountResult) {
				renderAuthSwitch(cmd.OutOrStdout(), item)
			})
		},
	}
}

func renderAuthSwitch(writer io.Writer, account *backend.AuthAccountResult) {
	styles := authOutputStylesFor(writer)
	writeAuthHeading(writer, styles, styles.active, "✓", "Active account changed")
	writeAuthDetail(writer, styles, "Account", styles.value.Render(account.Handle))
	writeAuthDetail(writer, styles, "DID", styles.dim.Render(account.DID))
	writeAuthDetail(writer, styles, "Method", account.Method)
}

func newAuthTokenCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "token",
		Short: "Print the active account's access token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			token, err := service.AccessToken(cmd.Context())
			if err != nil {
				return err
			}
			return termui.Output(cmd, backend.AccessTokenResult{Token: token}, func(result backend.AccessTokenResult) {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), result.Token)
			})
		},
	}
}

func NewSSHKeyCommand(service *app.Service) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ssh-key",
		Short: "Manage SSH keys",
	}
	cmd.AddCommand(
		newSSHKeyAddCommand(service),
		newSSHKeyListCommand(service),
		newSSHKeyDeleteCommand(service),
	)
	return cmd
}

func newSSHKeyAddCommand(service *app.Service) *cobra.Command {
	var title string

	command := &cobra.Command{
		Use:   "add [<key-file>]",
		Short: "Add an SSH key",
		Long: `Add an SSH public key to your Tangled account.

The key file defaults to ~/.ssh/id_ed25519.pub. Run "tg auth login" first.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotCreated); err != nil {
				return err
			}
			ctx := cmd.Context()

			keyPath := "~/.ssh/id_ed25519.pub"
			if len(args) == 1 {
				keyPath = args[0]
			}
			if strings.HasPrefix(keyPath, "~/") {
				home, err := os.UserHomeDir()
				if err != nil {
					return fmt.Errorf("resolve home directory: %w", err)
				}
				keyPath = filepath.Join(home, keyPath[2:])
			}

			//nolint:gosec // reads user-specified SSH public key file path
			keyBytes, err := os.ReadFile(keyPath)
			if err != nil {
				return fmt.Errorf("read key file %q: %w", keyPath, err)
			}
			key := strings.TrimSpace(string(keyBytes))
			if key == "" {
				return fmt.Errorf("key file %q is empty", keyPath)
			}

			keyTitle := title
			if keyTitle == "" {
				keyTitle = filepath.Base(keyPath)
			}

			result, err := service.AddSSHKey(ctx, keyTitle, key)
			if err != nil {
				return err
			}
			return termui.OutputStatus(cmd, result, func(added *backend.SSHKeyAddResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Added SSH key %q (%s)\n", added.Name, added.URI)
			})
		},
	}
	command.Flags().StringVarP(&title, "title", "t", "", "Title for the new key")
	return command
}

func newSSHKeyDeleteCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <record-key>",
		Short: "Delete an SSH key",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := termui.PreflightWriteTemplate(cmd, termui.SlotDeleted); err != nil {
				return err
			}
			ctx := cmd.Context()
			result, err := service.DeleteSSHKey(ctx, args[0])
			if err != nil {
				return err
			}
			termui.SetTemplateMeta(cmd, termui.TemplateMeta{WriteKind: "ssh key", WriteAction: "deleted"})
			return termui.OutputStatus(cmd, result, func(result *backend.DeletedRecordResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Deleted SSH key %s\n", result.Rkey)
			})
		},
	}
}

func newSSHKeyListCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "list [handle]",
		Short: "List an account's SSH keys",
		Long: `List SSH keys on a Tangled account.

Without a handle, tg lists keys on your account.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: termui.CompleteHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			handle, err := termui.ResolveHandleOrSelf(ctx, args, service)
			if err != nil {
				return err
			}
			result, err := service.ListSSHKeys(ctx, handle)
			if err != nil {
				return err
			}
			return termui.OutputWithMarkdownPaged(cmd, result, func(w io.Writer, result *backend.SSHKeyListResult) error {
				err := termui.RenderSSHKeyListMarkdown(w, result.Items)
				termui.RenderCommandRecordWarnings(cmd, result.Warnings)
				return err
			}, func(result *backend.SSHKeyListResult) {
				renderSSHKeyList(cmd.OutOrStdout(), result.Items)
				termui.RenderCommandRecordWarnings(cmd, result.Warnings)
			})
		},
	}
}

func renderSSHKeyList(writer io.Writer, items []backend.SSHKeyItem) {
	rows := make([][]string, 0, len(items))
	for _, key := range items {
		rows = append(rows, []string{key.Name, key.Key, termui.ShortDate(key.CreatedAt)})
	}
	termui.RenderTable(writer, []string{"NAME", "KEY", "ADDED"}, rows, "No SSH keys found.")
}

func NewSkillCommand(service *app.Service) *cobra.Command {
	command := &cobra.Command{
		Use:     "skill",
		Short:   "Print the agent skill for this version of tg",
		Long:    "Print the agent skill for this version of tg.\n\nThe skill teaches coding agents how to use tg. It ships inside the binary, so it always matches the version you have installed.",
		Example: "  tg skill show\n  tg skill path",
	}
	command.AddCommand(
		newSkillShowCommand(service),
		newSkillPathCommand(service),
	)
	return command
}

func newSkillShowCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Print the skill",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result := service.SkillShow(termui.Version)
			var writeErr error
			if err := termui.Output(cmd, result, func(r *backend.SkillShowResult) {
				_, writeErr = io.WriteString(cmd.OutOrStdout(), r.Content)
			}); err != nil {
				return err
			}
			if writeErr != nil {
				return fmt.Errorf("write skill: %w", writeErr)
			}
			return nil
		},
	}
}

func newSkillPathCommand(service *app.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Print the path to a copy of the skill on disk",
		Long:  "Print the path to a copy of the skill on disk.\n\nEach run writes the skill for this version of tg to the file, so the path always holds the current skill. Point your agent at the path, or link to it, and it gets the new skill when you upgrade.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := service.SkillPath(termui.Version)
			if err != nil {
				return err
			}
			var writeErr error
			if err := termui.Output(cmd, result, func(r *backend.SkillPathResult) {
				_, writeErr = fmt.Fprintln(cmd.OutOrStdout(), r.Path)
			}); err != nil {
				return err
			}
			if writeErr != nil {
				return fmt.Errorf("write skill path: %w", writeErr)
			}
			return nil
		},
	}
}
