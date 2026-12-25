package runs

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github/githubtest"
)

func testRuns() []github.WorkflowRun {
	return []github.WorkflowRun{
		{ID: 1, Name: "CI", DisplayTitle: "Fix the flaky test\n\nwith details", RunNumber: 12, RunAttempt: 1,
			Event: "push", Status: "completed", Conclusion: "failure", HeadBranch: "main",
			HTMLURL: "https://github.com/owner/repo/actions/runs/1", RunStartedAt: at("10:00:00"),
			UpdatedAt: at("10:00:11"), Actor: github.User{Login: "octocat"}},
		{ID: 2, Name: "CI", DisplayTitle: "Add a feature", RunNumber: 11, Event: "pull_request",
			Status: "in_progress", HeadBranch: "feature", HTMLURL: "https://github.com/owner/repo/actions/runs/2",
			RunStartedAt: at("10:04:00"), UpdatedAt: at("10:04:30")},
	}
}

func lintJob() github.Job {
	return github.Job{ID: 6, RunID: 1, Name: "lint", Status: "completed", Conclusion: "success",
		HTMLURL: "https://github.com/owner/repo/actions/runs/1/job/6", StartedAt: at("10:00:00"), CompletedAt: at("10:00:30"),
		Steps: []github.Step{{Number: 1, Name: "Run golangci-lint", Status: "completed", Conclusion: "success",
			StartedAt: at("10:00:00"), CompletedAt: at("10:00:30")}}}
}

func runningJobs() []github.Job {
	return []github.Job{
		{ID: 8, RunID: 2, Name: "build / linux", Status: "in_progress", StartedAt: at("10:04:00"),
			HTMLURL: "https://github.com/owner/repo/actions/runs/2/job/8",
			Steps: []github.Step{
				{Number: 1, Name: "Set up job", Status: "completed", Conclusion: "success",
					StartedAt: at("10:04:00"), CompletedAt: at("10:04:05")},
				{Number: 2, Name: "Run make", Status: "in_progress", StartedAt: at("10:04:05")},
			}},
		{ID: 9, RunID: 2, Name: "build / mac", Status: "queued"},
		{ID: 10, RunID: 2, Name: "deploy", Status: "queued"},
	}
}

func newTestRunsAPI() *githubtest.Fake {
	api := githubtest.NewFake()
	api.Runs["owner/repo"] = testRuns()
	failedJob := testJob()
	failedJob.RunID = 1
	api.Jobs[1] = []github.Job{lintJob(), failedJob}
	api.Jobs[2] = runningJobs()
	api.Logs[6] = "2026-12-19T10:00:01.0000000Z lint ok\n"
	api.Logs[7] = testLog
	return api
}

type testView struct {
	*runsView
	t    *testing.T
	quit bool
}

func newTestView(t *testing.T, api *githubtest.Fake, width, height int) *testView {
	t.Helper()
	return newTestViewWith(t, api, runsViewOptions{limit: 50}, width, height)
}

func newTestViewWith(t *testing.T, api *githubtest.Fake, opts runsViewOptions, width, height int) *testView {
	t.Helper()
	tv := &testView{t: t}
	tv.runsView = newRunsView(api, "owner/repo", opts)
	tv.now = func() time.Time { return at("10:05:00") }
	tv.loc = time.UTC
	tv.send(tea.WindowSizeMsg{Width: width, Height: height})
	tv.run(tv.Init())
	return tv
}

// run executes cmd, and the commands that the messages it produces lead to, as Bubble Tea would.
func (tv *testView) run(cmd tea.Cmd) {
	tv.t.Helper()
	for queue := []tea.Cmd{cmd}; len(queue) > 0; queue = queue[1:] {
		if queue[0] == nil {
			continue
		}
		switch msg := queue[0]().(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case tea.QuitMsg:
			tv.quit = true
		default:
			_, next := tv.Update(msg)
			queue = append(queue, next)
		}
	}
}

func (tv *testView) send(msg tea.Msg) {
	tv.t.Helper()
	_, cmd := tv.Update(msg)
	tv.run(cmd)
}

