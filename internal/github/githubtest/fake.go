// Package githubtest provides Fake, an in-memory github.API for tests.
package githubtest

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// Fake is an in-memory github.API. Missing releases, commits and files are reported as github.ErrNotFound.
type Fake struct {
	mu       sync.Mutex
	releases map[string]github.Release       // repo -> latest release
	commits  map[string]github.Commit        // repo@ref -> commit
	files    map[string]map[string]string    // repo -> path -> content
	Runs     map[string][]github.WorkflowRun // repo -> runs, newest first
	Jobs     map[int64][]github.Job          // run ID -> jobs
	Logs     map[int64]string                // job ID -> raw log
	filters  []github.RunFilter              // the filter of each ListRuns call
	limits   []int                           // and its limit
	Err      error                           // returned by every call when set
	Errs     map[string]error                // method name -> error returned by its calls
	calls    map[string]int                  // method name -> number of calls
	Puts     []FilePut

	Deployments map[int64][]github.PendingDeployment // run ID -> what it waits for
	Reviews     []Review
	Workflows   map[string][]github.Workflow // repo -> workflows
	Artifacts   map[int64][]github.Artifact  // run ID -> artifacts
	Zips        map[int64]string             // artifact ID -> its zip

	DefaultBranches map[string]string   // repo -> default branch
	Environments    map[string][]string // repo -> environments
	Dispatches      []Dispatch
	DispatchedRun   int64 // the run ID DispatchWorkflow returns
}

// Dispatch is a DispatchWorkflow call.
type Dispatch struct {
	WorkflowID int64
	Ref        string
	Inputs     map[string]string
}

// Review is a ReviewDeployments call.
type Review struct {
	RunID int64
	github.DeploymentReview
}

type FilePut struct {
	Repo, Path, Message, Content, SHA string
}

func NewFake() *Fake {
	return &Fake{
		releases: map[string]github.Release{},
		commits:  map[string]github.Commit{},
		files:    map[string]map[string]string{},
		Runs:     map[string][]github.WorkflowRun{},
		Jobs:     map[int64][]github.Job{},
		Logs:     map[int64]string{},
		Errs:     map[string]error{},
		calls:    map[string]int{},

		Deployments: map[int64][]github.PendingDeployment{},
		Workflows:   map[string][]github.Workflow{},
		Artifacts:   map[int64][]github.Artifact{},
		Zips:        map[int64]string{},

		DefaultBranches: map[string]string{},
		Environments:    map[string][]string{},
	}
}

func (f *Fake) AddRelease(repo, tag string, published time.Time) {
	f.releases[repo] = github.Release{Tag: tag, Published: published}
}

func (f *Fake) AddCommit(repo, ref, sha string, date time.Time) {
	f.commits[repo+"@"+ref] = github.Commit{SHA: sha, Date: date}
}

func (f *Fake) AddFile(repo, path, content string) {
	if f.files[repo] == nil {
		f.files[repo] = map[string]string{}
	}
	f.files[repo][path] = content
}

func (f *Fake) record(method string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[method]++
	if err := f.Errs[method]; err != nil {
		return err
	}
	return f.Err
}

