package runs

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/cli/go-gh/v2/pkg/api"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github/githubtest"
)

const deployFile = `name: Deploy
on:
  push:
  workflow_dispatch:
    inputs:
      environment:
        description: |
          Where to deploy
          a second line
        type: environment
        default: staging
        required: true
      version:
        description: The version to release
        required: true
      count: {type: number, default: 3}
      dry-run: {type: boolean, default: "true"}
      force: {type: boolean}
      level:
        type: choice
        options: [debug, info, 1]
        default: info
      other: {type: weird, default: x}
jobs: {}
`

func newDispatchAPI() *githubtest.Fake {
	fake := newTestRunsAPI()
	fake.DefaultBranches["owner/repo"] = "main"
	fake.Environments["owner/repo"] = []string{"production", "staging"}
	for i, f := range []struct{ file, content, state string }{
		{"ci.yml", "on: [push, workflow_dispatch]\n", "active"},
		{"deploy.yml", deployFile, "active"},
		{"plain.yml", "on: workflow_dispatch\n", "active"},
		{"empty.yml", "\"on\":\n  workflow_dispatch:\n", "active"},
		{"push.yml", "on: push\n", "active"},
		{"broken.yml", "on: [workflow_dispatch\n", "active"},
		{"off.yml", "on: workflow_dispatch\n", "disabled_manually"},
	} {
		path := ".github/workflows/" + f.file
		name, _, _ := strings.Cut(f.file, ".")
		fake.Workflows["owner/repo"] = append(fake.Workflows["owner/repo"],
			github.Workflow{ID: int64(100 + i), Name: strings.ToUpper(name[:1]) + name[1:], Path: path, State: f.state})
		fake.AddFileAt("owner/repo", path, "main", f.content)
	}
	fake.Workflows["owner/repo"] = append(fake.Workflows["owner/repo"],
		github.Workflow{ID: 200, Name: "Dependabot", Path: "dynamic/dependabot", State: "active"})
	runs := testRuns()
	runs[0].Path = ".github/workflows/deploy.yml"
	fake.Runs["owner/repo"] = runs
	fake.DispatchedRun = 99
	return fake
}

func newDispatchView(t *testing.T, fake *githubtest.Fake, filter github.RunFilter) *testView {
	t.Helper()
	return newTestViewWith(t, fake, runsViewOptions{limit: 50, hasToken: true, filter: filter}, 140, 40)
}

func dispatchWin(t *testing.T, tv *testView) *dispatchWindow {
	t.Helper()
	w, ok := tv.window.(*dispatchWindow)
	if !ok {
		t.Fatalf("window = %v, footer %q", tv.window, footer(tv))
	}
	return w
}

func TestDispatchListsWorkflows(t *testing.T) {
	fake := newDispatchAPI()
	tv := newDispatchView(t, fake, github.RunFilter{})
	tv.press("d")
	w := dispatchWin(t, tv)
	var labels []string
	for _, c := range w.workflow.choices {
		labels = append(labels, c.label)
	}
	if want := []string{"Ci (ci.yml)", "Deploy (deploy.yml)", "Plain (plain.yml)", "Empty (empty.yml)"}; !slices.Equal(labels, want) {
		t.Errorf("workflows %q, want %q", labels, want)
	}
	screen := tv.screen()
	for _, want := range []string{"Run workflow", "◂ Deploy (deploy.yml) ▸", "main", "environment*  ◂ staging ▸",
		"Where to deploy", "version*", "The version to release", "count         3", "dry-run       [x]", "force         [ ]",
		"◂ info ▸", "enter run", "[1] Runs"} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}
	if strings.Contains(screen, "a second line") {
		t.Error("only a description's first line should show")
	}
	if n := fake.CallCount("GetFileAt"); n != 6 { // not the disabled one, nor GitHub's
		t.Errorf("%d files read, want 6", n)
	}
}

func TestDispatchStartsTheRun(t *testing.T) {
	fake := newDispatchAPI()
	tv := newDispatchView(t, fake, github.RunFilter{})
	tv.press("d")
	tv.press("down", "down", "left", "down") // production
	tv.typeText("q1.4 0")
	tv.press("down", "down", "space", "down", "space", "down", "right", "down")
	tv.send(tea.KeyPressMsg{Code: tea.KeyBackspace}) // other: emptied
	runs := fake.Runs["owner/repo"]
	started := testRuns()[1]
	started.ID, started.RunNumber = 99, 13
	fake.Runs["owner/repo"] = append([]github.WorkflowRun{started}, runs...)
	fake.Jobs[99] = runningJobs()
	tv.press("enter")
	if len(fake.Dispatches) != 1 {
		t.Fatalf("dispatches %v, screen:\n%s", fake.Dispatches, tv.screen())
	}
	d := fake.Dispatches[0]
	want := map[string]string{"environment": "production", "version": "q1.4 0", "count": "3", "dry-run": "false",
		"force": "true", "level": "1", "other": ""}
	if d.WorkflowID != 101 || d.Ref != "main" || !maps.Equal(d.Inputs, want) {
		t.Errorf("dispatch %+v, want inputs %v", d, want)
	}
	if tv.window != nil || footer(tv) != "Started Deploy on main" {
		t.Errorf("window %v, status %q", tv.window, footer(tv))
	}
	if tv.jobsRunID != 99 {
		t.Errorf("run %d selected, want the new one", tv.jobsRunID)
	}
}

