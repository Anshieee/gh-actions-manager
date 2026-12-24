package runs

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github/githubtest"
)

const (
	fileSHA  = "a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0"
	fileSHA2 = "ffffffffffffffffffffffffffffffffffffffff"
)

// ciFile has 60 lines: lint is on line 4, test on 20, named on 40, with the name "Build it", and expr on 50.
func ciFile() string {
	lines := make([]string, 60)
	for i := range lines {
		lines[i] = fmt.Sprintf("    # line %d", i+1)
	}
	lines[0], lines[1], lines[2] = "name: CI", "on: push", "jobs:"
	lines[3], lines[4] = "  lint:", "    runs-on: ubuntu-latest"
	lines[19], lines[20] = "  test:", "    runs-on: ubuntu-latest"
	lines[39], lines[40] = "  named:", "    name: Build it"
	lines[49], lines[50] = "  expr:", "    name: On ${{ matrix.os }}"
	return strings.Join(lines, "\n") + "\n"
}

func newFileAPI() *githubtest.Fake {
	api := newTestRunsAPI()
	runs := testRuns()
	for i := range runs {
		runs[i].Path, runs[i].HeadSHA = ".github/workflows/ci.yml", fileSHA
	}
	runs[1].HeadSHA = fileSHA2
	api.Runs["owner/repo"] = runs
	api.AddFileAt("owner/repo", ".github/workflows/ci.yml", fileSHA, ciFile())
	api.AddFileAt("owner/repo", ".github/workflows/ci.yml", fileSHA2, "name: the other commit's\n")
	return api
}

func TestWorkflowFileToggle(t *testing.T) {
	api := newFileAPI()
	tv := newTestView(t, api, 140, 20)
	tv.press("3", "/")
	tv.typeText("FAIL")
	tv.press("enter")
	logOffset, query := tv.viewport.YOffset(), tv.query

	tv.press("1", "v")
	screen := tv.screen()
	for _, want := range []string{"[3] Workflow · .github/workflows/ci.yml @ a1b2c3d", "20    test:", "21      runs-on"} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}
	if tv.focus != paneRuns {
		t.Errorf("v moved the focus to %d", tv.focus)
	}
	if top := tv.file.lineAtTop(); top != 19 {
		t.Errorf("file at line %d, want the failed job's definition, 19", top)
	}
	tv.press("v")
	if tv.fileShown || tv.viewport.YOffset() != logOffset || tv.query != query {
		t.Errorf("v again: file %v, log at %d (was %d), query %q", tv.fileShown, tv.viewport.YOffset(), logOffset, tv.query)
	}
	tv.press("v")
	if n := api.CallCount("GetFileAt"); n != 1 {
		t.Errorf("the file was requested %d times, want once", n)
	}
}

func TestWorkflowFileFollowsTheSelection(t *testing.T) {
	api := newFileAPI()
	tv := newTestView(t, api, 140, 20)
	tv.press("v", "2", "up") // lint
	if top := tv.file.lineAtTop(); tv.selectedJobName() != "lint" || top != 3 {
		t.Errorf("job %q: file at line %d, want 3", tv.selectedJobName(), top)
	}
	// Refreshing doesn't scroll back to the job; selecting one of its steps does.
	tv.press("3", "G", "R")
	if top := tv.file.lineAtTop(); top < 30 {
		t.Errorf("a refresh scrolled the file to %d", top)
	}
	tv.press("2", "right", "down")
	if top := tv.file.lineAtTop(); top != 3 {
		t.Errorf("a step: file at line %d, want its job's, 3", top)
	}
	tv.press("1", "down")
	if screen := tv.screen(); !strings.Contains(screen, "the other commit's") || !strings.Contains(screen, "@ fffffff") {
		t.Errorf("another run should show its own file:\n%s", screen)
	}
	tv.press("up")
	if n := api.CallCount("GetFileAt"); n != 2 {
		t.Errorf("%d requests, want one per commit", n)
	}
}

func TestWorkflowFileJobLine(t *testing.T) {
	f := parseWorkflowFile([]byte(ciFile()))
	for name, want := range map[string]int{
		"lint": 3, "test": 19, "Build it": 39, "test (ubuntu, 3.12)": 19, "test / push": 19, "Build it (a / b)": 39,
		"On ${{ matrix.os }}": 0, "On ubuntu": 0, "unknown": 0, "": 0,
	} {
		if got := f.jobLine(name); got != want {
			t.Errorf("jobLine(%q) = %d, want %d", name, got, want)
		}
	}
	if f := parseWorkflowFile([]byte("jobs: [\n")); len(f.jobs) != 0 || len(f.lines) != 1 {
		t.Errorf("a file that isn't YAML: %+v", f)
	}
}

