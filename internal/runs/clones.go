package runs

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const (
	cloneDepth = 3    // how many levels of sub-folders are searched for clones
	maxFolders = 5000 // how many folders the search looks at before it stops
)

// clone is a clone of a GitHub repository in a sub-folder.
type clone struct {
	name string // the folder's path from the one searched, with / between folders
	repo string // OWNER/REPO
}

// findClones finds the clones of repositories on host in dir's sub-folders, sorted by path, one per repository. It
// doesn't look into a clone, follow links, or read hidden folders and those of dependencies. stopped is set if it gave
// up after looking at limit folders.
func findClones(dir, host string, limit int) (clones []clone, stopped bool, err error) {
	if _, err := os.ReadDir(dir); err != nil {
		return nil, false, err
	}
	looked := 0
	level := []string{""} // the closest folders come first, in case it stops
	for depth := 0; depth < cloneDepth && !stopped; depth++ {
		var next []string
		for _, parent := range level {
			entries, err := os.ReadDir(filepath.Join(dir, parent))
			if err != nil {
				continue
			}
			for _, e := range entries {
				name := e.Name()
				if !e.IsDir() || strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
					continue
				}
				if looked == limit {
					stopped = true
					break
				}
				looked++
				folder := filepath.Join(parent, name)
				root := filepath.Join(dir, folder)
				if _, err := os.Lstat(filepath.Join(root, ".git")); err != nil {
					next = append(next, folder)
					continue
				}
				if repo, err := cloneRepo(root, host); err == nil {
					clones = append(clones, clone{name: filepath.ToSlash(folder), repo: repo})
				}
			}
			if stopped {
				break
			}
		}
		level = next
	}
	slices.SortFunc(clones, func(a, b clone) int { return strings.Compare(a.name, b.name) })
	seen := map[string]bool{}
	clones = slices.DeleteFunc(clones, func(c clone) bool {
		repo := strings.ToLower(c.repo)
		defer func() { seen[repo] = true }()
		return seen[repo]
	})
	return clones, stopped, nil
}

// cloneRepo returns the OWNER/REPO on host that the git repository at root is a clone of, from its remotes.
func cloneRepo(root, host string) (string, error) {
	out, err := exec.Command("git", "-C", root, "config", "--get-regexp", `^remote\..*\.(url|gh-resolved)$`).Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 { // no remote at all
		out, err = nil, nil
	}
	if err != nil {
		return "", fmt.Errorf("reading the remotes of %s: %w", root, err)
	}
	name, ok := pickRemote(string(out), host)
	if !ok {
		return "", fmt.Errorf("no remote of %s points to a repository on %s, use --repo OWNER/REPO", root, host)
	}
	return name, nil
}
