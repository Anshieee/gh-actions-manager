package runs

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	ghrepo "github.com/cli/go-gh/v2/pkg/repository"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/cmdutil"
)

// githubRepoName returns the OWNER/REPO that arg names on host. arg is what --repo takes: OWNER/REPO, or a local
// directory, whose git repository's remotes say which GitHub repository it is a clone of.
func githubRepoName(arg, host string) (string, error) {
	info, err := os.Stat(arg)
	if err != nil || !info.IsDir() {
		if cmdutil.IsRemoteRepoName(arg) {
			return arg, nil
		}
		return "", fmt.Errorf("%s is neither a local directory nor a repository in OWNER/REPO format", arg)
	}
	dir, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	root := cmdutil.FindGitRoot(dir)
	if root == "" {
		if cmdutil.IsRemoteRepoName(arg) {
			return arg, nil
		}
		return "", &notInCloneError{dir}
	}
	return cloneRepo(root, host)
}

// notInCloneError is the error of githubRepoName for a directory outside any git repository.
type notInCloneError struct{ dir string }

func (e *notInCloneError) Error() string {
	return e.dir + " is not in a git repository, use --repo OWNER/REPO"
}

// remotePriority orders remotes as gh does when `gh repo set-default` has not chosen one.
var remotePriority = map[string]int{"upstream": 3, "github": 2, "origin": 1}

// scpLikeURL matches the user@host:path form of SSH URLs.
var scpLikeURL = regexp.MustCompile(`^[\w.-]+@[\w.-]+:`)

// pickRemote chooses, among the remotes in config (the output of `git config --get-regexp` for the remotes' url
// and gh-resolved keys), the GitHub repository a clone belongs to. It only considers remotes on host, and prefers
// the one `gh repo set-default` chose, then upstream, github and origin, then the first one.
func pickRemote(config, host string) (string, bool) {
	type remote struct {
		repo     string
		priority int
	}
	var order []string
	remotes := map[string]*remote{}
	resolved := map[string]bool{}
	scanner := bufio.NewScanner(strings.NewReader(config))
	for scanner.Scan() {
		key, value, _ := strings.Cut(strings.TrimSpace(scanner.Text()), " ")
		key, value = strings.TrimPrefix(key, "remote."), strings.TrimSpace(value)
		if name, ok := strings.CutSuffix(key, ".gh-resolved"); ok {
			resolved[name] = value == "base"
			continue
		}
		name, ok := strings.CutSuffix(key, ".url")
		if !ok || remotes[name] != nil || !(strings.Contains(value, "://") || scpLikeURL.MatchString(value)) {
			continue
		}
		repo, err := ghrepo.Parse(value)
		if err != nil || !strings.EqualFold(repo.Host, host) {
			continue
		}
		remotes[name] = &remote{repo: repo.Owner + "/" + repo.Name, priority: remotePriority[name]}
		order = append(order, name)
	}
	var best *remote
	for _, name := range order {
		r := remotes[name]
		if resolved[name] {
			r.priority = 10
		}
		if best == nil || r.priority > best.priority {
			best = r
		}
	}
	if best == nil {
		return "", false
	}
	return best.repo, true
}
