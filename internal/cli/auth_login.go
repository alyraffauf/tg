package cli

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
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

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
		ValidArgsFunction: completeHandleArgAt(service, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightSlottedTemplate(cmd, slotAuthStatus, "Login"); err != nil {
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
	opts := app.LoginOptions{
		UseInsecureFileStore: flags.useInsecureFileStore,
		NoSwitch:             flags.noSwitch,
	}
	did, err := service.LoginWithPasswordWithFactor(cmd.Context(), identifier, password, flags.authFactorToken, opts)
	if errors.Is(err, app.ErrAuthFactorTokenRequired) && strings.TrimSpace(flags.authFactorToken) == "" {
		if flags.passwordStdin || !canPrompt(cmd) {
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
	if uiSettingsFromCommand(cmd).Interactive == interactiveNever {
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

	opts := app.LoginOptions{
		UseInsecureFileStore: flags.useInsecureFileStore,
		NoSwitch:             flags.noSwitch,
	}
	loginURL, err := service.StartLogin(ctx, identifier, opts)
	if err != nil {
		service.CancelLogin()
		return err
	}
	defer service.CancelLogin()

	transient := newTransientOutput(loginProgressWriter(cmd))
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
	if mode, err := resolveOutputMode(cmd); err == nil && mode.kind != outputHuman {
		return cmd.ErrOrStderr()
	}
	return cmd.OutOrStdout()
}

func waitForOAuthLogin(
	ctx context.Context,
	cmd *cobra.Command,
	serverAddr, loginURL string,
	noBrowser bool,
	transient *transientOutput,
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
		go readManualOAuthCallback(transient.CountEcho(cmd.InOrStdin()), promptOut, "http://"+serverAddr+oauthCallbackPath, manualCallback)
	}
	// Offer the paste prompt up front when --no-browser is set, or over SSH on
	// a terminal where a browser on the user's own machine cannot reach the
	// callback server on this host.
	if noBrowser || (isSSHSession() && canPrompt(cmd)) {
		_, _ = fmt.Fprintln(promptOut, "If the page fails to load after authorizing, copy the full URL from your browser's address bar and paste it here.")
		promptForCallback()
	}

	for {
		select {
		case browserErr := <-browserResult:
			browserResult = nil
			if browserErr != nil && !prompting {
				if !canPrompt(cmd) {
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
	return renderAuthLoginOutput(cmd, verifiedDID)
}

// writeLoginURL prints the OAuth login URL, announcing the browser launch
// unless noBrowser is set.
func writeLoginURL(out *transientOutput, loginURL string, noBrowser bool) {
	if noBrowser {
		_, _ = fmt.Fprintf(out, "Visit this URL to complete login:\n%s\n", renderHyperlink(out.theme, loginURL))
		return
	}
	_, _ = fmt.Fprintf(out, "Opening browser to complete login...\nIf it doesn't open, visit this URL:\n%s\n", renderHyperlink(out.theme, loginURL))
}

// isSSHSession reports whether tg runs in a shell reached over SSH.
func isSSHSession() bool {
	for _, name := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if value, ok := lookupEnv(name); ok && value != "" {
			return true
		}
	}
	return false
}

func renderAuthLoginOutput(cmd *cobra.Command, did string) error {
	result := &app.AuthStatusResult{
		Authenticated: true,
		Status:        "authenticated",
		DID:           did,
	}
	return outputWithMarkdown(cmd, result, func(w io.Writer, res *app.AuthStatusResult) error {
		return renderMarkdownFields(w, "Logged in", []detailField{{"DID", markdownCode(res.DID)}})
	}, func(res *app.AuthStatusResult) {
		if isQuiet(cmd) {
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

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", oauthCallbackHost+":0")
	if err != nil {
		return nil, nil, fmt.Errorf("bind callback listener: %w", err)
	}

	// Register the actual bound port as the OAuth redirect URI before starting
	// the login flow. RFC 8252 loopback redirects allow any port; binding an
	// ephemeral one avoids clashes with other local services.
	callbackURL := "http://" + listener.Addr().String() + oauthCallbackPath
	service.SetOAuthCallbackURL(callbackURL)

	serveMux := http.NewServeMux()
	serveMux.HandleFunc(oauthCallbackPath, func(w http.ResponseWriter, r *http.Request) {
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
