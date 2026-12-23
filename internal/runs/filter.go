package runs

import (
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// runStatuses are the statuses and conclusions GitHub filters runs by, those most looked for first.
var runStatuses = []string{"failure", "success", "in_progress", "queued", "waiting", "action_required", "cancelled",
	"timed_out", "skipped", "completed", "neutral", "stale", "requested", "pending"}

// seenValues are the values met in the runs loaded so far, which complete the text fields.
type seenValues struct{ branches, users, events []string }

func (s *seenValues) add(runs []github.WorkflowRun) {
	for _, r := range runs {
		for _, v := range []struct {
			list  *[]string
			value string
		}{{&s.branches, r.HeadBranch}, {&s.users, r.Actor.Login}, {&s.events, r.Event}} {
			if v.value != "" && !slices.Contains(*v.list, v.value) {
				*v.list = append(*v.list, v.value)
			}
		}
	}
}

// filterWindow edits the filter of the runs.
type filterWindow struct {
	v                                     *runsView
	fields                                form
	workflow, branch, user, event, status *formField
	err                                   error // why the workflows can't be listed
}

type workflowsMsg struct {
	window    *filterWindow
	workflows []github.Workflow
	err       error
}

func (v *runsView) openFilter() tea.Cmd {
	current := v.filter
	w := &filterWindow{
		v:        v,
		workflow: newListField("workflow", current.Workflow, v.workflowChoices(nil)),
		branch:   newTextField("branch", current.Branch, v.seen.branches),
		user:     newTextField("user", current.Actor, v.seen.users),
		event:    newTextField("event", current.Event, v.seen.events),
	}
	w.workflow.loading = true
	statuses := []choice{{"", "any"}}
	if current.Status != "" && !slices.Contains(runStatuses, current.Status) {
		statuses = append(statuses, choice{current.Status, current.Status})
	}
	for _, s := range runStatuses {
		statuses = append(statuses, choice{s, s})
	}
	w.status = newListField("status", current.Status, statuses)
	w.fields.fields = []*formField{w.workflow, w.branch, w.user, w.event, w.status}
	v.window = w
	api, repo := v.api, v.repo
	return tea.Batch(w.fields.focus(0), func() tea.Msg {
		workflows, err := api.ListWorkflows(repo)
		return workflowsMsg{window: w, workflows: workflows, err: err}
	})
}

// workflowChoices lists any workflow, then workflows. The one the filter names keeps the value it has there, a file
// name or an ID, so that choosing it again changes nothing; it is listed even if it isn't one of them.
func (v *runsView) workflowChoices(workflows []github.Workflow) []choice {
	choices := []choice{{"", "any"}}
	current, found := v.filter.Workflow, false
	for _, w := range workflows {
		c := choice{strconv.FormatInt(w.ID, 10), workflowLabel(w)}
		if current != "" && (current == c.value || current == workflowFileName(w)) {
			c.value, found = current, true
		}
		choices = append(choices, c)
	}
	if current != "" && !found {
		choices = slices.Insert(choices, 1, choice{current, v.workflowName(current)})
	}
	return choices
}

// workflowFileName returns the name of a workflow's file, "" for the workflows GitHub manages, which have none.
func workflowFileName(w github.Workflow) string {
	if !strings.HasPrefix(w.Path, workflowsDir) {
		return ""
	}
	return path.Base(w.Path)
}

func workflowLabel(w github.Workflow) string {
	label := w.Name
	if file := workflowFileName(w); file != "" {
		label += " (" + file + ")"
	}
	if w.State != "" && w.State != "active" {
		state, _, _ := strings.Cut(w.State, "_")
		label += " (" + state + ")"
	}
	return label
}

// workflowName returns how the header names the workflow the runs are filtered by: its file, else its name.
func (v *runsView) workflowName(value string) string {
	if name := v.workflowNames[value]; name != "" {
		return name
	}
	return value
}

func (v *runsView) workflowsLoaded(msg workflowsMsg) {
	for _, w := range msg.workflows {
		name := workflowFileName(w)
		if name == "" {
			name = w.Name
		}
		v.workflowNames[strconv.FormatInt(w.ID, 10)] = name
	}
	w := msg.window
	if v.window != window(w) {
		return
	}
	w.workflow.loading, w.err = false, msg.err
	if msg.err == nil {
		w.workflow.setChoices(v.workflowChoices(msg.workflows), w.workflow.value())
	}
}

func (w *filterWindow) title() string { return "Filter runs" }
func (w *filterWindow) form() *form   { return &w.fields }

func (w *filterWindow) update(msg tea.Msg) tea.Cmd { return w.fields.update(msg) }

func (w *filterWindow) notice() string {
	if w.err == nil {
		return ""
	}
	return styleRed.Render("Can't list the workflows: " + github.ErrorMessage(w.err))
}

func (w *filterWindow) keys() []string {
	return []string{"↑↓ field", "←→ choose", "tab complete", "enter apply", "ctrl+x clear all", "esc cancel"}
}

func (w *filterWindow) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "ctrl+c":
		w.v.window = nil
		return nil
	case "ctrl+x":
		for _, f := range w.fields.fields {
			f.index = 0
			f.input.Reset()
		}
		return nil
	case "enter":
		w.v.window = nil
		return w.v.applyFilter(github.RunFilter{
			Workflow: w.workflow.value(),
			Branch:   strings.TrimSpace(w.branch.value()),
			Actor:    strings.TrimSpace(w.user.value()),
			Event:    strings.TrimSpace(w.event.value()),
			Status:   w.status.value(),
		})
	}
	return w.fields.handleKey(msg)
}

// applyFilter empties the panes and loads the runs that match filter, if it differs from the current one.
func (v *runsView) applyFilter(filter github.RunFilter) tea.Cmd {
	if filter == v.filter {
		return nil
	}
	v.filter, v.startedRun = filter, 0
	v.runs, v.runsLoaded, v.runsErr, v.runList = nil, false, nil, listCursor{}
	v.clearJobs()
	return v.loadRuns()
}

// runsErrorText explains why the runs couldn't be loaded.
func (v *runsView) runsErrorText() string {
	switch {
	case !errors.Is(v.runsErr, github.ErrNotFound):
		return v.runsErr.Error()
	case v.filter.Workflow != "":
		return "Workflow " + v.workflowName(v.filter.Workflow) + " not found in " + v.repo +
			", or the token can't access it"
	default:
		return "Repository " + v.repo + " not found, or the token can't access it"
	}
}
