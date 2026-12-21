package runs

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPickRemote(t *testing.T) {
	for _, tc := range []struct {
		name, config, want string
	}{
		{"origin over others", "remote.mine.url git@github.com:me/fork.git\nremote.origin.url https://github.com/owner/repo.git\n",
			"owner/repo"},
		{"upstream over origin", "remote.origin.url https://github.com/me/repo\nremote.upstream.url git@github.com:owner/repo.git\n",
			"owner/repo"},
		{"gh repo set-default wins", "remote.upstream.url https://github.com/owner/repo\n" +
			"remote.origin.url ssh://git@github.com/me/repo.git\nremote.origin.gh-resolved base\n", "me/repo"},
		{"first remote on host", "remote.a.url https://gitlab.com/other/repo\nremote.b.url https://github.com/owner/repo\n" +
			"remote.c.url https://github.com/third/repo\n", "owner/repo"},
		{"dots in remote names", "remote.my.fork.url https://github.com/owner/repo\n", "owner/repo"},
		{"local paths are not repositories", "remote.origin.url ../other/repo\n", ""},
		{"other hosts", "remote.origin.url https://gitlab.com/owner/repo\n", ""},
		{"no remotes", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := pickRemote(tc.config, "github.com")
			if got != tc.want || ok != (tc.want != "") {
				t.Errorf("pickRemote = %q, %v; want %q", got, ok, tc.want)
			}
		})
	}
}

func TestGithubRepoName(t *testing.T) {
	if got, err := githubRepoName("owner/repo", "github.com"); err != nil || got != "owner/repo" {
		t.Errorf("OWNER/REPO: got %q, %v", got, err)
	}
	if _, err := githubRepoName("not a repo", "github.com"); err == nil {
		t.Error("expected an error for an argument that is neither a directory nor OWNER/REPO")
	}
	if _, err := githubRepoName(t.TempDir(), "github.com"); err == nil || !strings.Contains(err.Error(), "not in a git repository") {
		t.Errorf("directory outside git: err = %v", err)
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	sub := filepath.Join(root, "sub")
	mustMkdir(t, sub)
	if _, err := githubRepoName(sub, "github.com"); err == nil || !strings.Contains(err.Error(), "no remote") {
		t.Errorf("without remotes: err = %v", err)
	}
	git("remote", "add", "origin", "git@github.com:owner/repo.git")
	if got, err := githubRepoName(sub, "github.com"); err != nil || got != "owner/repo" {
		t.Errorf("from a subdirectory of a clone: got %q, %v", got, err)
	}
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}