func keyMsg(key string) tea.KeyPressMsg {
	codes := map[string]rune{
		"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight, "enter": tea.KeyEnter,
		"tab": tea.KeyTab, "esc": tea.KeyEscape, "space": tea.KeySpace, "pgdown": tea.KeyPgDown,
		"pgup": tea.KeyPgUp, "backspace": tea.KeyBackspace,
	}
	if code, ok := codes[key]; ok {
		return tea.KeyPressMsg{Code: code}
	}
	if key == "shift+tab" {
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	}
	if letter, ok := strings.CutPrefix(key, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: rune(letter[0]), Mod: tea.ModCtrl}
	}
	r := []rune(key)[0]
	return tea.KeyPressMsg{Code: r, Text: key}
}

func (tv *testView) press(keys ...string) {
	tv.t.Helper()
	for _, k := range keys {
		tv.send(keyMsg(k))
	}
}

// click sends a left click at a cell of the screen.
func (tv *testView) click(x, y int) {
	tv.t.Helper()
	tv.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
}

// wheel sends a turn of the mouse wheel at a cell of the screen.
func (tv *testView) wheel(x, y int, button tea.MouseButton) {
	tv.t.Helper()
	tv.send(tea.MouseWheelMsg{X: x, Y: y, Button: button})
}

func (tv *testView) typeText(text string) {
	tv.t.Helper()
	for _, r := range text {
		tv.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// screen renders the view and checks that it fills the window exactly.
func (tv *testView) screen() string {
	tv.t.Helper()
	out := tv.render()
	lines := strings.Split(out, "\n")
	if len(lines) != tv.height {
		tv.t.Errorf("rendered %d lines, want %d", len(lines), tv.height)
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w != tv.width {
			tv.t.Errorf("line %d is %d cells wide, want %d: %q", i, w, tv.width, ansi.Strip(line))
		}
	}
	return ansi.Strip(out)
}

func (tv *testView) selectedJobName() string {
	j, _ := tv.selectedJob()
	return j.Name
}

func TestRunsViewShowsWhyTheLatestRunFailed(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	if tv.jobsRunID != 1 {
		t.Fatalf("jobs of run %d shown, want the first run's", tv.jobsRunID)
	}
	if got := tv.selectedJobName(); got != "test" {
		t.Errorf("selected job %q, want the failed one", got)
	}
	if tv.log == nil || len(tv.errorLines) != 1 {
		t.Fatalf("log = %v, error lines = %v", tv.log, tv.errorLines)
	}
	screen := tv.screen()
	for _, want := range []string{
		"owner/repo", "Runs · 2", "✗ Fix the flaky test", "CI #12 · main · push · octocat · 5m ago · 11s",
		"● Add a feature", "Jobs · CI #12", "✓ lint", "✗ test", "Log · test",
		"── 3. Run go test ./... · failed · 5s", "--- FAIL: TestX", "Error: Process completed with exit code 1.",
	} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}
	if strings.Contains(screen, "with details") {
		t.Error("only the first line of a run's title should be shown")
	}
}

func TestRunsViewFollowsTheSelection(t *testing.T) {
	api := newTestRunsAPI()
	tv := newTestView(t, api, 140, 30)
	tv.press("down")
	if tv.jobsRunID != 2 || len(tv.jobs) != 3 {
		t.Fatalf("after down: jobs of run %d: %v", tv.jobsRunID, tv.jobs)
	}
	// The running job is selected, and has no log yet: its steps are shown instead.
	if got := tv.selectedJobName(); got != "build / linux" {
		t.Errorf("selected job %q, want the running one", got)
	}
	if api.CallCount("JobLog") != 1 {
		t.Errorf("JobLog called %d times, want once (not for a running job)", api.CallCount("JobLog"))
	}
	screen := tv.screen()
	for _, want := range []string{"── 2. Run make · in progress · 55s", "GitHub provides the log of a job once it has completed",
		"build", "● linux", "○ mac", "○ deploy"} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}

	// Back to the first run: it has completed, so its cached jobs and log are shown without a request.
	tv.press("up")
	if api.CallCount("ListJobs") != 2 || api.CallCount("JobLog") != 1 || tv.selectedJobName() != "test" {
		t.Errorf("ListJobs %d, JobLog %d calls, selected %q", api.CallCount("ListJobs"), api.CallCount("JobLog"),
			tv.selectedJobName())
	}
}

