package runs

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github/githubtest"
)

func newFilterAPI() *githubtest.Fake {
	fake := newTestRunsAPI()
	fake.Workflows["owner/repo"] = []github.Workflow{
		{ID: 11, Name: "CI", Path: ".github/workflows/ci.yml", State: "active"},
		{ID: 12, Name: "Old", Path: ".github/workflows/old.yml", State: "disabled_manually"},
		{ID: 13, Name: "Dependabot Updates", Path: "dynamic/dependabot/dependabot-updates", State: "active"},
	}
	return fake
}

func newFilteredView(t *testing.T, fake *githubtest.Fake, filter github.RunFilter, width, height int) *testView {
	t.Helper()
	return newTestViewWith(t, fake, runsViewOptions{limit: 50, filter: filter}, width, height)
}

func lastFilter(fake *githubtest.Fake) github.RunFilter {
	filters := fake.Filters()
	return filters[len(filters)-1]
}

func TestFilterWindowShowsTheFilter(t *testing.T) {
	fake := newFilterAPI()
	tv := newFilteredView(t, fake, github.RunFilter{Workflow: "ci.yml", Branch: "main", Status: "failure"}, 140, 30)
	tv.press("/")
	screen := tv.screen()
	for _, want := range []string{"Filter runs", "◂ CI (ci.yml) ▸", "branch    main", "◂ failure ▸", "ctrl+x clear all",
		"[1] Runs", "[3] Log"} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}
	if footer(tv) != "" {
		t.Errorf("the footer shows %q", footer(tv))
	}
	// Unchanged: no request.
	calls := fake.CallCount("ListRuns")
	tv.press("enter")
	if tv.window != nil || fake.CallCount("ListRuns") != calls {
		t.Errorf("an unchanged filter: window %v, %d requests", tv.window, fake.CallCount("ListRuns")-calls)
	}
}

func TestFilterEachField(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(tv *testView)
		want github.RunFilter
	}{
		{"workflow", func(tv *testView) { tv.press("right") }, github.RunFilter{Workflow: "11"}},
		{"dynamic workflow", func(tv *testView) { tv.press("left") }, github.RunFilter{Workflow: "13"}},
		{"branch", func(tv *testView) { tv.press("down"); tv.typeText("q/1 "); tv.press("left", "right") },
			github.RunFilter{Branch: "q/1"}},
		{"user completed", func(tv *testView) { tv.press("down", "down"); tv.typeText("oc"); tv.press("tab") },
			github.RunFilter{Actor: "octocat"}},
		{"event", func(tv *testView) {
			tv.press("down", "down", "down")
			tv.typeText("p")
			tv.press("ctrl+n", "tab")
		}, github.RunFilter{Event: "pull_request"}},
		{"status", func(tv *testView) { tv.press("up", "right", "right") }, github.RunFilter{Status: "success"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFilterAPI()
			tv := newTestView(t, fake, 140, 30)
			tv.press("/")
			tc.do(tv)
			tv.press("enter")
			if got := lastFilter(fake); got != tc.want || tv.window != nil || tv.quit {
				t.Errorf("filter %+v, want %+v; window %v", got, tc.want, tv.window)
			}
			if len(tv.runs) != 2 || tv.jobsRunID != 1 {
				t.Errorf("%d runs, jobs of %d: want the first run selected", len(tv.runs), tv.jobsRunID)
			}
		})
	}
}

func TestFilterHeader(t *testing.T) {
	tv := newFilteredView(t, newFilterAPI(), github.RunFilter{Actor: "octocat"}, 140, 30)
	if !strings.Contains(tv.screen(), "user:octocat") {
		t.Errorf("header: %s", tv.renderHeader())
	}
	tv.press("/", "right", "enter")
	if !strings.Contains(tv.screen(), "workflow:ci.yml user:octocat") {
		t.Errorf("header: %s", tv.renderHeader())
	}
	tv.press("/", "left", "left", "enter")
	if !strings.Contains(tv.screen(), "workflow:Dependabot Updates") {
		t.Errorf("header: %s", tv.renderHeader())
	}
}

func TestFilterCancelAndClear(t *testing.T) {
	fake := newFilterAPI()
	filter := github.RunFilter{Workflow: "ci.yml", Branch: "main", Status: "failure", Event: "push", Actor: "octocat"}
	for _, key := range []string{"esc", "ctrl+c"} {
		tv := newFilteredView(t, fake, filter, 140, 30)
		calls := fake.CallCount("ListRuns")
		tv.press("/", "ctrl+x", key)
		if tv.window != nil || tv.quit || tv.filter != filter || fake.CallCount("ListRuns") != calls {
			t.Errorf("%s: window %v, quit %v, filter %+v", key, tv.window, tv.quit, tv.filter)
		}
	}
	tv := newFilteredView(t, fake, filter, 140, 30)
	tv.press("/", "ctrl+x", "enter")
	if got := lastFilter(fake); got != (github.RunFilter{}) {
		t.Errorf("cleared filter: %+v", got)
	}
}

