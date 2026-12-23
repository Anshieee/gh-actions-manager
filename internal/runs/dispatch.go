package runs

import (
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// maxFileRequests bounds the workflow files requested at the same time.
const maxFileRequests = 8

// dispatchWindow starts a workflow by hand: it asks for the workflow, the branch, and the inputs that the workflow's
// file on that branch has.
type dispatchWindow struct {
	v                *runsView
	finding          bool // the workflows are being looked for
	err              error
	defaultBranch    string
	workflows        []github.Workflow // those that can be started by hand
	fields           form              // the workflow, the branch, then the inputs
	workflow, branch *formField

	files        map[fileKey]*dispatchFile // by path and branch, kept while the window is open
	environments []string
	envsKnown    bool // they were asked for; there are none if they can't be listed

	target    fileKey           // the file the workflow and branch fields name
	shown     fileKey           // the file whose inputs the form has
	typed     map[string]string // what the user changed in the inputs, kept when the branch changes
	branchSeq int               // counts the changes of the branch: only the last one loads its inputs

	sending bool
	problem string // why the run can't start: a check that failed, or GitHub's answer
}

// dispatchFile is a workflow file on a branch, as far as starting it goes.
type dispatchFile struct {
	missing, trigger bool
	inputs           []dispatchInput
	err              error
}

type (
	dispatchFoundMsg struct {
		window        *dispatchWindow
		defaultBranch string
		workflows     []github.Workflow
		files         map[fileKey]*dispatchFile
		err           error
	}
	dispatchInputsMsg struct {
		window       *dispatchWindow
		key          fileKey
		file         *dispatchFile
		environments []string
		envsKnown    bool
	}
	// dispatchBranchMsg loads the inputs on the branch typed, if it hasn't changed since.
	dispatchBranchMsg struct {
		window *dispatchWindow
		seq    int
	}
	dispatchedMsg struct {
		window    *dispatchWindow
		name, ref string // of the workflow, and where it runs
		runID     int64
		err       error
	}
)

func (v *runsView) openDispatch() tea.Cmd {
	if !v.hasToken {
		v.status = "Running a workflow needs a token: run gh auth login, or pass --github-token"
		return nil
	}
	w := &dispatchWindow{v: v, finding: true, files: map[fileKey]*dispatchFile{}, typed: map[string]string{}}
	v.window = w
	api, repo := v.api, v.repo
	return func() tea.Msg { return findDispatchable(api, repo, w) }
}

// findDispatchable looks for the active workflows whose file on the default branch has a workflow_dispatch trigger.
func findDispatchable(api github.API, repo string, w *dispatchWindow) tea.Msg {
	msg := dispatchFoundMsg{window: w, files: map[fileKey]*dispatchFile{}}
	workflows, err := api.ListWorkflows(repo)
	if err != nil {
		msg.err = err
		return msg
	}
	if msg.defaultBranch, msg.err = api.DefaultBranch(repo); msg.err != nil {
		return msg
	}
	files := make([]*dispatchFile, len(workflows))
	slots := make(chan struct{}, maxFileRequests)
	var wg sync.WaitGroup
	for i, workflow := range workflows {
		if workflow.State != "active" || workflowFileName(workflow) == "" {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			files[i] = loadDispatchFile(api, repo, fileKey{workflow.Path, msg.defaultBranch})
		})
	}
	wg.Wait()
	var failure error
	for i, f := range files {
		switch {
		case f == nil:
		case f.err != nil:
			failure = f.err
		case f.trigger:
			msg.workflows = append(msg.workflows, workflows[i])
			msg.files[fileKey{workflows[i].Path, msg.defaultBranch}] = f
		}
	}
	if len(msg.workflows) == 0 {
		msg.err = failure // don't say there are none if some couldn't be read
	}
	return msg
}

func loadDispatchFile(api github.API, repo string, key fileKey) *dispatchFile {
	content, err := api.GetFileAt(repo, key.path, key.sha)
	switch {
	case errors.Is(err, github.ErrNotFound):
		return &dispatchFile{missing: true}
	case err != nil:
		return &dispatchFile{err: err}
	}
	inputs, trigger := parseDispatch(content)
	return &dispatchFile{trigger: trigger, inputs: inputs}
}