func TestDispatchSelectsTheRunLater(t *testing.T) {
	for _, moved := range []bool{false, true} {
		fake := newDispatchAPI()
		tv := newDispatchView(t, fake, github.RunFilter{Branch: "main"})
		tv.press("d", "left", "enter") // Ci has no inputs
		if got := footer(tv); got != "Started Ci on main: the filter may hide its run" {
			t.Fatalf("status %q", got)
		}
		want := int64(99)
		if moved {
			tv.press("down")
			want = 2
		}
		started := testRuns()[0]
		started.ID = 99
		fake.Runs["owner/repo"] = append([]github.WorkflowRun{started}, fake.Runs["owner/repo"]...)
		tv.send(refreshTickMsg{})
		if tv.jobsRunID != want {
			t.Errorf("moved %v: run %d selected, want %d", moved, tv.jobsRunID, want)
		}
	}
}

func TestDispatchWithoutARunID(t *testing.T) {
	fake := newDispatchAPI()
	fake.DispatchedRun = 0 // an older GitHub Enterprise Server
	tv := newDispatchView(t, fake, github.RunFilter{})
	tv.press("d", "left", "enter")
	if footer(tv) != "Started Ci on main" || tv.jobsRunID != 1 {
		t.Errorf("status %q, run %d", footer(tv), tv.jobsRunID)
	}
}

func TestDispatchChecks(t *testing.T) {
	fake := newDispatchAPI()
	tv := newDispatchView(t, fake, github.RunFilter{})
	tv.press("d", "enter")
	w := dispatchWin(t, tv)
	if !strings.Contains(tv.screen(), "version is required") || w.fields.current().name != "version" {
		t.Errorf("cursor on %s:\n%s", w.fields.current().name, tv.screen())
	}
	tv.typeText("1")
	tv.press("down")
	tv.typeText("x")
	tv.press("up", "enter")
	if !strings.Contains(tv.screen(), "count must be a number") || w.fields.current().name != "count" {
		t.Errorf("cursor on %s:\n%s", w.fields.current().name, tv.screen())
	}
	if len(fake.Dispatches) != 0 {
		t.Error("something was sent")
	}
}

