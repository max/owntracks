// Package cmd defines the recorder CLI.
package cmd

import "github.com/spf13/cobra"

// NewRoot builds a fresh command tree. With no subcommand, recorder serves HTTP.
func NewRoot() *cobra.Command {
	root := &cobra.Command{
		Use:          "recorder",
		Short:        "OwnTracks HTTP recorder",
		Args:         cobra.NoArgs,
		RunE:         runServe,
		SilenceUsage: true,
	}
	root.AddCommand(newServe(), newUser())
	return root
}