func (w *dispatchWindow) found(msg dispatchFoundMsg) tea.Cmd {
	if w.v.window != window(w) {
		return nil
	}
	w.finding, w.err, w.workflows, w.defaultBranch = false, msg.err, msg.workflows, msg.defaultBranch
	if len(w.workflows) == 0 {
		return nil
	}
	w.files = msg.files
	var choices []choice
	for _, workflow := range w.workflows {
		choices = append(choices, choice{workflow.Path, workflowLabel(workflow)})
	}
	run, _ := w.v.selectedRun()
	w.workflow = newListField("workflow", run.Path, choices)
	w.branch = newTextField("branch", w.defaultBranch, w.v.seen.branches)
	w.fields.fields = []*formField{w.workflow, w.branch}
	return tea.Batch(w.fields.focus(0), w.followTarget())
}

// followTarget makes the inputs those of the workflow and branch chosen, at once when the workflow changed, and once
// the branch has stayed the same for the view's debounce delay.
func (w *dispatchWindow) followTarget() tea.Cmd {
	target := fileKey{w.workflow.value(), strings.TrimSpace(w.branch.value())}
	if target == w.target {
		return nil
	}
	w.keepTyped()
	if target.path != w.target.path {
		w.typed = map[string]string{}
	}
	branchOnly := target.path == w.target.path
	w.target, w.problem = target, ""
	w.fields.fields, w.shown = w.fields.fields[:2], fileKey{}
	w.branchSeq++
	if branchOnly && w.v.debounce > 0 {
		msg := dispatchBranchMsg{window: w, seq: w.branchSeq}
		return tea.Tick(w.v.debounce, func(time.Time) tea.Msg { return msg })
	}
	return w.loadInputs()
}

// loadInputs shows the inputs of the target, fetching what isn't known of them yet.
func (w *dispatchWindow) loadInputs() tea.Cmd {
	key, file, envs, envsKnown := w.target, w.files[w.target], w.environments, w.envsKnown
	if key.sha == "" {
		return nil
	}
	if file != nil && (envsKnown || !file.needsEnvironments()) {
		w.showInputs(file)
		return nil
	}
	api, repo := w.v.api, w.v.repo
	return func() tea.Msg {
		if file == nil {
			file = loadDispatchFile(api, repo, key)
		}
		if !envsKnown && file.needsEnvironments() {
			envs, _ = api.ListEnvironments(repo) // without them, the input is a text
			envsKnown = true
		}
		return dispatchInputsMsg{window: w, key: key, file: file, environments: envs, envsKnown: envsKnown}
	}
}

func (f *dispatchFile) needsEnvironments() bool {
	for _, in := range f.inputs {
		if in.kind == "environment" {
			return true
		}
	}
	return false
}

func (w *dispatchWindow) inputsLoaded(msg dispatchInputsMsg) {
	w.files[msg.key] = msg.file
	if msg.envsKnown {
		w.environments, w.envsKnown = msg.environments, true
	}
	if msg.key == w.target {
		w.showInputs(msg.file)
	}
}

// showInputs adds a field per input to the form.
func (w *dispatchWindow) showInputs(file *dispatchFile) {
	w.fields.fields, w.shown = w.fields.fields[:2], w.target
	for i, in := range file.inputs {
		field := w.inputField(in)
		field.required, field.description, field.spaced = in.required, in.description, i == 0
		field.initial = field.value()
		if typed, ok := w.typed[in.name]; ok {
			field.setValue(typed)
		}
		w.fields.fields = append(w.fields.fields, field)
	}
}

func (w *dispatchWindow) inputField(in dispatchInput) *formField {
	options := in.options
	switch {
	case in.kind == "boolean":
		return &formField{name: in.name, kind: fieldCheck, checked: strings.EqualFold(in.value, "true")}
	case in.kind == "environment":
		options = w.environments
	case in.kind != "choice":
		options = nil
	}
	if len(options) == 0 {
		return newTextField(in.name, in.value, nil)
	}
	choices := make([]choice, len(options))
	for i, o := range options {
		choices[i] = choice{o, o}
	}
	return newListField(in.name, in.value, choices)
}

// keepTyped remembers the inputs the user changed, as another branch may have them too.
func (w *dispatchWindow) keepTyped() {
	for _, f := range w.fields.fields[2:] {
		if value := f.value(); value != f.initial {
			w.typed[f.name] = value
		} else {
			delete(w.typed, f.name)
		}
	}
}

func (w *dispatchWindow) title() string { return "Run workflow" }

func (w *dispatchWindow) form() *form {
	if len(w.fields.fields) == 0 {
		return nil
	}
	return &w.fields
}

func (w *dispatchWindow) keys() []string {
	if w.form() == nil {
		return []string{"esc close"}
	}
	return []string{"↑↓ field", "←→ choose", "space toggle", "enter run", "esc cancel"}
}

