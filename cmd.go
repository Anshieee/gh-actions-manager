package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/cli/go-gh/v2/pkg/auth"
	"github.com/cli/go-gh/v2/pkg/browser"
	"github.com/spf13/cobra"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

const defaultCommitMsg = "chore(ci):update actions"

const tokenNotProvidedMsg = `GitHub connection token not provided.
You might not be able to make the changes to remote repositories, and you will hit API rate limits quickly.
You can provide it using the GH_TOKEN/GITHUB_TOKEN environment variables, the --github-token option,
or by logging in with "gh auth login".`

// app holds the global options and dependencies shared by all commands.
type app struct {
	stdout, stderr io.Writer
	color          styler // for stdout
	errColor       styler // for stderr
	log            *logger
	// interactive is set when stdin and stdout are a terminal, which the runs view needs.
	interactive bool

	verbose   int
	repoArg   string
	token     string
	majorOnly bool

	// resolveToken returns the token to use (flagToken when set) and the GitHub host it is for.
	resolveToken func(flagToken string) (token, host string)
	newAPI       func(token, host string) (github.API, error)

	apiOnce sync.Once
	api     github.API
	apiErr  error
	apiHost string // the GitHub host api is for
}

func newApp(stdout, stderr io.Writer, color, errColor bool) *app {
	return &app{
		stdout:       stdout,
		stderr:       stderr,
		color:        styler(color),
		errColor:     styler(errColor),
		log:          &logger{w: stderr, level: levelWarn, color: styler(errColor)},
		resolveToken: resolveToken,
		newAPI:       github.New,
	}
}

// resolveToken uses, in order: --github-token, GH_TOKEN/GITHUB_TOKEN, gh's config and `gh auth token`.
func resolveToken(flagToken string) (string, string) {
	host, _ := auth.DefaultHost()
	if flagToken != "" {
		return flagToken, host
	}
	token, _ := auth.TokenForHost(host)
	return token, host
}

// github returns the API client, creating it on first use so that local-only commands never need a token.
func (a *app) github() (github.API, error) {
	a.apiOnce.Do(func() {
		token, host := a.resolveToken(a.token)
		if token == "" {
			fmt.Fprintln(a.stderr, a.errColor.style(tokenNotProvidedMsg, yellow))
		}
		a.apiHost = host
		a.api, a.apiErr = a.newAPI(token, host)
	})
	return a.api, a.apiErr
}

func (a *app) execute(args []string) error {
	root := a.newRootCmd()
	root.SetArgs(args)
	return root.Execute()
}

type updateOptions struct {
	update    bool
	commitMsg string
}

func addUpdateFlags(cmd *cobra.Command, opts *updateOptions) {
	cmd.Flags().BoolVarP(&opts.update, "update", "u", false,
		"Update actions in workflows (remote repos: commit the changes, local repos: rewrite the files)")
	cmd.Flags().StringVar(&opts.commitMsg, "commit-msg", defaultCommitMsg, "Commit message, only used for remote repos")
}

