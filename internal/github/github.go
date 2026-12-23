// Package github is the subset of the GitHub REST API the tool needs, on go-gh's client.
package github

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/cli/go-gh/v2/pkg/auth"
)

// ErrNotFound is returned (wrapped) by API methods when the requested repository, release, commit or file
// does not exist.
var ErrNotFound = errors.New("not found")

type Release struct {
	Tag       string
	Published time.Time
}

type Commit struct {
	SHA  string
	Date time.Time
}

// API is the subset of the GitHub REST API the tool needs. repo is always in OWNER/REPO form.
type API interface {
	// CheckRepo returns an error wrapping ErrNotFound if the repository doesn't exist or isn't accessible.
	CheckRepo(repo string) error
	LatestRelease(repo string) (Release, error)
	// Commit resolves ref (a commit SHA, tag or branch) to a commit.
	Commit(repo, ref string) (Commit, error)
	// ListDir returns the paths of the files (not subdirectories) in dir on the default branch.
	ListDir(repo, dir string) ([]string, error)
	// GetFile returns the content of a file on the default branch and its blob SHA, needed to update it.
	GetFile(repo, path string) (content []byte, sha string, err error)
	// GetFileAt returns the content of a file at ref, a commit SHA, branch or tag.
	GetFileAt(repo, path, ref string) ([]byte, error)
	// PutFile commits new content for an existing file to the default branch.
	PutFile(repo, path, message string, content []byte, sha string) error
	// ListRuns returns up to limit of the latest workflow runs, newest first.
	ListRuns(repo string, filter RunFilter, limit int) ([]WorkflowRun, error)
	// ListJobs returns the jobs of the latest attempt of a workflow run.
	ListJobs(repo string, runID int64) ([]Job, error)
	// JobLog returns the plain-text log of a job. It wraps ErrNotFound when GitHub has no log for the job: it has
	// not completed yet, or its log has expired.
	JobLog(repo string, jobID int64) (io.ReadCloser, error)
	// ListArtifacts returns the artifacts of a workflow run, expired ones included.
	ListArtifacts(repo string, runID int64) ([]Artifact, error)
	// DownloadArtifact returns the zip of an artifact.
	DownloadArtifact(repo string, artifactID int64) (io.ReadCloser, error)
	// ListWorkflows returns the workflows of a repository, disabled ones and those GitHub manages included.
	ListWorkflows(repo string) ([]Workflow, error)
	// DefaultBranch returns the name of a repository's default branch.
	DefaultBranch(repo string) (string, error)
	// ListEnvironments returns the names of a repository's deployment environments.
	ListEnvironments(repo string) ([]string, error)
	// DispatchWorkflow starts a workflow by hand on ref, a branch or tag. It returns the ID of the new run, 0 when
	// GitHub doesn't say, as older GitHub Enterprise Server versions don't.
	DispatchWorkflow(repo string, workflowID int64, ref string, inputs map[string]string) (runID int64, err error)
	// PendingDeployments returns the deployments a waiting run waits for.
	PendingDeployments(repo string, runID int64) ([]PendingDeployment, error)
	// ReviewDeployments approves or rejects the deployments of a run to environments.
	ReviewDeployments(repo string, runID int64, review DeploymentReview) error
}

// restClient is implemented by go-gh's *api.RESTClient and by anonymousClient.
type restClient interface {
	Do(method, path string, body io.Reader, response any) error
	// Request returns the response of a successful request, whose body the caller closes, and an *api.HTTPError
	// for any other status.
	Request(method, path string, body io.Reader) (*http.Response, error)
}

type restAPI struct {
	client restClient
	// logClient downloads job logs and artifacts, which can take longer than requestTimeout. Defaults to client.
	logClient restClient
}

const (
	requestTimeout = 30 * time.Second
	logTimeout     = 5 * time.Minute
)

