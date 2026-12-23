// Package cmdutil holds what every command shares: output and its colours, the logger, the global flags and
// the lazily created GitHub client.
package cmdutil

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/cli/go-gh/v2/pkg/auth"
	"github.com/spf13/cobra"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

const tokenNotProvidedMsg = `GitHub connection token not provided.
You might not be able to make the changes to remote repositories, and you will hit API rate limits quickly.
You can provide it using the GH_TOKEN/GITHUB_TOKEN environment variables, the --github-token option,
or by logging in with "gh auth login".`

// App holds the global options and dependencies shared by all commands.
type App struct {
	Stdout, Stderr io.Writer
	Color          Styler // for stdout
	ErrColor       Styler // for stderr
	Log            *Logger
	// Interactive is set when stdin and stdout are a terminal, which the runs view needs.
	Interactive bool

	Verbose   int
	RepoArg   string
	Token     string
	MajorOnly bool

	// ResolveToken returns the token to use (flagToken when set) and the GitHub host it is for.
	ResolveToken func(flagToken string) (token, host string)
	NewAPI       func(token, host string) (github.API, error)

	apiOnce  sync.Once
	api      github.API
	apiErr   error
	apiHost  string // the GitHub host api is for
	hasToken bool   // api sends a token
}

// New returns an App that writes to stdout and stderr, in colour where color and errColor say so.
func New(stdout, stderr io.Writer, color, errColor bool) *App {
	return &App{
		Stdout:       stdout,
		Stderr:       stderr,
		Color:        Styler(color),
		ErrColor:     Styler(errColor),
		Log:          NewLogger(stderr, Styler(errColor)),
		ResolveToken: resolveToken,
		NewAPI:       github.New,
	}
}

// resolveToken uses, in order: --github-token, GH_TOKEN/GITHUB_TOKEN, gh's config and `gh auth token`.
func resolveToken(flagToken string) (string, string) {
	host, _ := auth.DefaultHost()
	if flagToken != "" {
		return flagToken, host
	}
	token, _ := auth.TokenForHost(host)
	return token, host
}

// GitHub returns the API client, creating it on first use so that local-only commands never need a token.
func (a *App) GitHub() (github.API, error) {
	a.apiOnce.Do(func() {
		token, host := a.ResolveToken(a.Token)
		if token == "" {
			fmt.Fprintln(a.Stderr, a.ErrColor.Style(tokenNotProvidedMsg, Yellow))
		}
		a.apiHost, a.hasToken = host, token != ""
		a.api, a.apiErr = a.NewAPI(token, host)
	})
	return a.api, a.apiErr
}

// APIHost returns the GitHub host the API client is for, once GitHub has been called.
func (a *App) APIHost() string { return a.apiHost }

// HasToken reports whether the API client sends a token, once GitHub has been called.
func (a *App) HasToken() bool { return a.hasToken }

// AddGlobalFlags adds the flags every command takes to cmd, the root: --verbose, --repo, --github-token and
// --major-only. It also sets cmd.PersistentPreRun, which applies --verbose to the logger: a hook set on cmd later
// replaces it, and cobra runs a subcommand's own PersistentPreRun instead of it.
func (a *App) AddGlobalFlags(cmd *cobra.Command) {
	cmd.PersistentPreRun = func(*cobra.Command, []string) { a.Log.SetVerbosity(a.Verbose) }
	flags := cmd.PersistentFlags()
	flags.CountVarP(&a.Verbose, "verbose", "v", "Increase verbosity: -v shows progress, -vv debug details")
	flags.StringVar(&a.RepoArg, "repo", ".", "Repository to analyze, a local directory or OWNER/REPO")
	flags.StringVar(&a.Token, "github-token", "",
		`GitHub token to use. Defaults to GH_TOKEN or GITHUB_TOKEN, then to "gh auth token"`)
	flags.BoolVarP(&a.MajorOnly, "major-only", "m", false,
		"Update major versions only, e.g., v1.2.3 will not be upgraded to v1.2.4 but to v2")
}

var remoteRepoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+$`)

// IsRemoteRepoName reports whether s, a --repo value, names a GitHub repository (OWNER/REPO), not a directory.
func IsRemoteRepoName(s string) bool {
	return remoteRepoPattern.MatchString(s) && !strings.HasSuffix(s, "/.") && !strings.HasSuffix(s, "/..")
}

// FindGitRoot returns the closest directory at or above dir that contains .git, or "" if there is none.
func FindGitRoot(dir string) string {
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
