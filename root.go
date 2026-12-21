package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/cmdutil"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/runs"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/workflows"
)

// execute runs the command line args, which leave out the program name.
func execute(a *cmdutil.App, args []string) error {
	root := newRootCmd(a)
	root.SetArgs(args)
	return root.Execute()
}

// newRootCmd returns the root command, gh actions-manager, with every feature's commands under it.
func newRootCmd(a *cmdutil.App) *cobra.Command {
	var rootOpts runs.Options
	root := &cobra.Command{
		Use:   "actions-manager",
		Short: "Browse workflow runs and their logs, and update outdated actions in GitHub Actions workflows",
		Long: `Browse a repository's workflow runs, their jobs and logs, and find and update outdated actions in GitHub
Actions workflows, in a local clone or a remote repository.

Without a command, the runs view opens, as with runs, and takes its flags.`,
		Annotations:   map[string]string{cobra.CommandDisplayNameAnnotation: "gh actions-manager"},
		Version:       buildVersion(),
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(*cobra.Command, []string) error {
			err := runs.Run(a, rootOpts)
			if errors.Is(err, runs.ErrNoTerminal) {
				return errors.New("without a command, gh actions-manager opens the runs view, which needs a terminal; " +
					"to check actions for updates, run gh actions-manager update-actions")
			}
			return err
		},
	}
	root.SetOut(a.Stdout)
	root.SetErr(a.Stderr)
	root.SetVersionTemplate("gh actions-manager {{.Version}}\n")
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return fmt.Errorf("%w\nRun '%s --help' for usage", err, c.CommandPath())
	})

	a.AddGlobalFlags(root)
	runs.AddFlags(root, &rootOpts)

	root.AddCommand(workflows.NewCmds(a)...)
	root.AddCommand(runs.NewCmd(a))
	return root
}
