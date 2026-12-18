package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

func newSSHKeyAddCommand(service *app.Service) *cobra.Command {
	var title string

	command := &cobra.Command{
		Use:   "add [<key-file>]",
		Short: "Add an SSH key",
		Long: `Add an SSH public key to your Tangled account.

The key file defaults to ~/.ssh/id_ed25519.pub. Run "tg auth login" first.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := preflightWriteTemplate(cmd, slotCreated); err != nil {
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
			return outputStatus(cmd, result, func(added *app.SSHKeyAddResult) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Added SSH key %q (%s)\n", added.Name, added.URI)
			})
		},
	}
	command.Flags().StringVarP(&title, "title", "t", "", "Title for the new key")
	return command
}