// New returns an API client for host. Without a token it falls back to unauthenticated requests, which work for
// public repositories but are heavily rate limited.
func New(token, host string) (API, error) {
	if token == "" {
		anonymous := func(timeout time.Duration) restClient {
			return anonymousClient{http: &http.Client{Timeout: timeout}, baseURL: apiURL(host)}
		}
		return &restAPI{client: anonymous(requestTimeout), logClient: anonymous(logTimeout)}, nil
	}
	client, err := api.NewRESTClient(api.ClientOptions{Host: host, AuthToken: token, Timeout: requestTimeout})
	if err != nil {
		return nil, err
	}
	logClient, err := api.NewRESTClient(api.ClientOptions{Host: host, AuthToken: token, Timeout: logTimeout})
	if err != nil {
		return nil, err
	}
	return &restAPI{client: client, logClient: logClient}, nil
}

// apiURL returns the base URL of a host's REST API, as go-gh has it: GitHub Enterprise Server serves it under a path.
func apiURL(host string) string {
	if host == "" {
		host = "github.com"
	}
	host = auth.NormalizeHostname(host)
	if auth.IsEnterprise(host) {
		return "https://" + host + "/api/v3/"
	}
	return "https://api." + host + "/"
}

func (r *restAPI) CheckRepo(repo string) error {
	var resp struct{}
	return wrapNotFound(r.client.Do(http.MethodGet, repoPath(repo), nil, &resp), http.StatusNotFound)
}

func (r *restAPI) LatestRelease(repo string) (Release, error) {
	var resp struct {
		TagName     string     `json:"tag_name"`
		PublishedAt *time.Time `json:"published_at"`
		CreatedAt   time.Time  `json:"created_at"`
	}
	if err := r.client.Do(http.MethodGet, repoPath(repo)+"/releases/latest", nil, &resp); err != nil {
		return Release{}, wrapNotFound(err, http.StatusNotFound)
	}
	published := resp.CreatedAt
	if resp.PublishedAt != nil {
		published = *resp.PublishedAt
	}
	return Release{Tag: resp.TagName, Published: published}, nil
}

func (r *restAPI) Commit(repo, ref string) (Commit, error) {
	var resp struct {
		SHA    string `json:"sha"`
		Commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := r.client.Do(http.MethodGet, repoPath(repo)+"/commits/"+url.PathEscape(ref), nil, &resp); err != nil {
		// GitHub answers 422 "No commit found for SHA" for well-formed SHAs that don't exist.
		return Commit{}, wrapNotFound(err, http.StatusNotFound, http.StatusUnprocessableEntity)
	}
	return Commit{SHA: resp.SHA, Date: resp.Commit.Committer.Date}, nil
}

func (r *restAPI) ListDir(repo, dir string) ([]string, error) {
	var entries []struct {
		Path string `json:"path"`
		Type string `json:"type"`
	}
	if err := r.client.Do(http.MethodGet, repoPath(repo)+"/contents/"+escapePath(dir), nil, &entries); err != nil {
		return nil, wrapNotFound(err, http.StatusNotFound)
	}
	var paths []string
	for _, e := range entries {
		if e.Type == "file" {
			paths = append(paths, e.Path)
		}
	}
	return paths, nil
}

func (r *restAPI) GetFile(repo, path string) ([]byte, string, error) {
	return r.getFile(repo, path, "")
}

func (r *restAPI) GetFileAt(repo, path, ref string) ([]byte, error) {
	content, _, err := r.getFile(repo, path, "?ref="+url.QueryEscape(ref))
	return content, err
}

func (r *restAPI) getFile(repo, path, query string) ([]byte, string, error) {
	var resp struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		SHA      string `json:"sha"`
	}
	if err := r.client.Do(http.MethodGet, repoPath(repo)+"/contents/"+escapePath(path)+query, nil, &resp); err != nil {
		return nil, "", wrapNotFound(err, http.StatusNotFound)
	}
	if resp.Encoding != "base64" {
		return nil, "", fmt.Errorf("%s: unsupported content encoding %q", path, resp.Encoding)
	}
	content, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(resp.Content, "\n", ""))
	if err != nil {
		return nil, "", fmt.Errorf("%s: decoding content: %w", path, err)
	}
	return content, resp.SHA, nil
}

func (r *restAPI) PutFile(repo, path, message string, content []byte, sha string) error {
	body, err := json.Marshal(map[string]string{
		"message": message,
		"content": base64.StdEncoding.EncodeToString(content),
		"sha":     sha,
	})
	if err != nil {
		return err
	}
	return r.client.Do(http.MethodPut, repoPath(repo)+"/contents/"+escapePath(path), bytes.NewReader(body), nil)
}