func TestFilterUnlistedValuesStay(t *testing.T) {
	fake := newFilterAPI()
	tv := newFilteredView(t, fake, github.RunFilter{Workflow: "gone.yml", Status: "startup_failure"}, 140, 30)
	tv.press("/")
	screen := tv.screen()
	if !strings.Contains(screen, "◂ gone.yml ▸") || !strings.Contains(screen, "◂ startup_failure ▸") {
		t.Errorf("screen:\n%s", screen)
	}
	tv.press("right", "right")
	if !strings.Contains(tv.screen(), "Old (old.yml) (disabled)") {
		t.Errorf("disabled workflows should be listed and marked:\n%s", tv.screen())
	}
	tv.press("left", "left", "enter")
	if tv.filter.Workflow != "gone.yml" {
		t.Errorf("filter %+v", tv.filter)
	}
}

func TestFilterWorkflowsLoading(t *testing.T) {
	fake := newFilterAPI()
	tv := newFilteredView(t, fake, github.RunFilter{Workflow: "ci.yml"}, 140, 30)
	_, load := tv.Update(keyMsg("/"))
	if !strings.Contains(tv.screen(), "ci.yml ▸ loading…") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	tv.press("left") // any, before the list arrives
	tv.run(load)
	if tv.window.(*filterWindow).workflow.value() != "" {
		t.Errorf("the choice made while loading was lost:\n%s", tv.screen())
	}

	fake.Errs["ListWorkflows"] = fmt.Errorf("HTTP 500")
	tv.press("esc", "/")
	if !strings.Contains(tv.screen(), "◂ ci.yml ▸") || !strings.Contains(tv.screen(), "Can't list the workflows: HTTP 500") {
		t.Errorf("screen:\n%s", tv.screen())
	}
}

func TestFilterDropsStaleRuns(t *testing.T) {
	fake := newFilterAPI()
	tv := newTestView(t, fake, 140, 30)
	_, refresh := tv.Update(refreshTickMsg{}) // a request with the old filter, on its way
	tv.press("/", "down")
	tv.typeText("main")
	_, apply := tv.Update(keyMsg("enter"))
	if screen := tv.screen(); !strings.Contains(screen, "Loading the runs…") || strings.Contains(screen, "flaky") {
		t.Errorf("applying should empty the panes:\n%s", screen)
	}
	tv.run(refresh)
	if tv.runsLoaded {
		t.Error("a response for the old filter was shown")
	}
	tv.run(apply)
	if len(tv.runs) != 2 {
		t.Errorf("%d runs", len(tv.runs))
	}
}

func TestFilterNoRuns(t *testing.T) {
	fake := newFilterAPI()
	fake.Runs["owner/repo"] = []github.WorkflowRun{}
	tv := newFilteredView(t, fake, github.RunFilter{Branch: "x"}, 140, 30)
	if !strings.Contains(tv.screen(), "No runs match this filter · / to change it") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	if screen := newTestView(t, fake, 140, 30).screen(); strings.Contains(screen, "match this filter") {
		t.Errorf("without a filter:\n%s", screen)
	}
}

func TestFilterKeysStayInTheWindow(t *testing.T) {
	tv := newTestView(t, newFilterAPI(), 140, 30)
	tv.press("/", "down")
	tv.typeText("q1/?z")
	tv.send(tea.PasteMsg{Content: "<p>"})
	tv.click(100, 20)
	tv.wheel(10, 3, tea.MouseWheelDown)
	if tv.quit || tv.focus != paneRuns || tv.zoomed || tv.help || tv.jobsRunID != 1 {
		t.Errorf("quit %v focus %d zoomed %v help %v run %d", tv.quit, tv.focus, tv.zoomed, tv.help, tv.jobsRunID)
	}
	if !strings.Contains(tv.screen(), "q1/?z<p>") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	tv.send(refreshTickMsg{}) // the view keeps refreshing behind
	if !strings.Contains(tv.screen(), "q1/?z<p>") {
		t.Error("a refresh lost what was typed")
	}
}

func TestFilterOnlyInTheRunsPane(t *testing.T) {
	tv := newTestView(t, newFilterAPI(), 140, 30)
	tv.press("2", "/")
	if tv.window != nil || tv.searching {
		t.Error("/ in the jobs pane should do nothing")
	}
	tv.press("3", "/")
	if tv.window != nil || !tv.searching {
		t.Error("/ in the log pane should search")
	}
}

func TestFilterWindowSizes(t *testing.T) {
	for _, size := range [][2]int{{140, 30}, {80, 24}, {66, 14}, {50, 20}, {30, 8}, {20, 5}} {
		tv := newTestView(t, newFilterAPI(), size[0], size[1])
		tv.press("/")
		for range 5 {
			label := tv.window.form().fields[tv.window.form().cursor].name
			if screen := tv.screen(); !strings.Contains(screen, label[:4]) {
				t.Errorf("%v: the field %s is out of sight:\n%s", size, label, screen)
			}
			tv.press("down")
		}
	}
}

func TestRunsNotFound(t *testing.T) {
	fake := newFilterAPI()
	delete(fake.Runs, "owner/repo")
	if screen := newTestView(t, fake, 180, 30).screen(); !strings.Contains(screen,
		"Repository owner/repo not found, or the token can't access it") {
		t.Errorf("screen:\n%s", screen)
	}
	tv := newFilteredView(t, fake, github.RunFilter{Workflow: "gone.yml"}, 180, 30)
	if screen := tv.screen(); !strings.Contains(screen, "Workflow gone.yml not found in owner/repo") {
		t.Errorf("screen:\n%s", screen)
	}
}