func (f *Fake) CallCount(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

func (f *Fake) CheckRepo(repo string) error {
	if err := f.record("CheckRepo"); err != nil {
		return err
	}
	if _, ok := f.files[repo]; !ok {
		return fmt.Errorf("repo %s: %w", repo, github.ErrNotFound)
	}
	return nil
}

func (f *Fake) LatestRelease(repo string) (github.Release, error) {
	if err := f.record("LatestRelease"); err != nil {
		return github.Release{}, err
	}
	rel, ok := f.releases[repo]
	if !ok {
		return github.Release{}, fmt.Errorf("release of %s: %w", repo, github.ErrNotFound)
	}
	return rel, nil
}

func (f *Fake) Commit(repo, ref string) (github.Commit, error) {
	if err := f.record("Commit"); err != nil {
		return github.Commit{}, err
	}
	c, ok := f.commits[repo+"@"+ref]
	if !ok {
		return github.Commit{}, fmt.Errorf("commit %s of %s: %w", ref, repo, github.ErrNotFound)
	}
	return c, nil
}

func (f *Fake) ListDir(repo, dir string) ([]string, error) {
	if err := f.record("ListDir"); err != nil {
		return nil, err
	}
	files, ok := f.files[repo]
	if !ok {
		return nil, fmt.Errorf("repo %s: %w", repo, github.ErrNotFound)
	}
	var paths []string
	for p := range files {
		if filepath.ToSlash(filepath.Dir(p)) == dir {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

func (f *Fake) GetFile(repo, path string) ([]byte, string, error) {
	if err := f.record("GetFile"); err != nil {
		return nil, "", err
	}
	content, ok := f.files[repo][path]
	if !ok {
		return nil, "", fmt.Errorf("file %s of %s: %w", path, repo, github.ErrNotFound)
	}
	return []byte(content), "sha-of-" + path, nil
}

// AddFileAt adds a file as it is at ref, for GetFileAt.
func (f *Fake) AddFileAt(repo, path, ref, content string) { f.AddFile(repo+"@"+ref, path, content) }

func (f *Fake) GetFileAt(repo, path, ref string) ([]byte, error) {
	if err := f.record("GetFileAt"); err != nil {
		return nil, err
	}
	content, ok := f.files[repo+"@"+ref][path]
	if !ok {
		return nil, fmt.Errorf("file %s of %s at %s: %w", path, repo, ref, github.ErrNotFound)
	}
	return []byte(content), nil
}

func (f *Fake) PutFile(repo, path, message string, content []byte, sha string) error {
	if err := f.record("PutFile"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Puts = append(f.Puts, FilePut{repo, path, message, string(content), sha})
	f.files[repo][path] = string(content)
	return nil
}

func (f *Fake) ListRuns(repo string, filter github.RunFilter, limit int) ([]github.WorkflowRun, error) {
	if err := f.record("ListRuns"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filters, f.limits = append(f.filters, filter), append(f.limits, limit)
	runs, ok := f.Runs[repo]
	if !ok {
		return nil, fmt.Errorf("repo %s: %w", repo, github.ErrNotFound)
	}
	return runs[:min(len(runs), limit)], nil
}

// Filters returns the filter of each ListRuns call.
func (f *Fake) Filters() []github.RunFilter {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]github.RunFilter(nil), f.filters...)
}

// Limits returns the limit of each ListRuns call.
func (f *Fake) Limits() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.limits...)
}

func (f *Fake) ListWorkflows(repo string) ([]github.Workflow, error) {
	if err := f.record("ListWorkflows"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Workflows[repo], nil
}

func (f *Fake) ListJobs(repo string, runID int64) ([]github.Job, error) {
	if err := f.record("ListJobs"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	jobs, ok := f.Jobs[runID]
	if !ok {
		return nil, fmt.Errorf("run %d: %w", runID, github.ErrNotFound)
	}
	return jobs, nil
}

func (f *Fake) JobLog(repo string, jobID int64) (io.ReadCloser, error) {
	if err := f.record("JobLog"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	log, ok := f.Logs[jobID]
	if !ok {
		return nil, fmt.Errorf("log of job %d: %w", jobID, github.ErrNotFound)
	}
	return io.NopCloser(strings.NewReader(log)), nil
}

func (f *Fake) PendingDeployments(repo string, runID int64) ([]github.PendingDeployment, error) {
	if err := f.record("PendingDeployments"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Deployments[runID], nil
}

func (f *Fake) ReviewDeployments(repo string, runID int64, review github.DeploymentReview) error {
	if err := f.record("ReviewDeployments"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Reviews = append(f.Reviews, Review{runID, review})
	return nil
}

func (f *Fake) ListArtifacts(repo string, runID int64) ([]github.Artifact, error) {
	if err := f.record("ListArtifacts"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Artifacts[runID], nil
}

func (f *Fake) DownloadArtifact(repo string, artifactID int64) (io.ReadCloser, error) {
	if err := f.record("DownloadArtifact"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	content, ok := f.Zips[artifactID]
	if !ok {
		return nil, fmt.Errorf("artifact %d: %w", artifactID, github.ErrNotFound)
	}
	return io.NopCloser(strings.NewReader(content)), nil
}

func (f *Fake) DefaultBranch(repo string) (string, error) {
	if err := f.record("DefaultBranch"); err != nil {
		return "", err
	}
	return f.DefaultBranches[repo], nil
}

func (f *Fake) ListEnvironments(repo string) ([]string, error) {
	if err := f.record("ListEnvironments"); err != nil {
		return nil, err
	}
	return f.Environments[repo], nil
}

func (f *Fake) DispatchWorkflow(repo string, workflowID int64, ref string, inputs map[string]string) (int64, error) {
	if err := f.record("DispatchWorkflow"); err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Dispatches = append(f.Dispatches, Dispatch{workflowID, ref, inputs})
	return f.DispatchedRun, nil
}