func (a *app) newRootCmd() *cobra.Command {
	var updateOpts updateOptions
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
		PersistentPreRun: func(*cobra.Command, []string) {
			switch {
			case a.verbose >= 2:
				a.log.level = levelDebug
			case a.verbose == 1:
				a.log.level = levelInfo
			}
		},
		RunE: func(*cobra.Command, []string) error {
			err := a.runRuns(rootOpts)
			if errors.Is(err, errNoTerminal) {
				return errors.New("without a command, gh actions-manager opens the runs view, which needs a terminal; " +
					"to check actions for updates, run gh actions-manager update-actions")
			}
			return err
		},
	}
	root.SetOut(a.stdout)
	root.SetErr(a.stderr)
	root.SetVersionTemplate("gh actions-manager {{.Version}}\n")
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return fmt.Errorf("%w\nRun '%s --help' for usage", err, c.CommandPath())
	})

	flags := root.PersistentFlags()
	flags.CountVarP(&a.verbose, "verbose", "v", "Increase verbosity: -v shows progress, -vv debug details")
	flags.StringVar(&a.repoArg, "repo", ".", "Repository to analyze, a local directory or OWNER/REPO")
	flags.StringVar(&a.token, "github-token", "",
		`GitHub token to use. Defaults to GH_TOKEN or GITHUB_TOKEN, then to "gh auth token"`)
	flags.BoolVarP(&a.majorOnly, "major-only", "m", false,
		"Update major versions only, e.g., v1.2.3 will not be upgraded to v1.2.4 but to v2")
	addRunsFlags(root, &rootOpts)

	updateCmd := &cobra.Command{
		Use:   "update-actions",
		Short: "Show actions that have updates in repository workflows, and optionally update them",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return a.runUpdateActions(updateOpts) },
	}
	addUpdateFlags(updateCmd, &updateOpts)

	listActionsCmd := &cobra.Command{
		Use:   "list-actions WORKFLOW",
		Short: "List actions in a workflow",
		Long: `List actions in a workflow.

WORKFLOW is a path to the workflow file, or its file name in .github/workflows.`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return a.runListActions(args[0]) },
	}

	listWorkflowsCmd := &cobra.Command{
		Use:   "list-workflows",
		Short: "List workflows in repository",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return a.runListWorkflows() },
	}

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
		RunE: func(*cobra.Command, []string) error { return a.runRuns(runsOpts) },
	}
	addRunsFlags(runsCmd, &runsOpts)

	root.AddCommand(updateCmd, listActionsCmd, listWorkflowsCmd, runsCmd)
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

