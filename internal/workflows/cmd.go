// Package workflows holds the commands about workflow files, update-actions, list-actions and list-workflows, with
// what they share: workflow parsing, the updater, and access to local and remote repositories.
package workflows

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/cmdutil"
)

const defaultCommitMsg = "chore(ci):update actions"

type updateOptions struct {
	update    bool
	check     bool
	commitMsg string
}

func addUpdateFlags(cmd *cobra.Command, opts *updateOptions) {
	cmd.Flags().BoolVarP(&opts.update, "update", "u", false,
		"Update actions in workflows (remote repos: commit the changes, local repos: rewrite the files)")
	cmd.Flags().BoolVar(&opts.check, "check", false, "Exit with status 1 if any updates are available, without writing changes")
	cmd.MarkFlagsMutuallyExclusive("check", "update")
	cmd.Flags().StringVar(&opts.commitMsg, "commit-msg", defaultCommitMsg, "Commit message, only used for remote repos")
}

// NewCmds returns the commands about workflow files: update-actions, list-actions and list-workflows.
func NewCmds(a *cmdutil.App) []*cobra.Command {
	var updateOpts updateOptions
	updateCmd := &cobra.Command{
		Use:   "update-actions",
		Short: "Show actions that have updates in repository workflows, and optionally update them",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return runUpdateActions(a, updateOpts) },
	}
	addUpdateFlags(updateCmd, &updateOpts)

	listActionsCmd := &cobra.Command{
		Use:   "list-actions WORKFLOW",
		Short: "List actions in a workflow",
		Long: `List actions in a workflow.

WORKFLOW is a path to the workflow file, or its file name in .github/workflows.`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return runListActions(a, args[0]) },
	}

	listWorkflowsCmd := &cobra.Command{
		Use:   "list-workflows",
		Short: "List workflows in repository",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return runListWorkflows(a) },
	}
	return []*cobra.Command{updateCmd, listActionsCmd, listWorkflowsCmd}
}

func openRepoArg(a *cmdutil.App) (repository, error) {
	repo, err := openRepo(a.RepoArg, a.GitHub)
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(a.Stderr,
		a.ErrColor.Style("GitHub Actions CLI, scanning repo in "+repo.String(), cmdutil.Green, cmdutil.Bold))
	return repo, nil
}

// loadWorkflows reads and parses all workflows of a repository, skipping those that can't be read or parsed.
func loadWorkflows(a *cmdutil.App, repo repository) ([]workflow, error) {
	paths, err := repo.WorkflowPaths()
	if err != nil {
		return nil, err
	}
	var workflows []workflow
	for _, p := range paths {
		content, err := repo.ReadWorkflow(p)
		if errors.Is(err, fs.ErrNotExist) {
			a.Log.Warnf("Workflow %s not found in %s", p, repo)
			continue
		}
		if err != nil {
			return nil, err
		}
		name, uses, err := parseWorkflow(content)
		if err != nil {
			a.Log.Warnf("Skipping %s, it is not a valid workflow: %v", p, err)
			continue
		}
		if name == "" {
			name = p
		}
		workflows = append(workflows, workflow{Path: p, Name: name, Uses: uses, Content: content})
	}
	return workflows, nil
}

func runListWorkflows(a *cmdutil.App) error {
	repo, err := openRepoArg(a)
	if err != nil {
		return err
	}
	workflows, err := loadWorkflows(a, repo)
	if err != nil {
		return err
	}
	for _, wf := range workflows {
		fmt.Fprintf(a.Stdout, "%s - %s\n", cmdutil.Printable(wf.Path), cmdutil.Printable(wf.Name))
	}
	return nil
}

func runListActions(a *cmdutil.App, arg string) error {
	repo, err := openRepoArg(a)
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
		fmt.Fprintln(a.Stdout, cmdutil.Printable(u))
	}
	return nil
}

func runUpdateActions(a *cmdutil.App, opts updateOptions) error {
	repo, err := openRepoArg(a)
	if err != nil {
		return err
	}
	workflows, err := loadWorkflows(a, repo)
	if err != nil {
		return err
	}
	if len(workflows) == 0 {
		fmt.Fprintf(a.Stderr, "No workflows found in %s\n", repo)
		return nil
	}
	a.Log.Infof("Found %d workflows in %s", len(workflows), repo)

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
	a.Log.Infof("Found %d actions in workflows: %s", len(names), strings.Join(names, ", "))

	gh, err := a.GitHub()
	if err != nil {
		return err
	}
	updater := newUpdater(gh, a.MajorOnly, a.Log)
	latest, err := updater.latestVersions(refs)
	if err != nil {
		return err
	}

	versions := make(map[string][]actionVersion, len(workflows))
	hasUpdates := false
	for _, wf := range workflows {
		for _, u := range wf.Uses {
			if !isVersionedAction(u) {
				continue
			}
			v, err := updater.version(u, latest[u])
			if err != nil {
				return err
			}
			versions[wf.Path] = append(versions[wf.Path], v)
			hasUpdates = hasUpdates || v.Latest != ""
		}
	}
	printVersions(a, workflows, versions)

	if opts.check && hasUpdates {
		return errors.New("action updates are available")
	}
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
			msg := fmt.Sprintf("Committed changes to workflow in %s:%s", repo, wf.Path)
			fmt.Fprintln(a.Stdout, a.Color.Style(msg, cmdutil.Cyan))
		} else {
			fmt.Fprintln(a.Stdout, a.Color.Style("Updated workflow in "+wf.Path, cmdutil.Cyan))
		}
	}
	if updated == 0 {
		fmt.Fprintln(a.Stdout, "All actions are up to date, nothing to update")
	}
	return nil
}

func printVersions(a *cmdutil.App, workflows []workflow, versions map[string][]actionVersion) {
	nameWidth, versionWidth := 0, 0
	for _, actions := range versions {
		for _, v := range actions {
			nameWidth = max(nameWidth, len(v.Name))
			versionWidth = max(versionWidth, len(v.Current))
		}
	}
	for _, wf := range workflows {
		path, name := cmdutil.Printable(wf.Path), cmdutil.Printable(wf.Name)
		fmt.Fprintln(a.Stdout, a.Color.Style(path+" (", cmdutil.BrightBlue)+a.Color.Style(name, cmdutil.BrightCyan)+
			a.Color.Style("):", cmdutil.BrightBlue))
		for _, v := range versions[wf.Path] {
			line := cmdutil.Printable(fmt.Sprintf("%-*s %*s", nameWidth+5, v.Name, versionWidth+2, v.Current))
			if v.Latest != "" {
				color := cmdutil.Cyan
				if major(v.Latest) != major(v.Current) {
					color = cmdutil.Red
				}
				line += " ==> " + a.Color.Style(v.Latest, color)
			}
			fmt.Fprintln(a.Stdout, "\t"+line)
		}
	}
}

func major(version string) string {
	m, _, _ := strings.Cut(version, ".")
	return m
}
