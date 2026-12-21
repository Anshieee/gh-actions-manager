package main

import (
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/cli/go-gh/v2/pkg/browser"
	"github.com/spf13/cobra"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/cmdutil"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/workflows"
)

func execute(a *cmdutil.App, args []string) error {
	root := newRootCmd(a)
	root.SetArgs(args)
	return root.Execute()
}

func newRootCmd(a *cmdutil.App) *cobra.Command {
	var rootOpts, runsOpts runsOptions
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
			err := runRuns(a, rootOpts)
			if errors.Is(err, errNoTerminal) {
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
	addRunsFlags(root, &rootOpts)

	runsCmd := &cobra.Command{
		Use:   "runs",
		Short: "Browse workflow runs, their jobs and logs",
		Long: `Browse a repository's latest workflow runs, the jobs of a run and the log of a job, in a full-screen view
that refreshes by itself. Press ? in the view for its keys.

The repository is --repo: OWNER/REPO, or a local clone, whose remotes say which GitHub repository it is.`,
		Example: `  gh actions-manager runs
  gh actions-manager runs --branch main --workflow ci.yml
  gh actions-manager --repo cli/cli runs --status failure`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return runRuns(a, runsOpts) },
	}
	addRunsFlags(runsCmd, &runsOpts)

	root.AddCommand(workflows.NewCmds(a)...)
	root.AddCommand(runsCmd)
	return root
}

type runsOptions struct {
	filter   github.RunFilter
	limit    int
	interval time.Duration
}

func addRunsFlags(cmd *cobra.Command, opts *runsOptions) {
	flags := cmd.Flags()
	flags.StringVarP(&opts.filter.Branch, "branch", "b", "", "Show the runs of a branch")
	flags.StringVarP(&opts.filter.Workflow, "workflow", "w", "", "Show the runs of a workflow, by file name (ci.yml) or ID")
	flags.StringVarP(&opts.filter.Event, "event", "e", "", "Show the runs triggered by an event, e.g. push")
	flags.StringVarP(&opts.filter.Status, "status", "s", "",
		"Show the runs with a status or conclusion, e.g. in_progress or failure")
	flags.StringVar(&opts.filter.Actor, "actor", "", "Show the runs started by a user")
	flags.IntVarP(&opts.limit, "limit", "L", 50, "Number of runs to show")
	flags.DurationVar(&opts.interval, "interval", 30*time.Second, "Time between refreshes, 0 to turn them off")
}

// errNoTerminal is the error of the runs view without a terminal.
var errNoTerminal = errors.New("the runs view needs a terminal; in scripts, use gh run list and gh run view")

func runRuns(a *cmdutil.App, opts runsOptions) error {
	if opts.limit < 1 {
		return fmt.Errorf("--limit must be at least 1, got %d", opts.limit)
	}
	if opts.interval < 0 {
		return fmt.Errorf("--interval can't be negative, got %s", opts.interval)
	}
	if !a.Interactive {
		return errNoTerminal
	}
	gh, err := a.GitHub()
	if err != nil {
		return err
	}
	repo, err := githubRepoName(a.RepoArg, a.APIHost())
	if err != nil {
		return err
	}
	if err := gh.CheckRepo(repo); errors.Is(err, github.ErrNotFound) {
		return fmt.Errorf("repository %s not found, or the token can't access it", repo)
	} else if err != nil {
		return err
	}
	// The API takes a workflow's file name, not its path.
	opts.filter.Workflow = path.Base(strings.ReplaceAll(opts.filter.Workflow, "\\", "/"))
	if opts.filter.Workflow == "." {
		opts.filter.Workflow = ""
	}
	view := newRunsView(gh, repo, runsViewOptions{
		filter:   opts.filter,
		limit:    opts.limit,
		interval: opts.interval,
		debounce: 150 * time.Millisecond,
		openURL:  browser.New("", io.Discard, io.Discard).Browse,
	})
	_, err = tea.NewProgram(view).Run()
	return err
}
