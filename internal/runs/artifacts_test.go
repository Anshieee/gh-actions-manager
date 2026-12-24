package runs

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/cli/go-gh/v2/pkg/api"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github/githubtest"
)

func artifact(id int64, name string) github.Artifact {
	return github.Artifact{ID: id, Name: name, Size: 12_345_678, ExpiresAt: at("10:05:00").Add(89*24*time.Hour + time.Hour)}
}

// zipOf makes a zip of name, content pairs. A name that starts with -> is a link to its content.
func zipOf(t *testing.T, entries ...string) string {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i := 0; i < len(entries); i += 2 {
		h := &zip.FileHeader{Name: entries[i], Method: zip.Store}
		h.SetMode(0o644)
		if link, ok := strings.CutPrefix(entries[i], "->"); ok {
			h.Name = link
			h.SetMode(0o777 | fs.ModeSymlink)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(entries[i+1]))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func newArtifactsAPI(t *testing.T) *githubtest.Fake {
	fake := newTestRunsAPI()
	expired := artifact(52, "old")
	expired.Expired, expired.ExpiresAt = true, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	fake.Artifacts[1] = []github.Artifact{artifact(50, "app-linux"), artifact(51, "coverage"), expired}
	fake.Zips[50] = zipOf(t, "bin/app", "binary", "README", "hello")
	fake.Zips[51] = zipOf(t, "c.txt", "90%")
	return fake
}

func newDownloadView(t *testing.T, fake *githubtest.Fake, width, height int) (*testView, string) {
	t.Helper()
	dir := t.TempDir()
	return newTestViewWith(t, fake, runsViewOptions{limit: 50, downloadDir: dir, hasToken: true}, width, height), dir
}

func files(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel, _ := filepath.Rel(dir, p); !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, " ")
}

func TestArtifactsPane(t *testing.T) {
	for _, size := range [][2]int{{140, 40}, {80, 40}} {
		tv := newTestView(t, newArtifactsAPI(t), size[0], size[1])
		screen := tv.screen()
		for _, want := range []string{"[4] Artifacts · 3", "app-linux", "12.3 MB · expires in 89d", "expired"} {
			if !strings.Contains(screen, want) {
				t.Errorf("%v: screen lacks %q:\n%s", size, want, screen)
			}
		}
		if l := tv.layout(); l.artifacts.h != 5 {
			t.Errorf("%v: artifacts %+v, want 3 rows", size, l.artifacts)
		}
		tv.press("down") // run 2 has none
		if screen := tv.screen(); strings.Contains(screen, "Artifacts") {
			t.Errorf("%v: a run without artifacts:\n%s", size, screen)
		}
	}
	if screen := newTestView(t, newTestRunsAPI(), 140, 40).screen(); strings.Contains(screen, "Artifacts") {
		t.Errorf("without artifacts:\n%s", screen)
	}
}

func TestArtifactsPaneHeight(t *testing.T) {
	fake := newArtifactsAPI(t)
	for i := range 10 {
		fake.Artifacts[1] = append(fake.Artifacts[1], artifact(int64(60+i), fmt.Sprintf("a%d", i)))
	}
	for _, tc := range []struct{ w, h, want int }{
		{140, 60, 8},               // at most 6 rows
		{140, 24, 5},               // the jobs keep 3 rows: 10 lines, less 5
		{140, 21, 4}, {140, 19, 3}, // one row
		{140, 17, 0}, // no room
		{80, 60, 8}, {80, 22, 4}, {80, 18, 3}, {80, 13, 0},
	} {
		tv := newTestView(t, fake, tc.w, tc.h)
		tv.screen()
		l := tv.layout()
		if l.artifacts.h != tc.want {
			t.Errorf("%dx%d: %+v, want artifacts %d high", tc.w, tc.h, l, tc.want)
		}
		if l.artifacts.h > 0 && (l.jobs.h < 5 && l.side || l.log.h < 5) {
			t.Errorf("%dx%d: a pane lost its 3 rows: %+v", tc.w, tc.h, l)
		}
	}
	// Zoomed, or on a window too short for every pane, it shows when it has the focus.
	tv := newTestView(t, fake, 140, 9)
	tv.press("4")
	if !strings.Contains(tv.screen(), "[4] Artifacts") {
		t.Errorf("short window:\n%s", tv.screen())
	}
	tv = newTestView(t, fake, 140, 17)
	tv.press("4")
	if tv.focus != paneRuns || footer(tv) != "No room for the artifacts of CI #12: zoom (z), or enlarge the window" {
		t.Errorf("no room: focus %d, status %q", tv.focus, footer(tv))
	}
	tv.press("z", "4")
	if !strings.Contains(tv.screen(), "[4] Artifacts") {
		t.Errorf("zoomed:\n%s", tv.screen())
	}
	tv.press("z")
	if tv.focus != paneJobs {
		t.Errorf("out of the zoom, without room: focus %d, want the jobs", tv.focus)
	}
}

func TestArtifactsFocus(t *testing.T) {
	tv := newTestView(t, newArtifactsAPI(t), 140, 40)
	tv.press("tab", "tab", "tab")
	if tv.focus != paneArtifacts {
		t.Errorf("tab from the log: focus %d", tv.focus)
	}
	tv.press("tab", "shift+tab")
	if tv.focus != paneArtifacts {
		t.Errorf("shift+tab from the runs: focus %d", tv.focus)
	}
	tv.press("1", "4", "j", "G", "k", "g", "j")
	if tv.artifactList.index != 1 || !strings.Contains(footer(tv), "↑↓ select · enter download") {
		t.Errorf("index %d, footer %q", tv.artifactList.index, footer(tv))
	}
	tv.wheel(10, 3, tea.MouseWheelDown) // to run 2, without artifacts
	if tv.focus != paneJobs {
		t.Errorf("the pane went away: focus %d, want the jobs", tv.focus)
	}
	tv.press("tab", "tab")
	if tv.focus != paneRuns {
		t.Errorf("tab should skip the hidden pane: focus %d", tv.focus)
	}
	tv.press("4")
	if tv.focus != paneRuns || footer(tv) != "CI #11 has no artifacts" {
		t.Errorf("focus %d, status %q", tv.focus, footer(tv))
	}
	delete(tv.artifacts, 2)
	tv.press("4")
	if footer(tv) != "Loading the artifacts of CI #11…" {
		t.Errorf("status %q", footer(tv))
	}
}

func TestArtifactsMouse(t *testing.T) {
	fake := newArtifactsAPI(t)
	tv, dir := newDownloadView(t, fake, 140, 40)
	l := tv.layout()
	y := 1 + l.runs.h + l.jobs.h + 1
	tv.click(10, y+1)
	if tv.focus != paneArtifacts || tv.artifactList.index != 1 {
		t.Errorf("click: focus %d, index %d", tv.focus, tv.artifactList.index)
	}
	tv.click(10, y+1)
	tv.wheel(10, y, tea.MouseWheelDown)
	if tv.artifactList.index != 2 {
		t.Errorf("wheel: index %d", tv.artifactList.index)
	}
	if fake.CallCount("DownloadArtifact") != 0 || files(t, dir) != "" {
		t.Error("the mouse downloaded something")
	}
}

func TestArtifactsLoading(t *testing.T) {
	fake := newArtifactsAPI(t)
	fake.Errs["ListArtifacts"] = fmt.Errorf("HTTP 500")
	tv := newTestView(t, fake, 140, 40)
	if strings.Contains(tv.screen(), "HTTP 500") || strings.Contains(tv.screen(), "Artifacts") {
		t.Errorf("an error should show nothing:\n%s", tv.screen())
	}
	delete(fake.Errs, "ListArtifacts")
	tv.send(refreshTickMsg{})
	if len(tv.shownArtifacts()) != 3 {
		t.Error("the next refresh should try again")
	}
	calls := fake.CallCount("ListArtifacts")
	tv.send(refreshTickMsg{}) // the run has completed: nothing to reload
	tv.press("down", "up")
	if got := fake.CallCount("ListArtifacts") - calls; got != 1 {
		t.Errorf("%d more requests, want one, for run 2", got)
	}
	fake.Errs["ListArtifacts"] = fmt.Errorf("HTTP 500")
	tv.press("4", "j", "R")
	if len(tv.shownArtifacts()) != 3 || tv.artifactList.index != 1 {
		t.Error("an error should keep the list")
	}
	// Another run's are kept, not shown.
	tv.send(artifactsMsg{runID: 2, artifacts: []github.Artifact{artifact(90, "other")}})
	if strings.Contains(tv.screen(), "other") || len(tv.artifacts[2].list) != 1 {
		t.Errorf("another run's artifacts:\n%s", tv.screen())
	}
}

func TestDownload(t *testing.T) {
	fake := newArtifactsAPI(t)
	tv, dir := newDownloadView(t, fake, 140, 40)
	tv.press("4", "enter")
	if got := footer(tv); got != "Downloaded app-linux to ./app-linux (2 files)" {
		t.Errorf("status %q", got)
	}
	if got := files(t, dir); got != "app-linux/README app-linux/bin/app" {
		t.Errorf("files: %s", got)
	}
	if content, _ := os.ReadFile(filepath.Join(dir, "app-linux", "bin", "app")); string(content) != "binary" {
		t.Errorf("content %q", content)
	}
	tv.press("enter")
	if got := footer(tv); got != "./app-linux already exists: move it to download app-linux again" {
		t.Errorf("status %q", got)
	}
	tv.press("G", "enter")
	if got := footer(tv); got != "old expired on Dec 1" {
		t.Errorf("status %q", got)
	}
	if n := fake.CallCount("DownloadArtifact"); n != 1 {
		t.Errorf("%d downloads", n)
	}
}

func TestDownloadRefusals(t *testing.T) {
	httpErr := func(status int, message string) error { return &api.HTTPError{StatusCode: status, Message: message} }
	for _, tc := range []struct {
		name, artifact, zip string
		err                 error
		noToken             bool
		want                string
	}{
		{name: "gone", err: httpErr(http.StatusGone, "Gone"), want: "app-linux has expired"},
		{name: "no token", err: httpErr(401, "Requires authentication"), noToken: true,
			want: "Downloading an artifact needs a token: run gh auth login, or pass --github-token"},
		{name: "refused", err: httpErr(403, "Resource not accessible"), want: "Can't download app-linux: Resource not accessible"},
		{name: "name ..", artifact: "..", want: `Can't download an artifact named ".."`},
		{name: "name with /", artifact: "a/b", want: `Can't download an artifact named "a/b"`},
		{name: `name with \`, artifact: `a\b`, want: `Can't download an artifact named "a\\b"`},
		{name: "outside", zip: zipOf(t, "ok", "1", "../evil", "2"), want: "app-linux has a file outside its folder: ../evil"},
		{name: "windows outside", zip: zipOf(t, `..\evil`, "2"), want: `app-linux has a file outside its folder: ..\evil`},
		{name: "absolute", zip: zipOf(t, "/evil", "2"), want: "app-linux has a file outside its folder: /evil"},
		{name: "link", zip: zipOf(t, "->evil", "/etc/passwd"), want: "app-linux has a file outside its folder: evil"},
		{name: "not a zip", zip: "oops", want: "Can't download app-linux: zip: not a valid zip file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newArtifactsAPI(t)
			if tc.artifact != "" {
				fake.Artifacts[1][0].Name = tc.artifact
			}
			if tc.zip != "" {
				fake.Zips[50] = tc.zip
			}
			if tc.err != nil {
				fake.Errs["DownloadArtifact"] = tc.err
			}
			dir := t.TempDir()
			tv := newTestViewWith(t, fake, runsViewOptions{limit: 50, downloadDir: dir, hasToken: !tc.noToken}, 160, 40)
			tv.press("4", "enter")
			if got := footer(tv); got != tc.want {
				t.Errorf("status %q, want %q", got, tc.want)
			}
			if got := files(t, dir); got != "" {
				t.Errorf("left behind: %s", got)
			}
			if len(tv.downloads.active) != 0 {
				t.Error("the download is still listed as running")
			}
		})
	}
}

// startBigDownload starts a download that takes several messages, and handles the first.
func startBigDownload(t *testing.T) (tv *testView, dir string, next tea.Cmd) {
	t.Helper()
	fake := newArtifactsAPI(t)
	fake.Artifacts[1][0].Size = 4 * downloadChunk
	fake.Zips[50] = zipOf(t, "big", strings.Repeat("x", 3*downloadChunk))
	tv, dir = newDownloadView(t, fake, 140, 40)
	tv.press("4")
	_, start := tv.Update(keyMsg("enter"))
	_, next = tv.Update(start())
	return tv, dir, next
}

func TestDownloadProgress(t *testing.T) {
	tv, dir, next := startBigDownload(t)
	if !strings.Contains(tv.screen(), "12.") && !strings.Contains(tv.screen(), "downloading 0%") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	_, next = tv.Update(next())
	if !strings.Contains(tv.screen(), "downloading 25%") {
		t.Errorf("screen:\n%s", tv.screen())
	}
	if got := files(t, dir); strings.HasPrefix(got, "app-linux") || !strings.HasPrefix(got, ".app-linux.download-") {
		t.Errorf("while downloading: %s", got)
	}
	tv.press("enter")
	if footer(tv) != "app-linux is already downloading" {
		t.Errorf("status %q", footer(tv))
	}
	// Another one at the same time.
	tv.press("j", "enter")
	if footer(tv) != "Downloaded coverage to ./coverage (1 file)" {
		t.Errorf("status %q", footer(tv))
	}
	tv.run(next)
	if got := files(t, dir); got != "app-linux/big coverage/c.txt" {
		t.Errorf("files: %s", got)
	}
}

func TestDownloadFolderThatAppeared(t *testing.T) {
	tv, dir, next := startBigDownload(t)
	if err := os.Mkdir(filepath.Join(dir, "app-linux"), 0o755); err != nil {
		t.Fatal(err)
	}
	tv.run(next)
	if footer(tv) != "./app-linux already exists: move it to download app-linux again" || files(t, dir) != "" {
		t.Errorf("status %q, files %s", footer(tv), files(t, dir))
	}
}

func TestQuitWhileDownloading(t *testing.T) {
	tv, dir, next := startBigDownload(t)
	tv.press("q")
	if tv.quit || footer(tv) != "app-linux is still downloading: q again to quit and drop it" {
		t.Fatalf("quit %v, footer %q", tv.quit, footer(tv))
	}
	tv.press("1")
	if tv.focus != paneArtifacts || strings.Contains(footer(tv), "q again") {
		t.Errorf("another key should only cancel the question: focus %d, footer %q", tv.focus, footer(tv))
	}
	tv.press("q", "q")
	if !tv.quit {
		t.Error("q twice should quit")
	}
	tv.downloads.stop()
	if got := files(t, dir); got != "" {
		t.Errorf("left behind: %s", got)
	}
	next() // a chunk that was on its way
	if got := files(t, dir); got != "" {
		t.Errorf("written after the end: %s", got)
	}

	tv, _, _ = startBigDownload(t)
	tv.press("ctrl+c")
	if !tv.quit {
		t.Error("ctrl+c should quit at once")
	}
	tv.downloads.stop()
}

func TestArtifactFormatting(t *testing.T) {
	now := at("12:00:00")
	for _, tc := range []struct{ got, want string }{
		{formatSize(999), "999 B"}, {formatSize(1500), "1.5 KB"}, {formatSize(12_345_678), "12.3 MB"},
		{formatSize(2_000_000_000), "2.0 GB"}, {formatSize(999_999), "1.0 MB"},
		{expiry(github.Artifact{ExpiresAt: now.Add(5*time.Hour + time.Minute)}, now), "expires in 5h"},
		{expiry(github.Artifact{ExpiresAt: now.Add(5 * time.Minute)}, now), "expires in 5m"},
		{expiry(github.Artifact{ExpiresAt: now.Add(-time.Minute)}, now), "expired"},
		{expiry(github.Artifact{}, now), ""},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}