func TestRunsViewJobsTree(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	tv.press("down", "tab")
	var rows []string
	for _, r := range tv.rows {
		rows = append(rows, fmt.Sprintf("%d:%s:%s", r.depth, r.label, r.status))
	}
	want := "0:build:in_progress 1:linux:in_progress 1:mac:queued 0:deploy:queued"
	if got := strings.Join(rows, " "); got != want {
		t.Errorf("rows = %s, want %s", got, want)
	}
	// The group row is skipped.
	tv.press("up")
	if got := tv.selectedJobName(); got != "build / linux" {
		t.Errorf("up from the first job selected %q", got)
	}
	tv.press("down", "down", "up", "up")
	if got := tv.selectedJobName(); got != "build / linux" {
		t.Errorf("selected %q", got)
	}

	// Expanding the job lists its steps; selecting a step scrolls the log to it.
	tv.press("right")
	if len(tv.rows) != 6 {
		t.Fatalf("after expanding: %d rows, want 6", len(tv.rows))
	}
	tv.press("down", "down")
	if _, n := tv.selectedJobAndStep(); n != 2 {
		t.Errorf("selected step %d, want 2", n)
	}
	if top, line := tv.lineAtTop(), tv.stepLines[2]; line < top || line >= top+tv.viewport.Height() {
		t.Errorf("log at line %d, want step 2's title at %d visible", top, line)
	}
	tv.press("left")
	if len(tv.rows) != 4 || tv.selectedJobName() != "build / linux" {
		t.Errorf("after collapsing: %d rows, selected %q", len(tv.rows), tv.selectedJobName())
	}
}

func TestRunsViewRefresh(t *testing.T) {
	api := newTestRunsAPI()
	tv := newTestView(t, api, 140, 30)
	tv.press("down")
	if tv.log != nil {
		t.Fatal("a running job should have no log")
	}

	// The run completes: a refresh reloads its jobs, and the now completed job's log.
	runs := testRuns()
	runs[1].Status, runs[1].Conclusion, runs[1].UpdatedAt = "completed", "success", at("10:06:00")
	api.Runs["owner/repo"] = runs
	jobs := runningJobs()
	for i := range jobs {
		jobs[i].Status, jobs[i].Conclusion, jobs[i].CompletedAt = "completed", "success", at("10:06:00")
	}
	api.Jobs[2] = jobs
	api.Logs[8] = "2026-12-19T10:04:06.0000000Z built\n"
	tv.send(refreshTickMsg{})
	if tv.log == nil || tv.selectedJobName() != "build / linux" {
		t.Fatalf("after the refresh: log %v, selected %q", tv.log, tv.selectedJobName())
	}
	if !strings.Contains(tv.screen(), "built") {
		t.Error("the log of the completed job should be shown")
	}

	// Nothing changed: another refresh reloads the runs only.
	listJobs, jobLog := api.CallCount("ListJobs"), api.CallCount("JobLog")
	tv.send(refreshTickMsg{})
	if api.CallCount("ListJobs") != listJobs || api.CallCount("JobLog") != jobLog {
		t.Errorf("a refresh with nothing new reloaded the jobs or the log")
	}
}

func TestRunsViewIgnoresStaleResponses(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	// The jobs of run 2 arrive while run 1 is selected: cached, not shown.
	tv.send(jobsMsg{runID: 2, jobs: runningJobs(), updated: at("10:04:30")})
	if tv.jobsRunID != 1 || len(tv.jobs) != 2 {
		t.Errorf("jobs of run %d shown", tv.jobsRunID)
	}
	if _, ok := tv.jobsCache[2]; !ok {
		t.Error("the response should be cached")
	}
	// A log for another job doesn't replace the one shown.
	tv.send(logMsg{job: lintJob(), log: &jobLog{}})
	if tv.logJob.ID != 7 || len(tv.log.steps) != 5 {
		t.Errorf("log of job %d shown", tv.logJob.ID)
	}
}

