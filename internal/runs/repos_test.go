package runs

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github/githubtest"
)

type testRepos struct {
	*reposView
	t     *testing.T
	quit  bool
	clock time.Time
}

// newReposAPI has three repositories: o/a, whose newest run failed, o/b, whose is running, and o/c, without runs.
func newReposAPI() *githubtest.Fake {
	fake := newTestRunsAPI()
	fake.Runs["o/a"] = testRuns()
	runs := testRuns()
	runs[0], runs[1] = runs[1], runs[0]
	runs[0].DisplayTitle = "Only in b"
	fake.Runs["o/b"] = runs
	fake.Runs["o/c"] = []github.WorkflowRun{}
	return fake
}

func newTestRepos(t *testing.T, fake *githubtest.Fake, opts runsViewOptions, width, height int, repos ...string) *testRepos {
	t.Helper()
	var clones []clone
	for _, r := range repos {
		_, name, _ := strings.Cut(r, "/")
		clones = append(clones, clone{name: name, repo: r})
	}
	if opts.limit == 0 {
		opts.limit = 50
	}
	tr := &testRepos{reposView: newReposView(fake, clones, opts), t: t, clock: at("10:05:00")}
	for _, r := range tr.repos {
		r.view.now = func() time.Time { return tr.clock }
		r.view.loc = time.UTC
	}
	tr.send(tea.WindowSizeMsg{Width: width, Height: height})
	tr.run(tr.Init())
	return tr
}

func (tr *testRepos) run(cmd tea.Cmd) {
	for queue := []tea.Cmd{cmd}; len(queue) > 0; queue = queue[1:] {
		if queue[0] == nil {
			continue
		}
		switch msg := queue[0]().(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case tea.QuitMsg:
			tr.quit = true
		default:
			_, next := tr.Update(msg)
			queue = append(queue, next)
		}
	}
}

func (tr *testRepos) send(msg tea.Msg) {
	_, cmd := tr.Update(msg)
	tr.run(cmd)
}

func (tr *testRepos) press(keys ...string) {
	for _, k := range keys {
		tr.send(keyMsg(k))
	}
}

func (tr *testRepos) screen() string {
	tr.t.Helper()
	lines := strings.Split(tr.render(), "\n")
	if len(lines) != tr.height {
		tr.t.Errorf("rendered %d lines, want %d", len(lines), tr.height)
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w != tr.width {
			tr.t.Errorf("line %d is %d cells wide, want %d: %q", i, w, tr.width, ansi.Strip(line))
		}
	}
	return ansi.Strip(strings.Join(lines, "\n"))
}

// rows are the lines of the open list, without its border.
func (tr *testRepos) rows() []string {
	tr.t.Helper()
	var rows []string
	for _, line := range strings.Split(tr.screen(), "\n")[2:] {
		if strings.HasPrefix(line, "╰") {
			break
		}
		row, _, _ := strings.Cut(strings.TrimPrefix(line, "│"), "│")
		rows = append(rows, strings.TrimRight(row, " "))
	}
	return rows
}

func (tr *testRepos) header() string {
	tr.t.Helper()
	return strings.Split(tr.screen(), "\n")[0]
}

func (tr *testRepos) click(x, y int) { tr.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}) }

func (tr *testRepos) view() *runsView { return tr.repos[tr.shown].view }

