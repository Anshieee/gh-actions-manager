package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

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