func TestRunsViewDebounce(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	tv.debounce = time.Second
	_, cmd := tv.Update(keyMsg("down"))
	if cmd == nil || !tv.jobsLoading {
		t.Fatal("moving to an uncached run should schedule loading its jobs")
	}
	seq := tv.seq[paneRuns]
	tv.Update(keyMsg("up"))
	// The load scheduled for run 2 fires after the selection moved back: dropped.
	if _, cmd := tv.Update(loadMsg{pane: paneRuns, seq: seq, load: func() tea.Cmd { return tea.Quit }}); cmd != nil {
		t.Error("a load for an old selection should be dropped")
	}
	if _, cmd := tv.Update(loadMsg{pane: paneRuns, seq: tv.seq[paneRuns], load: func() tea.Cmd { return tea.Quit }}); cmd == nil {
		t.Error("a load for the current selection should run")
	}
}

func TestRunsViewLogNavigation(t *testing.T) {
	api := newTestRunsAPI()
	var log strings.Builder
	log.WriteString(testLog + "\n")
	for i := range 100 {
		fmt.Fprintf(&log, "2026-12-19T10:00:10.6000000Z cleanup line %d\n", i)
	}
	api.Logs[7] = log.String()
	tv := newTestView(t, api, 140, 20)
	tv.press("tab", "tab")
	if tv.focus != paneLog {
		t.Fatalf("focus = %d", tv.focus)
	}

	tv.press("g", "]", "]")
	if got := tv.lineAtTop(); got != tv.stepLines[3] {
		t.Errorf("two steps down from step 1: at line %d, want step 3's title at %d", got, tv.stepLines[3])
	}
	tv.press("[")
	if got := tv.lineAtTop(); got != tv.stepLines[2] {
		t.Errorf("a step up: at line %d, want step 2's title at %d", got, tv.stepLines[2])
	}

	tv.press("G", "e")
	if tv.status != "Error 1 of 1" || tv.lineAtTop() > tv.errorLines[0] {
		t.Errorf("next error: status %q, top %d, error at %d", tv.status, tv.lineAtTop(), tv.errorLines[0])
	}

	tv.press("/")
	tv.typeText("cleanup LINE 9")
	tv.press("enter")
	if len(tv.matches) != 11 || tv.status != "Match 1 of 11" {
		t.Fatalf("search: %d matches, status %q", len(tv.matches), tv.status)
	}
	tv.press("n", "n", "N")
	if tv.status != "Match 2 of 11" {
		t.Errorf("after n n N: %q", tv.status)
	}
	if !strings.Contains(tv.viewport.GetContent(), highlightOn+"cleanup line 9"+highlightOff) {
		t.Error("matches should be highlighted")
	}
	if !strings.Contains(tv.screen(), "/cleanup LINE 9 (11)") {
		t.Error("the log pane's title should show the search")
	}
	tv.press("esc")
	if tv.query != "" || strings.Contains(tv.viewport.GetContent(), highlightOn) {
		t.Error("esc should clear the search")
	}

	tv.press("t")
	if !strings.Contains(ansi.Strip(tv.viewport.GetContent()), "10:00:09 --- FAIL: TestX") {
		t.Error("t should show the time of each line")
	}
}