func TestRepoPicker(t *testing.T) {
	fake := newReposAPI()
	tr := newTestRepos(t, fake, runsViewOptions{}, 140, 30, "o/a", "o/b", "o/c", "o/gone")
	tr.repos[2].folder = "work/c-fork"
	if n := fake.CallCount("ListRuns"); n != 4 {
		t.Errorf("%d requests for runs, want one per repository", n)
	}
	if n := fake.CallCount("ListJobs"); n != 1 {
		t.Errorf("%d requests for jobs, want the shown repository's only", n)
	}
	if !strings.HasPrefix(tr.header(), " o/a ▾ ") || !strings.Contains(tr.View().WindowTitle, "o/a") {
		t.Errorf("header %q", tr.header())
	}
	if !strings.HasPrefix(strings.Split(tr.screen(), "\n")[1], "╭─ [1] Runs") {
		t.Errorf("the panes should follow the header:\n%s", tr.screen())
	}

	tr.press("p")
	if !strings.Contains(tr.screen(), "Repositories · 4") || !strings.Contains(tr.screen(), "enter show") {
		t.Errorf("screen:\n%s", tr.screen())
	}
	want := []string{"▌✗ o/a", " ● o/b", "   o/c  work/c-fork", " ! o/gone"}
	if got := tr.rows(); !slices.Equal(got, want) {
		t.Errorf("list %q, want %q", got, want)
	}
	tr.press("down", "enter")
	if tr.picker != nil || tr.shown != 1 || !strings.HasPrefix(tr.header(), " o/b ▾ ") ||
		!strings.Contains(tr.screen(), "Only in b") || !strings.Contains(tr.View().WindowTitle, "o/b") {
		t.Errorf("repository %d:\n%s", tr.shown, tr.screen())
	}
	tr.press("p")
	if got := tr.rows()[1]; got != "▌● o/b" {
		t.Errorf("the list should open on the repository shown: %q", got)
	}
	tr.press("G", "enter")
	if !strings.Contains(tr.screen(), "Repository o/gone not found, or the token can't access it") {
		t.Errorf("screen:\n%s", tr.screen())
	}

	for _, key := range []string{"esc", "p", "q", "ctrl+c"} {
		tr.press("p", "up", key)
		if tr.picker != nil || tr.shown != 3 || tr.quit {
			t.Errorf("%s: open %v, repository %d, quit %v", key, tr.picker != nil, tr.shown, tr.quit)
		}
	}
	tr.press(">", ">") // around, from the last
	if tr.shown != 1 {
		t.Errorf("> > shows repository %d", tr.shown)
	}
	tr.press("<", "<")
	if tr.shown != 3 {
		t.Errorf("< < shows repository %d", tr.shown)
	}
}

func TestRepoPickerScrolls(t *testing.T) {
	fake := newReposAPI()
	var repos []string
	for i := range 40 {
		repos = append(repos, fmt.Sprintf("o/repository-%02d", i))
	}
	tr := newTestRepos(t, fake, runsViewOptions{}, 60, 20, repos...)
	tr.press("p")
	for i := range repos {
		if rows := tr.rows(); len(rows) != 16 || !slices.ContainsFunc(rows, func(r string) bool {
			return strings.HasPrefix(r, "▌") && strings.HasSuffix(r, repos[i])
		}) {
			t.Fatalf("repository %d is out of sight: %q", i, rows)
		}
		tr.press("down")
	}
	tr.send(tea.WindowSizeMsg{Width: 60, Height: 9})
	if rows := tr.rows(); len(rows) != 5 || !strings.HasPrefix(rows[4], "▌") {
		t.Errorf("on a smaller window: %q", rows)
	}
	tr.press("pgup")
	if tr.picker.index != 34 {
		t.Errorf("pgup from the last: %d", tr.picker.index)
	}
	tr.send(tea.MouseWheelMsg{X: 50, Y: 5, Button: tea.MouseWheelDown})
	if tr.picker.index != 35 {
		t.Errorf("the wheel: %d", tr.picker.index)
	}
	tr.send(tea.WindowSizeMsg{Width: 60, Height: 4})
	if tr.picker != nil {
		t.Error("the list should close when the window has no room for it")
	}
	tr.press("p")
	if tr.picker != nil || !strings.Contains(tr.screen(), "No room for the list") {
		t.Errorf("screen:\n%s", tr.screen())
	}
	for _, size := range [][2]int{{12, 20}, {3, 10}, {60, 5}, {60, 3}, {60, 1}, {200, 9}} {
		tr := newTestRepos(t, fake, runsViewOptions{}, size[0], size[1], repos...)
		tr.press("p")
		if size[1] > 2 { // below, only the header shows
			tr.screen()
		}
		tr.render()
	}
}

func TestRepoPickerClicks(t *testing.T) {
	tr := newTestRepos(t, newReposAPI(), runsViewOptions{}, 140, 30, "o/a", "o/b", "o/c")
	tr.click(20, 0) // the header, past " o/a ▾"
	if tr.picker != nil {
		t.Error("only the title should open the list")
	}
	tr.click(5, 0) // the arrow
	if tr.picker == nil {
		t.Fatal("a click on the arrow should open the list")
	}
	tr.click(0, 3)
	tr.click(4, 1)
	if tr.picker == nil || tr.shown != 0 {
		t.Error("a click on the border should do nothing")
	}
	tr.click(4, 3) // the header, the border, o/a, o/b
	if tr.picker != nil || tr.shown != 1 {
		t.Errorf("a click on o/b: open %v, repository %d", tr.picker != nil, tr.shown)
	}
	for _, at := range [][2]int{{5, 0}, {100, 5}, {4, 20}} {
		tr.click(5, 0)
		tr.click(at[0], at[1])
		if tr.picker != nil || tr.shown != 1 || tr.view().runList.index != 0 || tr.view().focus != paneRuns {
			t.Errorf("a click at %v should only close the list", at)
		}
	}
	tr.click(10, 4) // the second run's first line
	if tr.view().runList.index != 1 {
		t.Errorf("a click on the second run selected %d", tr.view().runList.index)
	}
	tr.press("?")
	tr.click(5, 0)
	if tr.picker != nil || tr.view().help {
		t.Error("a click on the title should close the keys screen, and only that")
	}
	tr.press("/", "p")
	if tr.picker != nil || tr.view().window == nil {
		t.Error("p should go to the window")
	}
}