// User is a GitHub account, as embedded in other API objects.
type User struct {
	Login string `json:"login"`
}

// WorkflowRun is a run of a workflow. Conclusion is empty until the run has completed.
type WorkflowRun struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`          // the workflow's name
	DisplayTitle string    `json:"display_title"` // the commit message's first line, or the pull request's title
	RunNumber    int       `json:"run_number"`
	RunAttempt   int       `json:"run_attempt"`
	Event        string    `json:"event"`
	Status       string    `json:"status"`
	Conclusion   string    `json:"conclusion"`
	HeadBranch   string    `json:"head_branch"`
	HeadSHA      string    `json:"head_sha"`
	Path         string    `json:"path"`
	HTMLURL      string    `json:"html_url"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	RunStartedAt time.Time `json:"run_started_at"`
	Actor        User      `json:"actor"`
}

// Job is a job of a workflow run. Conclusion is empty and CompletedAt zero until the job has completed.
type Job struct {
	ID          int64     `json:"id"`
	RunID       int64     `json:"run_id"`
	RunAttempt  int       `json:"run_attempt"`
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
	HTMLURL     string    `json:"html_url"`
	RunnerName  string    `json:"runner_name"`
	Labels      []string  `json:"labels"`
	Steps       []Step    `json:"steps"`
}

// Step is a step of a job, numbered from 1.
type Step struct {
	Number      int       `json:"number"`
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
}

// RunFilter narrows the workflow runs listed. Empty fields don't filter.
type RunFilter struct {
	Branch string
	Event  string
	// Status is a run status (queued, in_progress, completed...) or conclusion (success, failure...).
	Status string
	Actor  string
	// Workflow is a workflow's file name (ci.yml) or ID.
	Workflow string
}

const maxPerPage = 100

func (r *restAPI) ListRuns(repo string, filter RunFilter, limit int) ([]WorkflowRun, error) {
	p := repoPath(repo) + "/actions/runs"
	if filter.Workflow != "" {
		p = repoPath(repo) + "/actions/workflows/" + url.PathEscape(filter.Workflow) + "/runs"
	}
	query := url.Values{}
	for name, value := range map[string]string{
		"branch": filter.Branch, "event": filter.Event, "status": filter.Status, "actor": filter.Actor,
	} {
		if value != "" {
			query.Set(name, value)
		}
	}
	perPage := min(max(limit, 1), maxPerPage)
	query.Set("per_page", strconv.Itoa(perPage))
	var runs []WorkflowRun
	for page := 1; len(runs) < limit; page++ {
		query.Set("page", strconv.Itoa(page))
		var resp struct {
			WorkflowRuns []WorkflowRun `json:"workflow_runs"`
		}
		if err := r.client.Do(http.MethodGet, p+"?"+query.Encode(), nil, &resp); err != nil {
			return nil, wrapNotFound(err, http.StatusNotFound)
		}
		runs = append(runs, resp.WorkflowRuns...)
		if len(resp.WorkflowRuns) < perPage {
			break
		}
	}
	return runs[:min(len(runs), limit)], nil
}

func (r *restAPI) ListJobs(repo string, runID int64) ([]Job, error) {
	var jobs []Job
	for page := 1; page <= maxPages; page++ {
		var resp struct {
			TotalCount int   `json:"total_count"`
			Jobs       []Job `json:"jobs"`
		}
		p := fmt.Sprintf("%s/actions/runs/%d/jobs?filter=latest&per_page=%d&page=%d", repoPath(repo), runID, maxPerPage, page)
		if err := r.client.Do(http.MethodGet, p, nil, &resp); err != nil {
			return nil, wrapNotFound(err, http.StatusNotFound)
		}
		jobs = append(jobs, resp.Jobs...)
		if len(resp.Jobs) == 0 || len(jobs) >= resp.TotalCount {
			break
		}
	}
	return jobs, nil
}

func (r *restAPI) JobLog(repo string, jobID int64) (io.ReadCloser, error) {
	body, err := r.download(fmt.Sprintf("%s/actions/jobs/%d/logs", repoPath(repo), jobID))
	return body, wrapNotFound(err, http.StatusNotFound, http.StatusGone)
}