func TestRunsViewOIsNotAKey(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	tv.press("tab", "right", "down", "tab", "tab") // the runs pane again, with a step selected in the jobs pane
	for _, p := range []pane{paneRuns, paneJobs, paneLog} {
		before := tv.screen()
		tv.press("o")
		if tv.focus != p || tv.status != "" || tv.screen() != before {
			t.Errorf("o in pane %d: focus %d, status %q; want nothing to change", p, tv.focus, tv.status)
		}
		if strings.Contains(before, "o open") {
			t.Errorf("pane %d's hints offer o open:\n%s", p, before)
		}
		tv.press("tab")
	}
	if keys := strings.Join(newTestView(t, newTestRunsAPI(), 140, 90).helpLines(136), "\n"); strings.Contains(keys, "browser") {
		t.Errorf("the keys screen still mentions the browser:\n%s", keys)
	}
}

func TestRunsViewExpiredLog(t *testing.T) {
	api := newTestRunsAPI()
	delete(api.Logs, 7)
	tv := newTestView(t, api, 140, 30)
	if !strings.Contains(tv.screen(), "GitHub has no log for this job") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	// r retries.
	api.Logs[7] = testLog
	tv.press("R")
	if tv.log == nil {
		t.Error("r should load the log again")
	}
}

func TestRunsViewErrors(t *testing.T) {
	api := newTestRunsAPI()
	api.Err = fmt.Errorf("HTTP 403: API rate limit exceeded")
	tv := newTestView(t, api, 100, 20)
	screen := tv.screen()
	if !strings.Contains(screen, "Can't load the runs: HTTP 403: API rate limit exceeded") {
		t.Errorf("screen:\n%s", screen)
	}
}

func TestRunsViewLayouts(t *testing.T) {
	for _, size := range [][2]int{{140, 40}, {80, 30}, {60, 8}, {200, 60}, {20, 5}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			tv := newTestView(t, newTestRunsAPI(), size[0], size[1])
			tv.screen()
			tv.press("z")
			tv.screen()
			tv.press("z", "?")
			tv.screen()
		})
	}
	tv := newTestView(t, newTestRunsAPI(), 140, 40)
	tv.press("tab", "tab", "z")
	if l := tv.layout(); l.log.w != 140 || l.runs.h != 0 {
		t.Errorf("zoomed log layout = %+v", l)
	}
	tv.press("q")
	if !tv.quit {
		t.Error("q should quit")
	}
}

func TestRunsViewPaneAt(t *testing.T) {
	for _, tc := range []struct {
		w, h     int
		zoomLog  bool
		x, y     int
		pane     pane
		col, row int
		ok       bool
	}{
		{140, 30, false, 1, 2, paneRuns, 0, 0, true},
		{140, 30, false, 0, 16, paneJobs, -1, -1, true}, // the jobs pane's corner
		{140, 30, false, 57, 2, paneLog, 0, 0, true},    // the log is beside, from x 56
		{140, 30, false, 10, 0, 0, 0, 0, false},         // header
		{140, 30, false, 10, 29, 0, 0, 0, false},        // footer
		{80, 30, false, 5, 10, paneJobs, 4, 0, true},    // stacked: runs 8 lines, jobs 7, log 13
		{80, 30, false, 5, 16, paneLog, 4, -1, true},
		{80, 30, true, 5, 2, paneLog, 4, 0, true}, // zoomed: the log fills the body
	} {
		t.Run(fmt.Sprintf("%dx%d zoom=%v at %d,%d", tc.w, tc.h, tc.zoomLog, tc.x, tc.y), func(t *testing.T) {
			tv := newTestView(t, newTestRunsAPI(), tc.w, tc.h)
			if tc.zoomLog {
				tv.press("tab", "tab", "z")
			}
			p, col, row, ok := tv.paneAt(tc.x, tc.y)
			if ok != tc.ok || (ok && (p != tc.pane || col != tc.col || row != tc.row)) {
				t.Errorf("paneAt = pane %d, col %d, row %d, %v; want pane %d, col %d, row %d, %v",
					p, col, row, ok, tc.pane, tc.col, tc.row, tc.ok)
			}
		})
	}
}

