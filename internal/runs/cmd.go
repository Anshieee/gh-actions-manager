// Package runs holds the runs command: a full-screen view of a repository's workflow runs, the jobs of a run and
// the log of a job, with the log's parsing and the repository's name from its git remotes.
package runs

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
)

// NewCmd returns the runs command.
func NewCmd(a *cmdutil.App) *cobra.Command {
	var runsOpts Options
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
		RunE: func(*cobra.Command, []string) error { return Run(a, runsOpts) },
	}
	AddFlags(runsCmd, &runsOpts)
	return runsCmd
}

// Options are the runs command's flags, which the root command takes too.
type Options struct {
	filter   github.RunFilter
	limit    int
	interval time.Duration
}

// AddFlags adds the runs command's flags to cmd, setting opts.
func AddFlags(cmd *cobra.Command, opts *Options) {
	flags := cmd.Flags()
	flags.StringVarP(&opts.filter.Branch, "branch", "b", "", "Show the runs of a branch")
	flags.StringVarP(&opts.filter.Workflow, "workflow", "w", "",
		"Show the runs of a workflow, by file name (ci.yml) or ID")
	flags.StringVarP(&opts.filter.Event, "event", "e", "", "Show the runs triggered by an event, e.g. push")
	flags.StringVarP(&opts.filter.Status, "status", "s", "",
		"Show the runs with a status or conclusion, e.g. in_progress or failure")
	flags.StringVar(&opts.filter.Actor, "actor", "", "Show the runs started by a user")
	flags.IntVarP(&opts.limit, "limit", "L", 50, "Number of runs to show")
	flags.DurationVar(&opts.interval, "interval", 30*time.Second, "Time between refreshes, 0 to turn them off")
}

// ErrNoTerminal is the error of the runs view without a terminal.
var ErrNoTerminal = errors.New("the runs view needs a terminal; in scripts, use gh run list and gh run view")

// Run opens the runs view of the repository --repo names, until the user quits.
func Run(a *cmdutil.App, opts Options) error {
	if opts.limit < 1 {
		return fmt.Errorf("--limit must be at least 1, got %d", opts.limit)
	}
	if opts.interval < 0 {
		return fmt.Errorf("--interval can't be negative, got %s", opts.interval)
	}
	if !a.Interactive {
		return ErrNoTerminal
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