// download returns the body of a file, which GitHub redirects to a storage host for; go-gh's client only sends the
// token to the GitHub host.
func (r *restAPI) download(path string) (io.ReadCloser, error) {
	client := r.logClient
	if client == nil {
		client = r.client
	}
	resp, err := client.Request(http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Artifact is a file a workflow run produced, which GitHub keeps as a zip until it expires.
type Artifact struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Size      int64     `json:"size_in_bytes"`
	Expired   bool      `json:"expired"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (r *restAPI) ListArtifacts(repo string, runID int64) ([]Artifact, error) {
	var artifacts []Artifact
	for page := 1; page <= maxPages; page++ {
		var resp struct {
			TotalCount int        `json:"total_count"`
			Artifacts  []Artifact `json:"artifacts"`
		}
		p := fmt.Sprintf("%s/actions/runs/%d/artifacts?per_page=%d&page=%d", repoPath(repo), runID, maxPerPage, page)
		if err := r.client.Do(http.MethodGet, p, nil, &resp); err != nil {
			return nil, wrapNotFound(err, http.StatusNotFound)
		}
		artifacts = append(artifacts, resp.Artifacts...)
		if len(resp.Artifacts) == 0 || len(artifacts) >= resp.TotalCount {
			break
		}
	}
	return artifacts, nil
}

func (r *restAPI) DownloadArtifact(repo string, artifactID int64) (io.ReadCloser, error) {
	body, err := r.download(fmt.Sprintf("%s/actions/artifacts/%d/zip", repoPath(repo), artifactID))
	return body, wrapNotFound(err, http.StatusNotFound)
}

// Workflow is a workflow of a repository. Path is under .github/workflows/, except for the workflows GitHub manages,
// such as Dependabot's, which have no file.
type Workflow struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Path  string `json:"path"`
	State string `json:"state"` // active, disabled_manually, disabled_inactivity...
}

// maxPages bounds the pages read of a list, in case total_count never adds up.
const maxPages = 20

func (r *restAPI) ListWorkflows(repo string) ([]Workflow, error) {
	var workflows []Workflow
	for page := 1; page <= maxPages; page++ {
		var resp struct {
			TotalCount int        `json:"total_count"`
			Workflows  []Workflow `json:"workflows"`
		}
		p := fmt.Sprintf("%s/actions/workflows?per_page=%d&page=%d", repoPath(repo), maxPerPage, page)
		if err := r.client.Do(http.MethodGet, p, nil, &resp); err != nil {
			return nil, wrapNotFound(err, http.StatusNotFound)
		}
		workflows = append(workflows, resp.Workflows...)
		if len(resp.Workflows) == 0 || len(workflows) >= resp.TotalCount {
			break
		}
	}
	return workflows, nil
}

func (r *restAPI) DefaultBranch(repo string) (string, error) {
	var resp struct {
		DefaultBranch string `json:"default_branch"`
	}
	err := r.client.Do(http.MethodGet, repoPath(repo), nil, &resp)
	return resp.DefaultBranch, wrapNotFound(err, http.StatusNotFound)
}

func (r *restAPI) ListEnvironments(repo string) ([]string, error) {
	var names []string
	for page := 1; page <= maxPages; page++ {
		var resp struct {
			TotalCount   int           `json:"total_count"`
			Environments []Environment `json:"environments"`
		}
		p := fmt.Sprintf("%s/environments?per_page=%d&page=%d", repoPath(repo), maxPerPage, page)
		if err := r.client.Do(http.MethodGet, p, nil, &resp); err != nil {
			return nil, wrapNotFound(err, http.StatusNotFound)
		}
		for _, e := range resp.Environments {
			names = append(names, e.Name)
		}
		if len(resp.Environments) == 0 || len(names) >= resp.TotalCount {
			break
		}
	}
	return names, nil
}

func (r *restAPI) DispatchWorkflow(repo string, workflowID int64, ref string, inputs map[string]string) (int64, error) {
	request := map[string]any{"ref": ref, "inputs": inputs, "return_run_details": true}
	runID, err := r.dispatch(repo, workflowID, request)
	// A server that doesn't know return_run_details may refuse it, starting nothing.
	if err != nil && strings.Contains(ErrorMessage(err), "return_run_details") {
		delete(request, "return_run_details")
		return r.dispatch(repo, workflowID, request)
	}
	return runID, err
}

func (r *restAPI) dispatch(repo string, workflowID int64, request map[string]any) (int64, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return 0, err
	}
	p := fmt.Sprintf("%s/actions/workflows/%d/dispatches", repoPath(repo), workflowID)
	resp, err := r.client.Request(http.MethodPost, p, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var details struct {
		RunID int64 `json:"workflow_run_id"`
	}
	// The run has started, whatever the body says: without its ID, it only isn't selected.
	_ = json.NewDecoder(resp.Body).Decode(&details)
	return details.RunID, nil
}

// Environment is a deployment environment of a repository.
type Environment struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// PendingDeployment is a deployment that waits for its environment's protection rules: a review, a timer.
type PendingDeployment struct {
	Environment           Environment `json:"environment"`
	WaitTimer             int         `json:"wait_timer"`            // in minutes, 0 for none
	WaitTimerStartedAt    time.Time   `json:"wait_timer_started_at"` // zero if it hasn't started
	CurrentUserCanApprove bool        `json:"current_user_can_approve"`
	Reviewers             []Reviewer  `json:"reviewers"`
}

// Reviewer is a user or a team who can approve deployments to an environment.
type Reviewer struct {
	Type     string `json:"type"` // User or Team
	Reviewer struct {
		Login string `json:"login"` // a user's
		Slug  string `json:"slug"`  // a team's
	} `json:"reviewer"`
}

// States of a DeploymentReview.
const (
	StateApproved = "approved"
	StateRejected = "rejected"
)

// DeploymentReview is the answer to pending deployments. GitHub requires the comment field, which can be empty.
type DeploymentReview struct {
	EnvironmentIDs []int64 `json:"environment_ids"`
	State          string  `json:"state"`
	Comment        string  `json:"comment"`
}

func (r *restAPI) PendingDeployments(repo string, runID int64) ([]PendingDeployment, error) {
	var deployments []PendingDeployment
	err := r.client.Do(http.MethodGet, pendingDeploymentsPath(repo, runID), nil, &deployments)
	return deployments, wrapNotFound(err, http.StatusNotFound)
}

func (r *restAPI) ReviewDeployments(repo string, runID int64, review DeploymentReview) error {
	body, err := json.Marshal(review)
	if err != nil {
		return err
	}
	return r.client.Do(http.MethodPost, pendingDeploymentsPath(repo, runID), bytes.NewReader(body), nil)
}

func pendingDeploymentsPath(repo string, runID int64) string {
	return fmt.Sprintf("%s/actions/runs/%d/pending_deployments", repoPath(repo), runID)
}

// ErrorMessage returns what GitHub said when it refused a request, without the request's URL, on one line. Any other
// error is as it is.
func ErrorMessage(err error) string {
	var httpErr *api.HTTPError
	if errors.As(err, &httpErr) && httpErr.Message != "" {
		return strings.Join(strings.Fields(httpErr.Message), " ")
	}
	return err.Error()
}

// ErrorStatus returns the HTTP status GitHub refused a request with, 0 for any other error.
func ErrorStatus(err error) int {
	var httpErr *api.HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode
	}
	return 0
}

func repoPath(repo string) string {
	return "repos/" + escapePath(repo)
}

// escapePath escapes each segment of a slash-separated path.
func escapePath(p string) string {
	segments := strings.Split(strings.Trim(p, "/"), "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return strings.Join(segments, "/")
}

func wrapNotFound(err error, statuses ...int) error {
	var httpErr *api.HTTPError
	if errors.As(err, &httpErr) {
		for _, s := range statuses {
			if httpErr.StatusCode == s {
				return fmt.Errorf("%w: %w", ErrNotFound, err)
			}
		}
	}
	return err
}

// anonymousClient makes unauthenticated REST requests. go-gh's client refuses to run without a token.
type anonymousClient struct {
	http    *http.Client
	baseURL string
}

func (c anonymousClient) Do(method, path string, body io.Reader, response any) error {
	resp, err := c.Request(method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if response == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(response)
}

func (c anonymousClient) Request(method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, c.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "gh-actions-manager")
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		defer resp.Body.Close()
		return nil, api.HandleHTTPError(resp)
	}
	return resp, nil
}