func TestRunsViewClickFocusesPanes(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	if mode := tv.View().MouseMode; mode != tea.MouseModeCellMotion {
		t.Errorf("mouse mode = %v, want cell motion", mode)
	}
	tv.status = "Opening"
	tv.click(80, 10)
	if tv.focus != paneLog || tv.status != "" {
		t.Errorf("after a click in the log: focus %d, status %q", tv.focus, tv.status)
	}
	tv.click(10, 16) // the jobs pane's top border
	if tv.focus != paneJobs || tv.selectedJobName() != "test" {
		t.Errorf("after a click on the jobs' border: focus %d, selected %q", tv.focus, tv.selectedJobName())
	}
	tv.click(10, 0) // the header
	if tv.focus != paneJobs {
		t.Errorf("a click on the header moved the focus to %d", tv.focus)
	}
	tv.send(tea.MouseClickMsg{X: 80, Y: 10, Button: tea.MouseRight})
	if tv.focus != paneJobs {
		t.Errorf("a right click moved the focus to %d", tv.focus)
	}
	tv.press("?")
	tv.click(80, 10)
	if tv.help || tv.focus != paneJobs {
		t.Errorf("a click on the keys: help %v, focus %d; want them closed, the focus unchanged", tv.help, tv.focus)
	}
	tv.click(80, 10)
	tv.press("/")
	tv.click(10, 3)
	if !tv.searching || tv.focus != paneLog {
		t.Errorf("a click while searching: searching %v, focus %d", tv.searching, tv.focus)
	}
}

func TestRunsViewClickSelectsRows(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	tv.click(10, 5) // run 2's second line
	if tv.jobsRunID != 2 || tv.focus != paneRuns {
		t.Fatalf("after a click on run 2: jobs of run %d, focus %d", tv.jobsRunID, tv.focus)
	}
	tv.click(10, 1) // the runs pane's title: -1/2 is 0 in Go, which mustn't select the first run
	if tv.jobsRunID != 2 {
		t.Errorf("a click on the runs' title selected run %d", tv.jobsRunID)
	}
	tv.click(10, 19) // rows: build 17, linux 18, mac 19, deploy 20
	if tv.selectedJobName() != "build / mac" || tv.focus != paneJobs {
		t.Errorf("after a click on mac: selected %q, focus %d", tv.selectedJobName(), tv.focus)
	}
	tv.click(10, 17) // the "build" group
	if got := tv.selectedJobName(); got != "build / mac" {
		t.Errorf("a click on a group selected %q", got)
	}
	tv.click(4, 18) // linux's ▸: the marker, 2 cells of indent, then ▸ at content column 3
	if tv.selectedJobName() != "build / linux" || len(tv.rows) != 6 {
		t.Errorf("after a click on linux's ▸: selected %q, %d rows, want 6", tv.selectedJobName(), len(tv.rows))
	}
	tv.click(10, 20) // step 2, "Run make"
	if _, n := tv.selectedJobAndStep(); n != 2 {
		t.Errorf("after a click on step 2: selected step %d", n)
	}
	tv.click(4, 18) // linux's ▾
	if tv.selectedJobName() != "build / linux" || len(tv.rows) != 4 {
		t.Errorf("after a click on linux's ▾: selected %q, %d rows, want 4", tv.selectedJobName(), len(tv.rows))
	}
	tv.click(10, 26) // under the last job
	if got := tv.selectedJobName(); got != "build / linux" {
		t.Errorf("a click under the jobs selected %q", got)
	}
}

func TestRunsViewClickAfterScrolling(t *testing.T) {
	api := newTestRunsAPI()
	for id := int64(3); id <= 10; id++ {
		run := testRuns()[0]
		run.ID = id
		api.Runs["owner/repo"] = append(api.Runs["owner/repo"], run)
	}
	tv := newTestView(t, api, 140, 30)
	tv.press("G") // 6 runs fit in the pane, so it starts at the 5th
	if tv.runList.offset != 4 {
		t.Fatalf("runs offset = %d, want 4", tv.runList.offset)
	}
	tv.click(10, 2)
	if tv.runList.index != 4 {
		t.Errorf("a click on the first run shown selected run %d, want 4", tv.runList.index)
	}
	tv.click(10, 14) // the pane's 13th inner line, under the 6th run shown
	if tv.runList.index != 4 {
		t.Errorf("a click under the runs shown selected run %d", tv.runList.index)
	}
}

