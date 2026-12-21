package runs

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

func at(clock string) time.Time {
	t, err := time.Parse(time.RFC3339, "2026-12-19T"+clock+"Z")
	if err != nil {
		panic(err)
	}
	return t
}

// testJob is a job whose third step failed and whose fourth was skipped.
func testJob() github.Job {
	return github.Job{
		ID: 7, Name: "test", Status: "completed", Conclusion: "failure",
		HTMLURL: "https://github.com/owner/repo/actions/runs/1/job/7",
		Steps: []github.Step{
			{Number: 1, Name: "Set up job", Status: "completed", Conclusion: "success",
				StartedAt: at("10:00:00"), CompletedAt: at("10:00:02")},
			{Number: 2, Name: "Run actions/checkout@v5", Status: "completed", Conclusion: "success",
				StartedAt: at("10:00:02"), CompletedAt: at("10:00:05")},
			{Number: 3, Name: "Run go test ./...", Status: "completed", Conclusion: "failure",
				StartedAt: at("10:00:05"), CompletedAt: at("10:00:10")},
			{Number: 4, Name: "Run deploy", Status: "completed", Conclusion: "skipped"},
			{Number: 5, Name: "Complete job", Status: "completed", Conclusion: "success",
				StartedAt: at("10:00:10"), CompletedAt: at("10:00:11")},
		},
	}
}

const testLog = "\ufeff2026-12-19T10:00:00.1000000Z Current runner version: '2.330.0'\n" +
	"2026-12-19T10:00:00.2000000Z ##[group]Operating System\n" +
	"2026-12-19T10:00:00.3000000Z Ubuntu\n" +
	"2026-12-19T10:00:00.4000000Z ##[endgroup]\n" +
	"2026-12-19T10:00:02.5000000Z ##[group]Run actions/checkout@v5\n" +
	"2026-12-19T10:00:02.6000000Z with:\n" +
	"2026-12-19T10:00:02.7000000Z ##[endgroup]\n" +
	"2026-12-19T10:00:04.0000000Z Syncing repository\n" +
	"2026-12-19T10:00:05.5000000Z ##[group]Run go test ./...\n" +
	"2026-12-19T10:00:05.6000000Z ##[endgroup]\n" +
	"2026-12-19T10:00:09.0000000Z --- FAIL: TestX\r\n" +
	"2026-12-19T10:00:09.5000000Z ##[error]Process completed with exit code 1.\n" +
	"2026-12-19T10:00:10.5000000Z Cleaning up orphan processes"

func stepTexts(s stepLog) []string {
	var texts []string
	for _, l := range s.lines {
		texts = append(texts, l.text)
	}
	return texts
}

func TestParseJobLogSplitsSteps(t *testing.T) {
	log, err := parseJobLog(strings.NewReader(testLog), testJob())
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"Current runner version: '2.330.0'", "##[group]Operating System", "Ubuntu", "##[endgroup]"},
		{"##[group]Run actions/checkout@v5", "with:", "##[endgroup]", "Syncing repository"},
		{"##[group]Run go test ./...", "##[endgroup]", "--- FAIL: TestX", "##[error]Process completed with exit code 1."},
		nil,
		{"Cleaning up orphan processes"},
	}
	if len(log.steps) != len(want) {
		t.Fatalf("got %d steps, want %d", len(log.steps), len(want))
	}
	for i, s := range log.steps {
		if got := stepTexts(s); strings.Join(got, "|") != strings.Join(want[i], "|") {
			t.Errorf("step %d lines = %q, want %q", s.step.Number, got, want[i])
		}
	}
	if got := log.steps[0].lines[0].time; !got.Equal(at("10:00:00").Add(100 * time.Millisecond)) {
		t.Errorf("first line time = %v", got)
	}
}

func TestParseJobLogWithoutSteps(t *testing.T) {
	j := github.Job{Name: "build", Status: "completed", Conclusion: "success"}
	log, err := parseJobLog(strings.NewReader("no timestamp\n\nlast"), j)
	if err != nil {
		t.Fatal(err)
	}
	if len(log.steps) != 1 || log.steps[0].step.Name != "build" {
		t.Fatalf("steps = %+v, want one step named after the job", log.steps)
	}
	if got := stepTexts(log.steps[0]); strings.Join(got, "|") != "no timestamp||last" {
		t.Errorf("lines = %q", got)
	}
	if !log.steps[0].lines[0].time.IsZero() {
		t.Error("a line without a timestamp should have no time")
	}
}