func TestWorkflowFileKeys(t *testing.T) {
	tv := newTestView(t, newFileAPI(), 140, 20)
	tv.press("v", "3", "g")
	for _, step := range []struct {
		key  string
		line int
	}{{"]", 3}, {"]", 19}, {"]", 39}, {"[", 19}, {"[", 3}} {
		tv.press(step.key)
		if top := tv.file.lineAtTop(); top != step.line {
			t.Errorf("%s: at line %d, want %d", step.key, top, step.line)
		}
	}
	tv.press("e", "E", "t")
	if top := tv.file.lineAtTop(); top != 3 || tv.status != "" || tv.timestamps {
		t.Errorf("e E t: at line %d, status %q, times %v", top, tv.status, tv.timestamps)
	}
	// The search finds text, not line numbers, and leaves the log's search alone.
	tv.press("/")
	tv.typeText("line 5")
	tv.press("enter")
	if len(tv.file.matches) != 8 || tv.query != "" { // 6 to 9 aside: 52 to 59
		t.Errorf("%d matches, log's query %q", len(tv.file.matches), tv.query)
	}
	if !strings.Contains(tv.screen(), "· /line 5 (8)") {
		t.Errorf("the title lacks the search:\n%s", tv.screen())
	}
	tv.press("esc", "/")
	tv.typeText("19")
	tv.press("enter")
	if len(tv.file.matches) != 1 || tv.file.query != "19" { // "# line 19", not the gutter's 19
		t.Errorf("%d matches of 19", len(tv.file.matches))
	}
	tv.press("esc", "w")
	if tv.file.query != "" || !strings.Contains(tv.screen(), "· wrapped") {
		t.Errorf("query %q:\n%s", tv.file.query, tv.screen())
	}
	tv.press("g")
	tv.wheel(80, 5, 5) // tea.MouseWheelDown
	if tv.file.viewport.YOffset() != 3 {
		t.Errorf("the wheel scrolled the file to %d, want 3", tv.file.viewport.YOffset())
	}
}

func TestWorkflowFileLongLines(t *testing.T) {
	api := newFileAPI()
	long := "run: " + strings.Repeat("x", 200) + "END"
	api.AddFileAt("owner/repo", ".github/workflows/ci.yml", fileSHA, "a: 1\n"+long+"\nlast: 1\n")
	tv := newTestView(t, api, 140, 30)
	tv.press("v", "3")
	for range 40 {
		tv.press("right")
	}
	if screen := tv.screen(); !strings.Contains(screen, "END") || !strings.Contains(screen, "2 ") {
		t.Errorf("the end of the long line can't be reached:\n%s", screen)
	}
	tv.press("w")
	if screen := tv.screen(); !strings.Contains(screen, "END") || !strings.Contains(screen, "3  last: 1") {
		t.Errorf("wrapped:\n%s", screen)
	}
}

func TestWorkflowFileMissing(t *testing.T) {
	for _, tc := range []struct{ path, want string }{
		{"dynamic/dependabot/dependabot-updates", "dynamic/dependabot/dependabot-updates has no workflow file in the repository"},
		{".github/workflows/gone.yml", ".github/workflows/gone.yml not found at a1b2c3d"},
	} {
		api := newFileAPI()
		api.Runs["owner/repo"][0].Path = tc.path
		tv := newTestView(t, api, 160, 30)
		tv.press("v")
		if !strings.Contains(tv.screen(), tc.want) {
			t.Errorf("screen lacks %q:\n%s", tc.want, tv.screen())
		}
		tv.press("v", "v", "R")
		if n := api.CallCount("GetFileAt"); n > 1 {
			t.Errorf("%s was requested %d times", tc.path, n)
		}
	}
}

func TestWorkflowFileError(t *testing.T) {
	api := newFileAPI()
	api.Errs["GetFileAt"] = fmt.Errorf("HTTP 500")
	tv := newTestView(t, api, 140, 30)
	tv.press("v")
	if !strings.Contains(tv.screen(), "Can't load the workflow file: HTTP 500") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	delete(api.Errs, "GetFileAt")
	tv.press("R")
	if !strings.Contains(tv.screen(), "20    test:") {
		t.Errorf("r should load the file again:\n%s", tv.screen())
	}
}

func TestWorkflowFileOfAPullRequestTarget(t *testing.T) {
	api := newFileAPI()
	api.Runs["owner/repo"][0].Event = "pull_request_target"
	tv := newTestView(t, api, 160, 30)
	tv.press("v")
	if !strings.Contains(tv.screen(), "@ a1b2c3d · may differ from what ran") {
		t.Errorf("screen:\n%s", ansi.Strip(tv.screen()))
	}
}

func TestWorkflowFileWithoutRuns(t *testing.T) {
	api := newFileAPI()
	api.Runs["owner/repo"] = []github.WorkflowRun{}
	tv := newTestView(t, api, 140, 30)
	tv.press("v", "3", "]", "/", "enter", "v")
	tv.screen()
}