func (a *app) runRuns(opts runsOptions) error {
	if opts.limit < 1 {
		return fmt.Errorf("--limit must be at least 1, got %d", opts.limit)
	}
	if opts.interval < 0 {
		return fmt.Errorf("--interval can't be negative, got %s", opts.interval)
	}
	if !a.interactive {
		return errNoTerminal
	}
	gh, err := a.github()
	if err != nil {
		return err
	}
	repo, err := githubRepoName(a.repoArg, a.apiHost)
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

func (a *app) openRepo() (repository, error) {
	repo, err := openRepo(a.repoArg, a.github)
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(a.stderr, a.errColor.style("GitHub Actions CLI, scanning repo in "+repo.String(), green, bold))
	return repo, nil
}

// loadWorkflows reads and parses all workflows of a repository, skipping those that can't be read or parsed.
func (a *app) loadWorkflows(repo repository) ([]workflow, error) {
	paths, err := repo.WorkflowPaths()
	if err != nil {
		return nil, err
	}
	var workflows []workflow
	for _, p := range paths {
		content, err := repo.ReadWorkflow(p)
		if errors.Is(err, fs.ErrNotExist) {
			a.log.Warnf("Workflow %s not found in %s", p, repo)
			continue
		}
		if err != nil {
			return nil, err
		}
		name, uses, err := parseWorkflow(content)
		if err != nil {
			a.log.Warnf("Skipping %s, it is not a valid workflow: %v", p, err)
			continue
		}
		if name == "" {
			name = p
		}
		workflows = append(workflows, workflow{Path: p, Name: name, Uses: uses, Content: content})
	}
	return workflows, nil
}

func (a *app) runListWorkflows() error {
	repo, err := a.openRepo()
	if err != nil {
		return err
	}
	workflows, err := a.loadWorkflows(repo)
	if err != nil {
		return err
	}
	for _, wf := range workflows {
		fmt.Fprintf(a.stdout, "%s - %s\n", wf.Path, wf.Name)
	}
	return nil
}

func (a *app) runListActions(arg string) error {
	repo, err := a.openRepo()
	if err != nil {
		return err
	}
	p := repo.ResolveWorkflow(arg)
	content, err := repo.ReadWorkflow(p)
	if errors.Is(err, fs.ErrNotExist) {
		paths, _ := repo.WorkflowPaths()
		return fmt.Errorf("workflow %s not found in %s, possible values: %s", arg, repo, strings.Join(paths, ", "))
	}
	if err != nil {
		return err
	}
	_, uses, err := parseWorkflow(content)
	if err != nil {
		return fmt.Errorf("%s is not a valid workflow: %w", p, err)
	}
	for _, u := range uses {
		fmt.Fprintln(a.stdout, u)
	}
	return nil
}

func (a *app) runUpdateActions(opts updateOptions) error {
	repo, err := a.openRepo()
	if err != nil {
		return err
	}
	workflows, err := a.loadWorkflows(repo)
	if err != nil {
		return err
	}
	if len(workflows) == 0 {
		fmt.Fprintf(a.stderr, "No workflows found in %s\n", repo)
		return nil
	}
	a.log.Infof("Found %d workflows in %s", len(workflows), repo)

	var refs, names []string
	seenRefs, seenNames := make(map[string]bool), make(map[string]bool)
	for _, wf := range workflows {
		for _, u := range wf.Uses {
			if !isVersionedAction(u) || seenRefs[u] {
				continue
			}
			seenRefs[u] = true
			refs = append(refs, u)
			if name, _, _ := strings.Cut(u, "@"); !seenNames[name] {
				seenNames[name] = true
				names = append(names, name)
			}
		}
	}
	a.log.Infof("Found %d actions in workflows: %s", len(names), strings.Join(names, ", "))

	gh, err := a.github()
	if err != nil {
		return err
	}
	latest, err := newUpdater(gh, a.majorOnly, a.log).latestVersions(refs)
	if err != nil {
		return err
	}

	versions := make(map[string][]actionVersion, len(workflows))
	for _, wf := range workflows {
		for _, u := range wf.Uses {
			if !isVersionedAction(u) {
				continue
			}
			name, current, _ := strings.Cut(u, "@")
			versions[wf.Path] = append(versions[wf.Path], actionVersion{Name: name, Current: current, Latest: latest[u]})
		}
	}
	a.printVersions(workflows, versions)

	if !opts.update {
		return nil
	}
	updated := 0
	for _, wf := range workflows {
		newContent := []byte(applyUpdates(string(wf.Content), versions[wf.Path]))
		if bytes.Equal(newContent, wf.Content) {
			continue
		}
		if err := repo.WriteWorkflow(wf.Path, newContent, opts.commitMsg); err != nil {
			return fmt.Errorf("updating %s: %w", wf.Path, err)
		}
		updated++
		if repo.IsRemote() {
			fmt.Fprintln(a.stdout, a.color.style(fmt.Sprintf("Committed changes to workflow in %s:%s", repo, wf.Path), cyan))
		} else {
			fmt.Fprintln(a.stdout, a.color.style("Updated workflow in "+wf.Path, cyan))
		}
	}
	if updated == 0 {
		fmt.Fprintln(a.stdout, "All actions are up to date, nothing to update")
	}
	return nil
}

func (a *app) printVersions(workflows []workflow, versions map[string][]actionVersion) {
	nameWidth, versionWidth := 0, 0
	for _, actions := range versions {
		for _, v := range actions {
			nameWidth = max(nameWidth, len(v.Name))
			versionWidth = max(versionWidth, len(v.Current))
		}
	}
	for _, wf := range workflows {
		fmt.Fprintln(a.stdout, a.color.style(wf.Path+" (", brightBlue)+a.color.style(wf.Name, brightCyan)+
			a.color.style("):", brightBlue))
		for _, v := range versions[wf.Path] {
			line := fmt.Sprintf("\t%-*s %*s", nameWidth+5, v.Name, versionWidth+2, v.Current)
			if v.Latest != "" {
				color := cyan
				if major(v.Latest) != major(v.Current) {
					color = red
				}
				line += " ==> " + a.color.style(v.Latest, color)
			}
			fmt.Fprintln(a.stdout, line)
		}
	}
}

func major(version string) string {
	m, _, _ := strings.Cut(version, ".")
	return m
}