func TestDispatchOnAnotherBranch(t *testing.T) {
	fake := newDispatchAPI()
	path := ".github/workflows/deploy.yml"
	fake.AddFileAt("owner/repo", path, "mainx", "on: {workflow_dispatch: {inputs: {version: , color: }}}\n")
	fake.AddFileAt("owner/repo", path, "mainxy", "on: push\n")
	tv := newDispatchView(t, fake, github.RunFilter{})
	tv.press("d", "down", "down", "down")
	tv.typeText("2.0")
	tv.press("up", "up")
	tv.typeText("x")
	if screen := tv.screen(); !strings.Contains(screen, "color") || strings.Contains(screen, "environment*") ||
		!strings.Contains(screen, "2.0") {
		t.Errorf("the branch's inputs, with what was typed:\n%s", screen)
	}
	tv.typeText("y")
	if !strings.Contains(tv.screen(), "deploy.yml on mainxy has no workflow_dispatch trigger") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	tv.press("enter")
	tv.typeText("z")
	if !strings.Contains(tv.screen(), "deploy.yml isn't on mainxyz") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	tv.press("enter")
	if len(fake.Dispatches) != 0 {
		t.Error("nothing can be started there")
	}
	calls := fake.CallCount("GetFileAt")
	for range 3 {
		tv.send(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	if fake.CallCount("GetFileAt") != calls {
		t.Error("a file was fetched twice")
	}
	if !strings.Contains(tv.screen(), "environment*") {
		t.Errorf("back on main:\n%s", tv.screen())
	}
	tv.press("ctrl+u", "enter")
	if len(fake.Dispatches) != 0 || !strings.Contains(tv.screen(), "Type a branch or a tag") {
		t.Errorf("without a branch:\n%s", tv.screen())
	}
}

func TestDispatchBranchDebounce(t *testing.T) {
	fake := newDispatchAPI()
	tv := newDispatchView(t, fake, github.RunFilter{})
	tv.press("d", "down")
	calls := fake.CallCount("GetFileAt")
	tv.debounce = time.Hour
	tv.Update(keyMsg("x"))
	w := dispatchWin(t, tv)
	if !strings.Contains(tv.screen(), "Loading the inputs…") || fake.CallCount("GetFileAt") != calls {
		t.Errorf("screen:\n%s", tv.screen())
	}
	_, cmd := tv.Update(keyMsg("enter"))
	if cmd != nil {
		t.Error("enter should start nothing before the inputs have loaded")
	}
	if _, cmd := tv.Update(dispatchBranchMsg{window: w, seq: w.branchSeq - 1}); cmd != nil {
		t.Error("an older change of the branch should be dropped")
	}
	tv.send(dispatchBranchMsg{window: w, seq: w.branchSeq})
	if !strings.Contains(tv.screen(), "deploy.yml isn't on mainx") {
		t.Errorf("screen:\n%s", tv.screen())
	}
}

func TestDispatchEnvironmentsCannotBeListed(t *testing.T) {
	fake := newDispatchAPI()
	fake.Errs["ListEnvironments"] = fmt.Errorf("HTTP 403")
	tv := newDispatchView(t, fake, github.RunFilter{})
	tv.press("d")
	if f := dispatchWin(t, tv).fields.fields[2]; f.kind != fieldText || f.value() != "staging" {
		t.Errorf("environment field %+v", f)
	}
}

func TestDispatchNone(t *testing.T) {
	fake := newDispatchAPI()
	fake.Workflows["owner/repo"] = fake.Workflows["owner/repo"][4:]
	tv := newDispatchView(t, fake, github.RunFilter{})
	tv.press("d")
	if screen := strings.Join(strings.Fields(tv.screen()), " "); !strings.Contains(screen,
		"No workflow of owner/repo can be run by hand: none has a") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	tv.press("enter", "up", "x", "esc")
	if tv.window != nil {
		t.Error("esc should close the window")
	}
	fake.Errs["ListWorkflows"] = fmt.Errorf("HTTP 500")
	tv.press("d")
	if !strings.Contains(tv.screen(), "Can't list the workflows: HTTP 500") {
		t.Errorf("screen:\n%s", tv.screen())
	}
}

func TestDispatchFinding(t *testing.T) {
	tv := newDispatchView(t, newDispatchAPI(), github.RunFilter{})
	_, find := tv.Update(keyMsg("d"))
	if !strings.Contains(tv.screen(), "Finding the workflows that can be run by hand…") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	tv.press("esc")
	tv.run(find) // arrives after the window closed
	if tv.window != nil {
		t.Error("the window opened again")
	}
}

func TestDispatchRefused(t *testing.T) {
	fake := newDispatchAPI()
	fake.Errs["DispatchWorkflow"] = &api.HTTPError{StatusCode: http.StatusForbidden, Message: "Must have admin rights"}
	tv := newDispatchView(t, fake, github.RunFilter{})
	tv.press("d", "down", "down", "down")
	tv.typeText("1.4.0")
	_, start := tv.Update(keyMsg("enter"))
	if !strings.Contains(tv.screen(), "Starting Deploy on main…") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	tv.press("esc", "x", "enter")
	if tv.window == nil || fake.CallCount("DispatchWorkflow") != 0 {
		t.Error("keys should do nothing while GitHub answers")
	}
	tv.run(start)
	screen := strings.Join(strings.Fields(tv.screen()), " ")
	for _, want := range []string{"Can't start Deploy: Must have admin rights", "write access", "1.4.0"} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, tv.screen())
		}
	}
	fake.Errs["DispatchWorkflow"] = &api.HTTPError{StatusCode: 422, Message: "No ref found for: main"}
	tv.press("enter")
	if screen := tv.screen(); !strings.Contains(screen, "Can't start Deploy: No ref found for: main") ||
		strings.Contains(screen, "write access") {
		t.Errorf("screen:\n%s", screen)
	}
	_, _ = tv.Update(keyMsg("enter"))
	tv.press("ctrl+c")
	if !tv.quit {
		t.Error("ctrl+c should quit while GitHub answers")
	}
}

func TestDispatchKeys(t *testing.T) {
	fake := newDispatchAPI()
	for _, key := range []string{"esc", "ctrl+c"} {
		tv := newDispatchView(t, fake, github.RunFilter{})
		tv.press("d", key)
		if tv.window != nil || tv.quit || len(fake.Dispatches) != 0 {
			t.Errorf("%s: window %v, quit %v", key, tv.window, tv.quit)
		}
	}
	tv := newDispatchView(t, fake, github.RunFilter{})
	tv.press("2", "d", "3", "d")
	if tv.window != nil {
		t.Error("d should only open the window from the runs pane")
	}
	tv = newTestView(t, fake, 140, 40) // without a token
	tv.press("d")
	if tv.window != nil || footer(tv) != "Running a workflow needs a token: run gh auth login, or pass --github-token" {
		t.Errorf("window %v, status %q", tv.window, footer(tv))
	}
}

func TestDispatchWindowScrolls(t *testing.T) {
	for _, size := range [][2]int{{140, 40}, {80, 18}, {60, 12}, {40, 10}} {
		tv := newTestViewWith(t, newDispatchAPI(), runsViewOptions{limit: 50, hasToken: true}, size[0], size[1])
		tv.press("d")
		w := dispatchWin(t, tv)
		for range w.fields.fields {
			name := w.fields.current().name
			if screen := tv.screen(); !strings.Contains(screen, name[:5]) {
				t.Errorf("%v: %s is out of sight:\n%s", size, name, screen)
			}
			tv.press("down")
		}
	}
}
