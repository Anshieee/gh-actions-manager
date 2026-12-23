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

type testTabs struct {
	*tabsView
	t     *testing.T
	quit  bool
	clock time.Time
}

// newTabsAPI has three repositories: o/a, whose newest run failed, o/b, whose is running, and o/c, without runs.
func newTabsAPI() *githubtest.Fake {
	fake := newTestRunsAPI()
	fake.Runs["o/a"] = testRuns()
	runs := testRuns()
	runs[0], runs[1] = runs[1], runs[0]
	runs[0].DisplayTitle = "Only in b"
	fake.Runs["o/b"] = runs
	fake.Runs["o/c"] = []github.WorkflowRun{}
	return fake
}

func newTestTabs(t *testing.T, fake *githubtest.Fake, opts runsViewOptions, width, height int, repos ...string) *testTabs {
	t.Helper()
	var clones []clone
	for _, r := range repos {
		_, name, _ := strings.Cut(r, "/")
		clones = append(clones, clone{name: name, repo: r})
	}
	if opts.limit == 0 {
		opts.limit = 50
	}
	tt := &testTabs{tabsView: newTabsView(fake, clones, opts), t: t, clock: at("10:05:00")}
	for _, tab := range tt.tabs {
		tab.view.now = func() time.Time { return tt.clock }
		tab.view.loc = time.UTC
	}
	tt.send(tea.WindowSizeMsg{Width: width, Height: height})
	tt.run(tt.Init())
	return tt
}

func (tt *testTabs) run(cmd tea.Cmd) {
	for queue := []tea.Cmd{cmd}; len(queue) > 0; queue = queue[1:] {
		if queue[0] == nil {
			continue
		}
		switch msg := queue[0]().(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case tea.QuitMsg:
			tt.quit = true
		default:
			_, next := tt.Update(msg)
			queue = append(queue, next)
		}
	}
}

func (tt *testTabs) send(msg tea.Msg) {
	_, cmd := tt.Update(msg)
	tt.run(cmd)
}

func (tt *testTabs) press(keys ...string) {
	for _, k := range keys {
		tt.send(keyMsg(k))
	}
}

func (tt *testTabs) screen() string {
	tt.t.Helper()
	lines := strings.Split(tt.render(), "\n")
	if len(lines) != tt.height {
		tt.t.Errorf("rendered %d lines, want %d", len(lines), tt.height)
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w != tt.width {
			tt.t.Errorf("line %d is %d cells wide, want %d: %q", i, w, tt.width, ansi.Strip(line))
		}
	}
	return ansi.Strip(strings.Join(lines, "\n"))
}

func (tt *testTabs) line() string {
	tt.t.Helper()
	return strings.TrimRight(strings.Split(tt.screen(), "\n")[1], " ")
}

func (tt *testTabs) view() *runsView { return tt.tabs[tt.shown].view }

func TestTabLine(t *testing.T) {
	fake := newTabsAPI()
	tt := newTestTabs(t, fake, runsViewOptions{}, 140, 30, "o/a", "o/b", "o/c", "o/gone")
	if got, want := tt.line(), "  ✗ a │ ● b │ c │ ! gone"; got != want {
		t.Errorf("tabs %q, want %q", got, want)
	}
	if n := fake.CallCount("ListRuns"); n != 4 {
		t.Errorf("%d requests for runs, want one per tab", n)
	}
	if n := fake.CallCount("ListJobs"); n != 1 {
		t.Errorf("%d requests for jobs, want the shown tab's only", n)
	}
	if !strings.Contains(tt.screen(), " o/a ") || !strings.Contains(tt.View().WindowTitle, "o/a") {
		t.Errorf("screen:\n%s", tt.screen())
	}
	tt.press("<") // around, to the last
	if !strings.Contains(tt.screen(), "Repository o/gone not found, or the token can't access it") {
		t.Errorf("screen:\n%s", tt.screen())
	}
	tt.press(">", ">")
	if tt.shown != 1 || !strings.Contains(tt.screen(), "Only in b") || !strings.Contains(tt.View().WindowTitle, "o/b") {
		t.Errorf("tab %d:\n%s", tt.shown, tt.screen())
	}
}

func TestTabLineScrolls(t *testing.T) {
	fake := newTabsAPI()
	var repos []string
	for i := range 12 {
		repos = append(repos, fmt.Sprintf("o/repository-%02d", i))
	}
	tt := newTestTabs(t, fake, runsViewOptions{}, 60, 30, repos...)
	if line := tt.line(); !strings.HasSuffix(line, "›") || strings.Contains(line, "‹") {
		t.Errorf("at the first: %q", line)
	}
	for i := range 12 {
		if line := tt.line(); !strings.Contains(line, fmt.Sprintf("repository-%02d", i)) {
			t.Errorf("tab %d is out of sight: %q", i, line)
		}
		tt.press(">")
	}
	tt.press("<")
	if line := tt.line(); !strings.HasPrefix(line, "‹") || strings.Contains(line, "›") {
		t.Errorf("at the last: %q", line)
	}
	for _, size := range [][2]int{{12, 20}, {60, 5}, {60, 3}, {200, 9}} {
		tt := newTestTabs(t, fake, runsViewOptions{}, size[0], size[1], repos...)
		tt.screen()
	}
}