func TestRunsViewWheel(t *testing.T) {
	api := newTestRunsAPI()
	var log strings.Builder
	log.WriteString(testLog + "\n")
	for i := range 100 {
		fmt.Fprintf(&log, "2026-12-19T10:00:10.6000000Z cleanup line %d\n", i)
	}
	fmt.Fprintf(&log, "2026-12-19T10:00:10.7000000Z %s\n", strings.Repeat("x", 300))
	api.Logs[7] = log.String()
	tv := newTestView(t, api, 140, 20) // runs y 1-9, jobs y 10-18, log from x 56
	tv.click(80, 5)

	// The wheel over a pane moves its selection, and leaves the focus where it is.
	tv.wheel(10, 3, tea.MouseWheelDown)
	if tv.jobsRunID != 2 || tv.focus != paneLog {
		t.Errorf("after the wheel down over the runs: jobs of run %d, focus %d", tv.jobsRunID, tv.focus)
	}
	tv.wheel(10, 12, tea.MouseWheelDown)
	if tv.selectedJobName() != "build / mac" || tv.focus != paneLog {
		t.Errorf("after the wheel down over the jobs: selected %q, focus %d", tv.selectedJobName(), tv.focus)
	}
	tv.wheel(10, 3, tea.MouseWheelUp)
	if tv.jobsRunID != 1 {
		t.Errorf("after the wheel up over the runs: jobs of run %d", tv.jobsRunID)
	}

	// Over the log, it scrolls 3 lines a notch, and sideways with the horizontal wheel.
	tv.viewport.GotoTop()
	tv.wheel(80, 5, tea.MouseWheelDown)
	if got := tv.viewport.YOffset(); got != 3 {
		t.Errorf("after the wheel down over the log: offset %d, want 3", got)
	}
	tv.wheel(80, 5, tea.MouseWheelUp)
	if got := tv.viewport.YOffset(); got != 0 {
		t.Errorf("after the wheel up over the log: offset %d, want 0", got)
	}
	tv.wheel(80, 5, tea.MouseWheelRight)
	if got := tv.viewport.XOffset(); got != 8 {
		t.Errorf("after the wheel right over the log: x offset %d, want 8", got)
	}

	// Not over the keys; still while searching.
	tv.press("?")
	tv.wheel(80, 5, tea.MouseWheelDown)
	if got := tv.viewport.YOffset(); got != 0 {
		t.Errorf("the wheel over the keys scrolled the log to %d", got)
	}
	tv.press("?", "/")
	tv.wheel(80, 5, tea.MouseWheelDown)
	if got := tv.viewport.YOffset(); got != 3 || !tv.searching {
		t.Errorf("the wheel while searching: offset %d, searching %v", got, tv.searching)
	}
}

func TestRunsViewKeysMentionTheMouse(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 40)
	tv.press("?")
	screen := tv.screen()
	for _, want := range []string{"click ▸ ▾", "show, hide a job's steps", "shift+drag",
		"select text (option+drag in iTerm2, Terminal)"} {
		if !strings.Contains(screen, want) {
			t.Errorf("the keys lack %q:\n%s", want, screen)
		}
	}
}

func TestRunsViewKeysShowHowToSelectTextInASmallWindow(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 80, 24)
	tv.press("?")
	if screen := tv.screen(); !strings.Contains(screen, "shift+drag") {
		t.Errorf("an 80×24 keys screen doesn't say how to select text:\n%s", screen)
	}
}

func TestRunsViewYCopiesTheSelectedRunURL(t *testing.T) {
	const url = "https://github.com/owner/repo/actions/runs/2"
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	tv.press("down") // the second run
	for _, paneKey := range []string{"1", "2", "3"} {
		tv.press(paneKey)
		_, cmd := tv.Update(keyMsg("y"))
		if cmd == nil {
			t.Fatalf("in pane %s, y returned no command", paneKey)
		}
		if got, want := cmd(), tea.SetClipboard(url)(); got != want {
			t.Errorf("in pane %s, y copied %v, want %v", paneKey, got, want)
		}
		if f := footer(tv); !strings.Contains(f, "Copied "+url) {
			t.Errorf("in pane %s, footer is %q, want it to say the URL was copied", paneKey, f)
		}
	}
}