func (w *dispatchWindow) notice() string {
	switch {
	case w.finding:
		return styleFaint.Render("Finding the workflows that can be run by hand…")
	case w.err != nil:
		return styleRed.Render("Can't list the workflows: " + github.ErrorMessage(w.err))
	case w.form() == nil:
		return "No workflow of " + w.v.repo + " can be run by hand: none has a workflow_dispatch trigger on " +
			w.defaultBranch
	case w.sending:
		return styleFaint.Render("Starting " + w.selected().Name + " on " + w.target.sha + "…")
	case w.problem != "":
		return styleRed.Render(w.problem)
	case w.target.sha == "":
		return "Type a branch or a tag"
	case w.shown != w.target:
		return styleFaint.Render("Loading the inputs…")
	}
	name := path.Base(w.target.path)
	switch file := w.files[w.shown]; {
	case file.err != nil:
		return styleRed.Render("Can't read " + name + " on " + w.target.sha + ": " + github.ErrorMessage(file.err) +
			" · enter tries again")
	case file.missing:
		return name + " isn't on " + w.target.sha
	case !file.trigger:
		return name + " on " + w.target.sha + " has no workflow_dispatch trigger"
	}
	return ""
}

func (w *dispatchWindow) selected() github.Workflow { return w.workflows[w.workflow.index] }

func (w *dispatchWindow) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	switch {
	case w.sending:
		if key == "ctrl+c" {
			return tea.Quit
		}
		return nil
	case key == "esc" || key == "ctrl+c":
		w.v.window = nil
		return nil
	case w.form() == nil:
		return nil
	case key == "enter":
		return w.start()
	}
	return tea.Batch(w.fields.handleKey(msg), w.followTarget())
}

func (w *dispatchWindow) update(msg tea.Msg) tea.Cmd {
	if w.sending || w.form() == nil {
		return nil
	}
	return tea.Batch(w.fields.update(msg), w.followTarget())
}

// start checks the form and asks GitHub to start the run.
func (w *dispatchWindow) start() tea.Cmd {
	file := w.files[w.shown]
	switch {
	case w.shown != w.target || file == nil:
		return nil
	case file.err != nil:
		delete(w.files, w.shown)
		w.shown = fileKey{}
		return w.loadInputs()
	case !file.trigger:
		return nil
	}
	inputs := map[string]string{}
	for i, in := range file.inputs {
		field := w.fields.fields[2+i]
		value := field.value()
		switch {
		case field.kind != fieldText:
		case in.required && value == "":
			w.problem = in.name + " is required"
			return w.fields.focus(2 + i)
		case in.kind == "number" && value != "" && !isNumber(value):
			w.problem = in.name + " must be a number"
			return w.fields.focus(2 + i)
		}
		inputs[in.name] = value
	}
	w.sending, w.problem = true, ""
	workflow, ref := w.selected(), w.target.sha
	api, repo := w.v.api, w.v.repo
	return func() tea.Msg {
		runID, err := api.DispatchWorkflow(repo, workflow.ID, ref, inputs)
		return dispatchedMsg{window: w, name: workflow.Name, ref: ref, runID: runID, err: err}
	}
}

func isNumber(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return err == nil && !strings.ContainsAny(s, "xXpPnNiI_") // hexadecimal, NaN and Inf, 1_000
}

func (v *runsView) dispatched(msg dispatchedMsg) tea.Cmd {
	w := msg.window
	w.sending = false
	if msg.err != nil {
		w.problem = "Can't start " + msg.name + ": " + github.ErrorMessage(msg.err)
		if s := github.ErrorStatus(msg.err); s == http.StatusForbidden || s == http.StatusNotFound {
			w.problem += ". Starting a workflow needs write access to the repository's Actions (the repo scope for a " +
				"classic token)"
		}
		return nil
	}
	if v.window == window(w) {
		v.window = nil
	}
	v.status = "Started " + msg.name + " on " + msg.ref
	v.startedRun, v.startedStatus = msg.runID, v.status
	return v.loadRuns()
}

// selectStartedRun selects the run just started, once it is in the list.
func (v *runsView) selectStartedRun() {
	if v.startedRun == 0 {
		return
	}
	for i, r := range v.runs {
		if r.ID == v.startedRun {
			v.runList.index, v.startedRun = i, 0
			return
		}
	}
	if v.startedStatus != "" && v.filter != (github.RunFilter{}) {
		v.status = v.startedStatus + ": the filter may hide its run"
	}
	v.startedStatus = "" // say it once
}