func TestTabClicks(t *testing.T) {
	tt := newTestTabs(t, newTabsAPI(), runsViewOptions{}, 140, 30, "o/a", "o/b", "o/c")
	click := func(x, y int) { tt.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}) }
	click(10, 1) // "  ✗ a │ ● b │ c"
	if tt.shown != 1 {
		t.Errorf("a click on b shows tab %d", tt.shown)
	}
	click(6, 1) // the separator
	click(100, 1)
	tt.send(tea.MouseWheelMsg{X: 4, Y: 1, Button: tea.MouseWheelDown})
	if tt.shown != 1 || tt.view().runList.index != 0 {
		t.Errorf("clicks beside the names: tab %d, run %d", tt.shown, tt.view().runList.index)
	}
	click(10, 5) // the panes start a line lower: the second run's first line
	if tt.view().runList.index != 1 {
		t.Errorf("a click on the second run selected %d", tt.view().runList.index)
	}
	tt.send(tea.MouseWheelMsg{X: 10, Y: 5, Button: tea.MouseWheelUp})
	if tt.view().runList.index != 0 {
		t.Errorf("the wheel selected %d", tt.view().runList.index)
	}
}

func TestTabsKeepTheirState(t *testing.T) {
	fake := newTabsAPI()
	tt := newTestTabs(t, fake, runsViewOptions{}, 140, 30, "o/a", "o/b")
	tt.press("3", "w", "t", "/")
	for _, r := range "FAIL<>" {
		tt.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if tt.shown != 0 || tt.view().search.Value() != "FAIL<>" {
		t.Fatalf("tab %d, search %q: < and > are text there", tt.shown, tt.view().search.Value())
	}
	tt.send(tea.KeyPressMsg{Code: tea.KeyBackspace})
	tt.send(tea.KeyPressMsg{Code: tea.KeyBackspace})
	tt.press("enter")
	before := tt.screen()
	tt.press(">", "down", "z")
	if !tt.view().zoomed || tt.view().filter != (github.RunFilter{}) {
		t.Error("the second tab should have changed")
	}
	tt.press("<")
	after := tt.screen()
	if a, b := strings.SplitN(before, "\n", 3)[2], strings.SplitN(after, "\n", 3)[2]; stripFooter(a) != stripFooter(b) {
		t.Errorf("the first tab changed:\n%s\n%s", before, after)
	}
	tt.press(">")
	if !tt.view().zoomed || tt.view().runList.index != 1 {
		t.Errorf("the second tab changed: %+v", tt.view().runList)
	}
	tt.press("?", "<")
	if tt.shown != 1 {
		t.Error("< should do nothing on the keys screen")
	}
	if !strings.Contains(strings.Join(tt.view().helpLines(200), "\n"), "previous, next repository") {
		t.Error("the keys lack < >")
	}
	if strings.Contains(strings.Join(newTestView(t, fake, 140, 30).helpLines(200), "\n"), "repository") {
		t.Error("the keys list < > without tabs")
	}
}

func stripFooter(s string) string { return s[:strings.LastIndex(s, "\n")] }

func TestTabsResponsesReachTheirTab(t *testing.T) {
	fake := newTabsAPI()
	tt := newTestTabs(t, fake, runsViewOptions{}, 140, 30, "o/a", "o/b")
	_, refresh := tt.Update(keyMsg("r")) // a's requests, on their way
	tt.clock = tt.clock.Add(time.Minute)
	tt.press(">")
	b := tt.screen()
	jobs := fake.CallCount("ListJobs")
	fake.Runs["o/a"] = []github.WorkflowRun{testRuns()[1]}
	tt.run(refresh)
	if got := tt.screen(); stripTabs(got) != stripTabs(b) {
		t.Errorf("a's response changed b:\n%s\n%s", b, got)
	}
	if line := tt.line(); line != "  ● a │ ● b" {
		t.Errorf("a's icon should follow: %q", line)
	}
	if got := fake.CallCount("ListJobs") - jobs; got != 1 { // the request already sent
		t.Errorf("%d requests for jobs from the hidden tab", got)
	}
	tt.press("<")
	if v := tt.view(); v.jobsRunID != 2 || len(v.jobs) != 3 || v.jobsLoading {
		t.Errorf("a, shown again: jobs of %d: %d, loading %v", v.jobsRunID, len(v.jobs), v.jobsLoading)
	}
}

func stripTabs(s string) string {
	lines := strings.Split(s, "\n")
	return strings.Join(append(lines[:1:1], lines[2:]...), "\n")
}

func TestTabsRefresh(t *testing.T) {
	fake := newTabsAPI()
	tt := newTestTabs(t, fake, runsViewOptions{}, 140, 30, "o/a", "o/b", "o/c")
	runs, jobs := fake.CallCount("ListRuns"), fake.CallCount("ListJobs")
	tick := func() {
		for i := range tt.tabs {
			tt.send(tabMsg{tab: i, msg: refreshTickMsg{}})
		}
	}
	for range 3 {
		tick()
	}
	if got := fake.CallCount("ListRuns") - runs; got != 3 {
		t.Errorf("%d requests in 3 intervals, want the shown tab's 3", got)
	}
	tick()
	if got := fake.CallCount("ListRuns") - runs; got != 6 {
		t.Errorf("%d requests in 4 intervals, want 4 and one per hidden tab", got)
	}
	if fake.CallCount("ListJobs") != jobs {
		t.Error("the hidden tabs loaded jobs")
	}

	// Shown within 10 seconds of its last refresh, a tab only loads what it lacks.
	runs = fake.CallCount("ListRuns")
	tt.clock = tt.clock.Add(9 * time.Second)
	tt.press(">")
	if fake.CallCount("ListRuns") != runs || fake.CallCount("ListJobs") != jobs+1 || tt.view().jobsRunID != 2 {
		t.Errorf("%d requests for runs, %d for jobs", fake.CallCount("ListRuns")-runs, fake.CallCount("ListJobs")-jobs)
	}
	tt.clock = tt.clock.Add(time.Second)
	tt.press("<")
	if got := fake.CallCount("ListRuns") - runs; got != 1 {
		t.Errorf("%d requests, want one: 10 seconds have passed", got)
	}
}

func TestTabsStartingFilter(t *testing.T) {
	fake := newTabsAPI()
	filter := github.RunFilter{Branch: "main"}
	tt := newTestTabs(t, fake, runsViewOptions{filter: filter}, 140, 30, "o/a", "o/b")
	for _, f := range fake.Filters() {
		if f != filter {
			t.Errorf("filter %+v", f)
		}
	}
	tt.press("/", "ctrl+x", "enter", ">")
	if tt.tabs[0].view.filter != (github.RunFilter{}) || tt.view().filter != filter {
		t.Error("a filter belongs to its tab")
	}
}

func TestTabsManyRunsAtOnce(t *testing.T) {
	fake := newTabsAPI()
	var many []github.WorkflowRun
	for i := range 250 {
		run := testRuns()[0]
		run.ID, run.RunNumber = int64(1000+i), 1000-i
		many = append(many, run)
	}
	fake.Runs["o/b"] = many
	tt := newTestTabs(t, fake, runsViewOptions{limit: 200}, 140, 30, "o/a", "o/b")
	if limits := fake.Limits(); limits[1] != 100 {
		t.Errorf("limits %v: a hidden tab should ask for a single page", limits)
	}
	tt.press(">", "G")
	if n := len(tt.view().runs); n != 200 {
		t.Fatalf("%d runs shown, want 200", n)
	}
	id := tt.view().jobsRunID
	tt.press("<")
	for range 4 {
		tt.send(tabMsg{tab: 1, msg: refreshTickMsg{}})
	}
	tt.press(">")
	if tt.view().jobsRunID != id {
		t.Errorf("the selection moved from run %d to %d", id, tt.view().jobsRunID)
	}
}

func TestTabsQuit(t *testing.T) {
	fake := newArtifactsAPI(t)
	fake.Runs["o/a"], fake.Runs["o/b"] = testRuns(), testRuns()
	tt := newTestTabs(t, fake, runsViewOptions{downloadDir: t.TempDir(), hasToken: true}, 140, 40, "o/a", "o/b")
	tt.press("4")
	_, _ = tt.Update(keyMsg("enter"))
	tt.press(">", "q") // another tab's download
	if tt.quit || !strings.Contains(tt.screen(), "app-linux is still downloading") {
		t.Errorf("quit %v:\n%s", tt.quit, tt.screen())
	}
	tt.press("q")
	if !tt.quit {
		t.Error("q twice should quit")
	}
}

func TestWithoutTabs(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	before := tv.screen()
	tv.press("<", ">")
	if tv.screen() != before {
		t.Error("< and > should do nothing without tabs")
	}
}

func TestTabsSwitchAfterTheQuitQuestion(t *testing.T) {
	fake := newArtifactsAPI(t)
	fake.Runs["o/a"], fake.Runs["o/b"] = testRuns(), testRuns()
	tt := newTestTabs(t, fake, runsViewOptions{downloadDir: t.TempDir(), hasToken: true}, 140, 40, "o/a", "o/b")
	tt.press("4")
	_, download := tt.Update(keyMsg("enter"))
	tt.press("q")
	tt.run(download) // it ends while the question shows
	tt.press(">")
	if tt.shown != 1 || tt.quit {
		t.Errorf("after the download: tab %d, quit %v", tt.shown, tt.quit)
	}
}
