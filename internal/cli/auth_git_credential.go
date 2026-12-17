package cli

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newAuthGitCredentialCommand(service *app.Service) *cobra.Command {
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