func TestParseJobLogLimits(t *testing.T) {
	long := strings.Repeat("é", maxLineBytes) // 2 bytes each
	log, err := parseJobLog(strings.NewReader("2026-12-19T10:00:00.0000000Z "+long+"\nnext\n"), github.Job{Name: "j"})
	if err != nil {
		t.Fatal(err)
	}
	s := log.steps[0]
	if !s.truncated || len(s.lines) != 2 || s.lines[1].text != "next" {
		t.Fatalf("truncated = %v, %d lines", s.truncated, len(s.lines))
	}
	if text := s.lines[0].text; len(text) > maxLineBytes+10 || !strings.HasSuffix(text, "é …") {
		t.Errorf("long line kept %d bytes, ending %q", len(text), text[len(text)-8:])
	}
}

type failingReader struct{ data io.Reader }

func (r failingReader) Read(p []byte) (int, error) {
	n, err := r.data.Read(p)
	if errors.Is(err, io.EOF) {
		return n, errors.New("connection reset")
	}
	return n, err
}

func TestParseJobLogReadError(t *testing.T) {
	_, err := parseJobLog(failingReader{strings.NewReader("line\n")}, github.Job{Name: "j"})
	if err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Errorf("err = %v, want the read error", err)
	}
}

func TestSanitizeLogText(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain", "hello", "hello"},
		{"colors are kept and reset", "\x1b[31mred\x1b[0m text", "\x1b[31mred\x1b[0m text\x1b[0m"},
		{"cursor moves are dropped", "a\x1b[2Kb\x1b[1Ac", "abc"},
		{"private modes are dropped", "a\x1b[?25lb", "ab"},
		{"hyperlinks are dropped", "\x1b]8;;https://x\x07link\x1b]8;;\x1b\\", "link"},
		{"carriage return keeps the last redraw", "10%\r50%\r100%", "100%"},
		{"trailing carriage return", "done\r", "done"},
		{"tabs", "a\tb", "a       b"},
		{"control characters", "bell\x07 nul\x00", "bell nul"},
		{"invalid UTF-8", "a\xffb", "a�b"},
		{"unterminated sequence", "a\x1b[31", "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeLogText(tc.in); got != tc.want {
				t.Errorf("sanitizeLogText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRenderLogLine(t *testing.T) {
	loc := time.FixedZone("test", 2*60*60)
	for _, tc := range []struct {
		text, want string
		isError    bool
	}{
		{"plain", "plain", false},
		{"##[error]boom", "Error: boom", true},
		{"##[warning]careful", "Warning: careful", false},
		{"##[notice]fyi", "Notice: fyi", false},
		{"##[command]/usr/bin/git version", "/usr/bin/git version", false},
		{"[command]/usr/bin/git version", "/usr/bin/git version", false},
		{"##[debug]details", "details", false},
		{"##[group]Run make", "▾ Run make", false},
		{"[INFO] not a marker", "[INFO] not a marker", false},
	} {
		line, isError, ok := renderLogLine(logLine{text: tc.text}, false, loc)
		if !ok || ansi.Strip(line) != tc.want || isError != tc.isError {
			t.Errorf("renderLogLine(%q) = %q, %v, %v; want %q, %v", tc.text, ansi.Strip(line), isError, ok,
				tc.want, tc.isError)
		}
	}
	if _, _, ok := renderLogLine(logLine{text: "##[endgroup]"}, false, loc); ok {
		t.Error("##[endgroup] should not be shown")
	}
	line, _, _ := renderLogLine(logLine{time: at("10:00:05"), text: "x"}, true, loc)
	if got := ansi.Strip(line); got != "12:00:05 x" {
		t.Errorf("with timestamps = %q, want the local time of day", got)
	}
}

func TestHighlight(t *testing.T) {
	line := "\x1b[31mError\x1b[0m: an error happened"
	got, ok := highlight(line, "ERROR")
	if !ok {
		t.Fatal("no match")
	}
	want := "\x1b[31m" + highlightOn + "Error" + highlightOff + "\x1b[0m: an " + highlightOn + "error" + highlightOff +
		" happened"
	if got != want {
		t.Errorf("highlight = %q, want %q", got, want)
	}
	if _, ok := highlight(line, "31m"); ok {
		t.Error("escape sequences should not match")
	}
	if got, ok := highlight("abc", "x"); ok || got != "abc" {
		t.Errorf("no match: got %q, %v", got, ok)
	}
}
