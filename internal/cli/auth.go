package cli

import (
	"errors"
	"fmt"

	"github.com/mittwald/cli-kit/notice"
	"github.com/mittwald/cli-kit/secret"
	"github.com/spf13/cobra"
)

func (a *app) authCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Store, check or remove the access token",
	}
	cmd.AddCommand(a.authLoginCommand(), a.authStatusCommand(), a.authLogoutCommand())
	return cmd
}

func (a *app) authLoginCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Ask for a personal access token, check it and store it in the keyring",
		Long: `Ask for a personal access token, check it with the API and store it in the
keyring, or in a file only you can read where there is no keyring.

The token is asked for at the terminal, or read from --token-file or a pipe.
Create one at https://app.ynab.com/settings/developer.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := a.tokenResolver()
			r.IgnoreStore = true
			r.Env = ""
			r.StdinBusy = false // login reads nothing else from stdin
			token, _, err := r.Resolve()
			if err != nil {
				return err
			}
			user, err := a.newClient(token).GetUser(a.ctx)
			if err != nil {
				return fmt.Errorf("the token was not accepted: %w", err)
			}
			if err := r.Save(token); err != nil {
				return fmt.Errorf("store the token: %w", err)
			}
			notice.Successf("Token of user %s stored", user.ID)
			return nil
		},
	}
}

func (a *app) authStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show where the access token comes from and whether the API accepts it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := a.tokenResolver()
			lookup := r.Lookup
			if a.tokenFile == "-" {
				lookup = r.Resolve // Lookup leaves stdin unread
			}
			token, source, err := lookup()
			if err != nil {
				if errors.Is(err, secret.ErrNotFound) {
					return fmt.Errorf("no access token: set %s or run 'ynab auth login'", envToken)
				}
				return err
			}
			from := map[secret.Source]string{
				secret.SourceFile:  "--token-file",
				secret.SourceStdin: "stdin",
				secret.SourceEnv:   envToken,
				secret.SourceStore: "keyring",
			}[source]
			user, err := a.newClient(token).GetUser(a.ctx)
			if err != nil {
				return fmt.Errorf("token from %s: %w", from, err)
			}
			notice.Successf("Token from %s is valid for user %s", from, user.ID)
			return nil
		},
	}
}

func (a *app) authLogoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove the stored access token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := a.tokenResolver()
			if err := r.Store.Delete(r.Account); err != nil {
				if errors.Is(err, secret.ErrNotFound) {
					notice.Infof("No token was stored")
					return nil
				}
				return err
			}
			notice.Successf("Stored token removed")
			return nil
		},
	}
}
