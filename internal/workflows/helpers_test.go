package workflows

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/cmdutil"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github/githubtest"
)

const sampleWorkflow = `name: CI
on: [push]
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v3.5.0
      - uses: actions/setup-python@v4.0.0
      - name: Run tests
        run: pytest
`

var now = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

func daysAgo(days int) time.Time { return now.AddDate(0, 0, -days) }

// newLocalRepo creates a git repository with .github/workflows/ci.yml containing sampleWorkflow.
func newLocalRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, ".git"))
	writeFile(t, filepath.Join(root, ".github", "workflows", "ci.yml"), sampleWorkflow)
	return root
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	mustMkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

type cmdResult struct {
	stdout, stderr string
	err            error
	tokenUsed      string
	apiCreated     bool
}

// runCmd runs the workflow-file commands with args against api, under a root with the global flags as the real one
// has. resolvedToken is what token resolution finds without --github-token.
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
	root := &cobra.Command{Use: "actions-manager", SilenceUsage: true, SilenceErrors: true}
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	a.AddGlobalFlags(root)
	root.AddCommand(NewCmds(a)...)
	root.SetArgs(args)
	res.err = root.Execute()
	res.stdout, res.stderr = stdout.String(), stderr.String()
	return res
}