func TestRunsViewClickOnTheBlankLastLine(t *testing.T) {
	api := newTestRunsAPI()
	for id := int64(3); id <= 10; id++ {
		run := testRuns()[0]
		run.ID = id
		api.Runs["owner/repo"] = append(api.Runs["owner/repo"], run)
	}
	tv := newTestView(t, api, 140, 30) // 6 of the 10 runs fit, on the pane's first 12 lines out of 13
	tv.click(10, 14)                   // the 13th, blank: under it is the 7th run, which isn't drawn
	if tv.runList.index != 0 || tv.jobsRunID != 1 {
		t.Errorf("a click on the blank last line selected run %d (jobs of %d)", tv.runList.index, tv.jobsRunID)
	}
}

func TestSummarize(t *testing.T) {
	for _, tc := range []struct {
		jobs                  []github.Job
		wantStatus, wantConcl string
	}{
		{[]github.Job{{Status: "completed", Conclusion: "success"}, {Status: "in_progress"}}, "in_progress", ""},
		{[]github.Job{{Status: "completed", Conclusion: "success"}, {Status: "queued"}}, "queued", ""},
		{[]github.Job{{Status: "completed", Conclusion: "success"}, {Status: "completed", Conclusion: "failure"}}, "completed", "failure"},
		{[]github.Job{{Status: "completed", Conclusion: "skipped"}, {Status: "completed", Conclusion: "success"}}, "completed", "success"},
		{[]github.Job{{Status: "completed", Conclusion: "skipped"}}, "completed", "skipped"},
	} {
		if status, concl := summarize(tc.jobs); status != tc.wantStatus || concl != tc.wantConcl {
			t.Errorf("summarize(%v) = %s %s, want %s %s", tc.jobs, status, concl, tc.wantStatus, tc.wantConcl)
		}
	}
}

func TestFormatting(t *testing.T) {
	now := at("12:00:00")
	for _, tc := range []struct{ got, want string }{
		{formatDuration(45 * time.Second), "45s"},
		{formatDuration(125 * time.Second), "2m 5s"},
		{formatDuration(63 * time.Minute), "1h 3m"},
		{elapsed(time.Time{}, now, now), ""},
		{elapsed(at("11:59:00"), time.Time{}, now), "1m 0s"},
		{timeAgo(at("11:59:30"), now), "just now"},
		{timeAgo(at("10:00:00"), now), "2h ago"},
		{timeAgo(now.AddDate(0, 0, -3), now), "3d ago"},
		{timeAgo(now.AddDate(0, -2, 0), now), "Oct 19"},
		{timeAgo(now.AddDate(-1, 0, 0), now), "Dec 19, 2025"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}

func TestNamesAreSafeToDraw(t *testing.T) {
	api := newTestRunsAPI()
	runs := testRuns()
	runs[0].DisplayTitle, runs[0].Name = "Fix\x1b[2J\x1b]0;x\a\tit\r\nmore", "C\x1b[31mI"
	api.Runs["owner/repo"] = runs
	job := lintJob()
	job.Name, job.Steps[0].Name = "li\x1b[2Jnt", "Run\t\rit"
	api.Jobs[1] = []github.Job{job}
	tv := newTestView(t, api, 140, 30)
	tv.press("2", "right")
	tv.screen() // checks the widths
	r, j := tv.runs[0], tv.jobs[0]
	if r.DisplayTitle != "Fixit" || r.Name != "CI" || j.Name != "lint" || j.Steps[0].Name != "Runit" {
		t.Errorf("%q %q %q %q", r.DisplayTitle, r.Name, j.Name, j.Steps[0].Name)
	}
}
