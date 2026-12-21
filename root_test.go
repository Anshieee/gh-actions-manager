package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/cmdutil"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github/githubtest"
)

type cmdResult struct {
	stdout, stderr string
	err            error
	tokenUsed      string
	apiCreated     bool
}

// runCmd runs the CLI with args against api. resolvedToken is what token resolution finds without
// --github-token.
func runCmd(t *testing.T, api *githubtest.Fake, resolvedToken string, args ...string) cmdResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	a := cmdutil.New(&stdout, &stderr, false, false)
	a.ResolveToken = func(flagToken string) (string, string) {
		if flagToken != "" {
			return flagToken, "github.com"
		}
		return resolvedToken, "github.com"
	}
	var res cmdResult
	a.NewAPI = func(token, host string) (github.API, error) {
		res.tokenUsed, res.apiCreated = token, true
		return api, nil
	}
	res.err = execute(a, normalizeLegacyArgs(args))
	res.stdout, res.stderr = stdout.String(), stderr.String()
	return res
}

// TestRootRunsUpdateActions runs update-actions through the real root: the root adds the command, the global flags
// work after its name, -v reaches the logger, and main's rewrite of -commit-msg reaches --commit-msg.
func TestRootRunsUpdateActions(t *testing.T) {
	api := githubtest.NewFake()
	api.AddRelease("actions/checkout", "v4.0.0", time.Now())
	api.AddFile("owner/repo", ".github/workflows/ci.yml", "jobs:\n  a:\n    steps:\n      - uses: actions/checkout@v3\n")
	t.Chdir(t.TempDir())
	res := runCmd(t, api, "token", "update-actions", "--repo", "owner/repo", "-v", "-u", "-commit-msg", "ci: bump")
	if res.err != nil {
		t.Fatal(res.err)
	}
	if len(api.Puts) != 1 || api.Puts[0].Message != "ci: bump" ||
		!strings.Contains(api.Puts[0].Content, "actions/checkout@v4.0.0") {
		t.Errorf("got commits %+v, want one, of ci.yml with actions/checkout@v4.0.0 and the message ci: bump", api.Puts)
	}
	if !strings.Contains(res.stderr, "INFO Found 1 workflows in owner/repo") {
		t.Errorf("stderr = %q, want -v's info lines", res.stderr)
	}
}

// TestRootRunsListWorkflowsLocally runs list-workflows through the real root, in a local clone: it needs no token.
func TestRootRunsListWorkflowsLocally(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{".git", filepath.Join(".github", "workflows")} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ci := filepath.Join(root, ".github", "workflows", "ci.yml")
	if err := os.WriteFile(ci, []byte("name: CI\non: [push]\njobs: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := runCmd(t, githubtest.NewFake(), "", "list-workflows", "--repo", root)
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.stdout != ".github/workflows/ci.yml - CI\n" {
		t.Errorf("stdout = %q, want ci.yml", res.stdout)
	}
	if res.apiCreated || strings.Contains(res.stderr, "token not provided") {
		t.Errorf("local list-workflows created the API client; stderr = %q", res.stderr)
	}
}

func TestUnknownCommand(t *testing.T) {
	res := runCmd(t, githubtest.NewFake(), "token", "analyze-orgs")
	if res.err == nil || !strings.Contains(res.err.Error(), `unknown command "analyze-orgs"`) {
		t.Errorf("got %v", res.err)
	}
}

func TestNormalizeLegacyArgs(t *testing.T) {
	got := normalizeLegacyArgs([]string{"update-actions", "-commit-msg", "msg", "-commit-msg=x", "--", "-commit-msg"})
	want := []string{"update-actions", "--commit-msg", "msg", "--commit-msg=x", "--", "-commit-msg"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestVersion(t *testing.T) {
	res := runCmd(t, githubtest.NewFake(), "", "--version")
	if want := "gh actions-manager " + currentVersion + "\n"; res.err != nil || res.stdout != want {
		t.Errorf("got %q, %v; want %q", res.stdout, res.err, want)
	}
}

func TestRunsNeedsATerminal(t *testing.T) {
	res := runCmd(t, githubtest.NewFake(), "token", "--repo", "owner/repo", "runs")
	if res.err == nil || !strings.Contains(res.err.Error(), "needs a terminal") {
		t.Errorf("err = %v, want an error about the terminal", res.err)
	}
	if res.apiCreated {
		t.Error("no request should be made")
	}
}

func TestRunsFlagErrors(t *testing.T) {
	for _, args := range [][]string{{"runs", "--limit", "0"}, {"runs", "--interval", "-1s"}} {
		if res := runCmd(t, githubtest.NewFake(), "token", args...); res.err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
	res := runCmd(t, githubtest.NewFake(), "token", "runs", "--limit", "x")
	if res.err == nil || !strings.HasSuffix(res.err.Error(), "Run 'gh actions-manager runs --help' for usage") {
		t.Errorf("--limit x: err = %v, want it to end with how to get the usage", res.err)
	}
}

func TestRootCommandOpensTheRunsView(t *testing.T) {
	res := runCmd(t, githubtest.NewFake(), "token", "--repo", "owner/repo")
	if res.err == nil || !strings.Contains(res.err.Error(), "opens the runs view, which needs a terminal") ||
		!strings.Contains(res.err.Error(), "gh actions-manager update-actions") {
		t.Errorf("err = %v, want an error about the terminal that points to update-actions", res.err)
	}
	if res.apiCreated {
		t.Error("no request should be made")
	}
	// The root command takes the runs view's flags, and no longer update-actions' ones.
	if res := runCmd(t, githubtest.NewFake(), "token", "--branch", "main", "--limit", "0"); res.err == nil ||
		!strings.Contains(res.err.Error(), "--limit must be at least 1") {
		t.Errorf("--limit 0: err = %v", res.err)
	}
	if res := runCmd(t, githubtest.NewFake(), "token", "-u"); res.err == nil ||
		!strings.Contains(res.err.Error(), "unknown shorthand flag: 'u'") {
		t.Errorf("-u: err = %v", res.err)
	}
}