func TestRepoPickerFollowsTheRuns(t *testing.T) {
	fake := newReposAPI()
	tr := newTestRepos(t, fake, runsViewOptions{}, 140, 30, "o/a", "o/b")
	tr.press("p")
	fake.Runs["o/b"] = testRuns()
	tr.run(wrapCmd(1, tr.repos[1].view.loadRuns()))
	if got := tr.rows()[1]; got != " ✗ o/b" {
		t.Errorf("the open list should show the new status: %q", got)
	}
}

func TestReposKeepTheirState(t *testing.T) {
	fake := newReposAPI()
	tr := newTestRepos(t, fake, runsViewOptions{}, 140, 30, "o/a", "o/b")
	tr.press("3", "w", "t", "/")
	for _, r := range "FAIL<>" {
		tr.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if tr.shown != 0 || tr.view().search.Value() != "FAIL<>" {
		t.Fatalf("repository %d, search %q: < and > are text there", tr.shown, tr.view().search.Value())
	}
	tr.send(tea.KeyPressMsg{Code: tea.KeyBackspace})
	tr.send(tea.KeyPressMsg{Code: tea.KeyBackspace})
	tr.press("enter")
	before := tr.screen()
	tr.press(">", "down", "z")
	if !tr.view().zoomed || tr.view().filter != (github.RunFilter{}) {
		t.Error("the second repository should have changed")
	}
	tr.press("<")
	after := tr.screen()
	if a, b := strings.SplitN(before, "\n", 2)[1], strings.SplitN(after, "\n", 2)[1]; stripFooter(a) != stripFooter(b) {
		t.Errorf("the first repository changed:\n%s\n%s", before, after)
	}
	tr.press(">")
	if !tr.view().zoomed || tr.view().runList.index != 1 {
		t.Errorf("the second repository changed: %+v", tr.view().runList)
	}
	tr.press("?", "<")
	if tr.shown != 1 {
		t.Error("< should do nothing on the keys screen")
	}
	if !strings.Contains(strings.Join(tr.view().helpLines(200), "\n"), "choose the repository") {
		t.Error("the keys lack p")
	}
	if strings.Contains(strings.Join(newTestView(t, fake, 140, 30).helpLines(200), "\n"), "repository") {
		t.Error("the keys list p without other repositories")
	}
}

func stripFooter(s string) string { return s[:strings.LastIndex(s, "\n")] }

func TestReposResponsesReachTheirView(t *testing.T) {
	fake := newReposAPI()
	tr := newTestRepos(t, fake, runsViewOptions{}, 140, 30, "o/a", "o/b")
	_, refresh := tr.Update(keyMsg("r")) // a's requests, on their way
	tr.clock = tr.clock.Add(time.Minute)
	tr.press(">")
	b := tr.screen()
	jobs := fake.CallCount("ListJobs")
	fake.Runs["o/a"] = []github.WorkflowRun{testRuns()[1]}
	tr.run(refresh)
	if got := tr.screen(); got != b {
		t.Errorf("a's response changed b:\n%s\n%s", b, got)
	}
	if icon := ansi.Strip(tr.repos[0].view.newestIcon()); icon != "●" {
		t.Errorf("a's icon should follow: %q", icon)
	}
	if got := fake.CallCount("ListJobs") - jobs; got != 1 { // the request already sent
		t.Errorf("%d requests for jobs from the hidden repository", got)
	}
	tr.press("<")
	if v := tr.view(); v.jobsRunID != 2 || len(v.jobs) != 3 || v.jobsLoading {
		t.Errorf("a, shown again: jobs of %d: %d, loading %v", v.jobsRunID, len(v.jobs), v.jobsLoading)
	}
}

func TestReposRefresh(t *testing.T) {
	fake := newReposAPI()
	tr := newTestRepos(t, fake, runsViewOptions{}, 140, 30, "o/a", "o/b", "o/c")
	runs, jobs := fake.CallCount("ListRuns"), fake.CallCount("ListJobs")
	tick := func() {
		for i := range tr.repos {
			tr.send(repoMsg{repo: i, msg: refreshTickMsg{}})
		}
	}
	for range 3 {
		tick()
	}
	if got := fake.CallCount("ListRuns") - runs; got != 3 {
		t.Errorf("%d requests in 3 intervals, want the shown repository's 3", got)
	}
	tick()
	if got := fake.CallCount("ListRuns") - runs; got != 6 {
		t.Errorf("%d requests in 4 intervals, want 4 and one per hidden repository", got)
	}
	if fake.CallCount("ListJobs") != jobs {
		t.Error("the hidden repositories loaded jobs")
	}

	// Shown within 10 seconds of its last refresh, a repository only loads what it lacks.
	runs = fake.CallCount("ListRuns")
	tr.clock = tr.clock.Add(9 * time.Second)
	tr.press(">")
	if fake.CallCount("ListRuns") != runs || fake.CallCount("ListJobs") != jobs+1 || tr.view().jobsRunID != 2 {
		t.Errorf("%d requests for runs, %d for jobs", fake.CallCount("ListRuns")-runs, fake.CallCount("ListJobs")-jobs)
	}
	tr.clock = tr.clock.Add(time.Second)
	tr.press("<")
	if got := fake.CallCount("ListRuns") - runs; got != 1 {
		t.Errorf("%d requests, want one: 10 seconds have passed", got)
	}
}

func TestReposStartingFilter(t *testing.T) {
	fake := newReposAPI()
	filter := github.RunFilter{Branch: "main"}
	tr := newTestRepos(t, fake, runsViewOptions{filter: filter}, 140, 30, "o/a", "o/b")
	for _, f := range fake.Filters() {
		if f != filter {
			t.Errorf("filter %+v", f)
		}
	}
	tr.press("/", "ctrl+x", "enter", ">")
	if tr.repos[0].view.filter != (github.RunFilter{}) || tr.view().filter != filter {
		t.Error("a filter belongs to its repository")
	}
}

func TestReposManyRunsAtOnce(t *testing.T) {
	fake := newReposAPI()
	var many []github.WorkflowRun
	for i := range 250 {
		run := testRuns()[0]
		run.ID, run.RunNumber = int64(1000+i), 1000-i
		many = append(many, run)
	}
	fake.Runs["o/b"] = many
	tr := newTestRepos(t, fake, runsViewOptions{limit: 200}, 140, 30, "o/a", "o/b")
	if limits := fake.Limits(); limits[1] != 100 {
		t.Errorf("limits %v: a hidden repository should ask for a single page", limits)
	}
	tr.press(">", "G")
	if n := len(tr.view().runs); n != 200 {
		t.Fatalf("%d runs shown, want 200", n)
	}
	id := tr.view().jobsRunID
	tr.press("<")
	for range 4 {
		tr.send(repoMsg{repo: 1, msg: refreshTickMsg{}})
	}
	tr.press(">")
	if tr.view().jobsRunID != id {
		t.Errorf("the selection moved from run %d to %d", id, tr.view().jobsRunID)
	}
}

func TestReposQuit(t *testing.T) {
	fake := newArtifactsAPI(t)
	fake.Runs["o/a"], fake.Runs["o/b"] = testRuns(), testRuns()
	tr := newTestRepos(t, fake, runsViewOptions{downloadDir: t.TempDir(), hasToken: true}, 140, 40, "o/a", "o/b")
	tr.press("4")
	_, _ = tr.Update(keyMsg("enter"))
	tr.press(">", "q") // another repository's download
	if tr.quit || !strings.Contains(tr.screen(), "app-linux is still downloading") {
		t.Errorf("quit %v:\n%s", tr.quit, tr.screen())
	}
	tr.press("q")
	if !tr.quit {
		t.Error("q twice should quit")
	}
}

func TestSingleRepo(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	before := tv.screen()
	tv.press("<", ">", "p")
	if tv.screen() != before {
		t.Error("<, > and p should do nothing with a single repository")
	}
}

func TestReposSwitchAfterTheQuitQuestion(t *testing.T) {
	fake := newArtifactsAPI(t)
	fake.Runs["o/a"], fake.Runs["o/b"] = testRuns(), testRuns()
	tr := newTestRepos(t, fake, runsViewOptions{downloadDir: t.TempDir(), hasToken: true}, 140, 40, "o/a", "o/b")
	tr.press("4")
	_, download := tr.Update(keyMsg("enter"))
	tr.press("q")
	tr.run(download) // it ends while the question shows
	tr.press(">")
	if tr.shown != 1 || tr.quit {
		t.Errorf("after the download: repository %d, quit %v", tr.shown, tr.quit)
	}
}
