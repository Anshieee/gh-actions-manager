package runs

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitClone makes a git repository at dir/path whose origin is url, unless that is "".
func gitClone(t *testing.T, dir, path, url string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := filepath.Join(dir, filepath.FromSlash(path))
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if url == "" {
		return
	}
	if out, err := exec.Command("git", "-C", root, "remote", "add", "origin", url).CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v: %s", err, out)
	}
}

func clonesText(clones []clone) string {
	var out []string
	for _, c := range clones {
		out = append(out, c.name+"="+c.repo)
	}
	return strings.Join(out, " ")
}

func TestFindClones(t *testing.T) {
	dir, elsewhere := t.TempDir(), t.TempDir()
	url := func(name string) string { return "https://github.com/" + name + ".git" }
	gitClone(t, dir, "zeta", url("o/zeta"))
	gitClone(t, dir, "zeta/sub", url("o/submodule")) // in a clone
	gitClone(t, dir, "org/app", url("o/app"))
	gitClone(t, dir, "org/deep/lib", url("o/lib"))
	gitClone(t, dir, "org/deep/er/no", url("o/too-deep"))
	gitClone(t, dir, ".hidden", url("o/hidden"))
	gitClone(t, dir, "node_modules/x", url("o/node"))
	gitClone(t, dir, "vendor/x", url("o/vendored"))
	gitClone(t, dir, "local", "")
	gitClone(t, dir, "gitlab", "https://gitlab.com/o/r.git")
	gitClone(t, dir, "org/copy", url("O/Zeta")) // sorts before zeta
	gitClone(t, elsewhere, "linked", url("o/linked"))
	if err := os.Symlink(filepath.Join(elsewhere, "linked"), filepath.Join(dir, "link")); err != nil {
		t.Logf("no links here: %v", err)
	}
	clones, stopped, err := findClones(dir, "github.com", maxFolders)
	if err != nil || stopped {
		t.Fatalf("stopped %v, %v", stopped, err)
	}
	if got, want := clonesText(clones), "org/app=o/app org/copy=O/Zeta org/deep/lib=o/lib"; got != want {
		t.Errorf("clones %s, want %s", got, want)
	}
}

func TestFindClonesStops(t *testing.T) {
	dir := t.TempDir()
	gitClone(t, dir, "a", "https://github.com/o/a")
	for i := range 20 {
		if err := os.Mkdir(filepath.Join(dir, fmt.Sprintf("f%02d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if clones, stopped, err := findClones(dir, "github.com", 10); err != nil || !stopped || len(clones) != 1 {
		t.Errorf("limit 10: %v, stopped %v, %v", clones, stopped, err)
	}
	if clones, stopped, err := findClones(dir, "github.com", 21); err != nil || stopped || len(clones) != 1 {
		t.Errorf("limit 21: %v, stopped %v, %v", clones, stopped, err)
	}
	if clones, _, err := findClones(t.TempDir(), "github.com", maxFolders); err != nil || len(clones) != 0 {
		t.Errorf("an empty folder: %v, %v", clones, err)
	}
}

func TestRepositories(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := repositories(dir, "github.com"); err == nil || !strings.Contains(err.Error(),
		"no GitHub repository in "+dir+" or in its sub-folders, 3 levels down: use --repo OWNER/REPO") {
		t.Errorf("none: %v", err)
	}
	gitClone(t, dir, "one", "https://github.com/o/one")
	gitClone(t, dir, "one/inner", "https://github.com/o/inner")
	for _, arg := range []string{dir, filepath.Join(dir, "one"), "o/one"} {
		if clones, _, err := repositories(arg, "github.com"); err != nil || len(clones) != 1 || clones[0].repo != "o/one" {
			t.Errorf("%s: %v, %v", arg, clones, err)
		}
	}
	gitClone(t, dir, "two", "https://github.com/o/two")
	clones, _, err := repositories(dir, "github.com")
	if err != nil || clonesText(clones) != "one=o/one two=o/two" {
		t.Errorf("two: %v, %v", clones, err)
	}
	if _, first := newView(newReposAPI(), clones, runsViewOptions{}); !first.oneOfSeveral || first.repo != "o/one" {
		t.Errorf("first view: %+v", first.repo)
	}
	if _, first := newView(newReposAPI(), clones[:1], runsViewOptions{}); first.oneOfSeveral {
		t.Error("a single repository should have nothing to choose from")
	}
}
