// Package runs holds the runs command: a full-screen view of a repository's workflow runs, the jobs of a run and
// the log of a job, with the log's parsing and the repository's name from its git remotes.
package runs

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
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

The repository is --repo: OWNER/REPO, or a local clone, whose remotes say which GitHub repository it is. In a folder
that isn't in a git repository, the view shows one of the clones in its sub-folders, and p lists the others.`,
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
	clones, stopped, err := repositories(a.RepoArg, a.APIHost())
	if err != nil {
		return err
	}
	if len(clones) == 1 { // several say it in their own views, so that opening many doesn't wait
		if err := gh.CheckRepo(clones[0].repo); errors.Is(err, github.ErrNotFound) {
			return fmt.Errorf("repository %s not found, or the token can't access it", clones[0].repo)
		} else if err != nil {
			return err
		}
	}
	// The API takes a workflow's file name, not its path.
	opts.filter.Workflow = path.Base(strings.ReplaceAll(opts.filter.Workflow, "\\", "/"))
	if opts.filter.Workflow == "." {
		opts.filter.Workflow = ""
	}
	view, first := newView(gh, clones, runsViewOptions{
		filter:   opts.filter,
		limit:    opts.limit,
		interval: opts.interval,
		debounce: 150 * time.Millisecond,

		downloadDir: ".",
		hasToken:    a.HasToken(),
	})
	if stopped {
		first.status = "Stopped looking after 5,000 folders: some repositories may be missing"
	}
	defer first.downloads.stop()
	_, err = tea.NewProgram(view).Run()
	return err
}

// newView returns the runs view of a repository, or one that switches between several, and the first one's own view.
func newView(gh github.API, clones []clone, opts runsViewOptions) (tea.Model, *runsView) {
	if len(clones) == 1 {
		view := newRunsView(gh, clones[0].repo, opts)
		return view, view
	}
	several := newReposView(gh, clones, opts)
	return several, several.repos[0].view
}

// repositories returns the repository arg names, as githubRepoName does, or when arg is a folder outside any git
// repository, those cloned in its sub-folders. stopped is set if there may be more.
func repositories(arg, host string) (clones []clone, stopped bool, err error) {
	repo, err := githubRepoName(arg, host)
	var outside *notInCloneError
	if !errors.As(err, &outside) {
		return []clone{{repo: repo}}, false, err
	}
	clones, stopped, err = findClones(outside.dir, host, maxFolders)
	if err != nil {
		return nil, false, err
	}
	if len(clones) == 0 {
		err = fmt.Errorf("no GitHub repository in %s or in its sub-folders, %d levels down: use --repo OWNER/REPO",
			outside.dir, cloneDepth)
		if stopped {
			err = fmt.Errorf("%w (stopped looking after 5,000 folders)", err)
		}
	}
	return clones, stopped, err
}
