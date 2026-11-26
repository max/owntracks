package cmd

import (
	"fmt"

	"github.com/max/owntracks/recorder/internal/recorder"
	"github.com/spf13/cobra"
)

func newUser() *cobra.Command {
	user := &cobra.Command{Use: "user", Short: "Manage logins using DATABASE_URL"}
	user.AddCommand(
		tokenCommand("create USERNAME", "Create a user and print their token once", false),
		tokenCommand("rotate USERNAME", "Replace an existing user's token and print the new token once", true),
	)
	return user
}

func tokenCommand(use, short string, rotate bool) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			token, err := recorder.IssueToken(cmd.Context(), args[0], rotate)
			if err != nil {
				return err
			}

			_, err = fmt.Fprintln(cmd.OutOrStdout(), token)
			return err
		},
	}
}
