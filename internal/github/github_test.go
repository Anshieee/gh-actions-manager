package github

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

// newTestAPI returns a restAPI whose requests are served by handler, through go-gh's client as in production.
func newTestAPI(t *testing.T, handler http.HandlerFunc) *restAPI {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := api.NewRESTClient(api.ClientOptions{
		Host:         "github.com",
		AuthToken:    "test-token",
		Transport:    rewriteTransport{target: server.URL},
		LogIgnoreEnv: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &restAPI{client: client}
}

// rewriteTransport sends requests for api.github.com to a test server.
type rewriteTransport struct {
	target string
}

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme = "http"
	req.URL.Host = strings.TrimPrefix(rt.target, "http://")
	return http.DefaultTransport.RoundTrip(req)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func notFoundHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
}

func TestRESTCheckRepo(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo" {
			notFoundHandler(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"full_name": "owner/repo"})
	})
	if err := a.CheckRepo("owner/repo"); err != nil {
		t.Errorf("CheckRepo(owner/repo) = %v", err)
	}
	if err := a.CheckRepo("owner/missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestRESTLatestRelease(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/actions/checkout/releases/latest" {
			notFoundHandler(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "token test-token" {
			t.Errorf("Authorization = %q", got)
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"tag_name": "v5.0.0", "created_at": "2026-01-01T00:00:00Z", "published_at": "2026-01-02T00:00:00Z",
		})
	})
	rel, err := a.LatestRelease("actions/checkout")
	if err != nil {
		t.Fatal(err)
	}
	want := Release{Tag: "v5.0.0", Published: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}
	if rel.Tag != want.Tag || !rel.Published.Equal(want.Published) {
		t.Errorf("got %+v, want %+v", rel, want)
	}
	if _, err := a.LatestRelease("actions/none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestRESTCommit(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/actions/checkout/commits/v5.0.0":
			writeJSON(w, http.StatusOK, map[string]any{
				"sha":    shaA,
				"commit": map[string]any{"committer": map[string]string{"date": "2026-03-04T05:06:07Z"}},
			})
		case "/repos/actions/checkout/commits/" + shaB:
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "No commit found for SHA: " + shaB})
		default:
			notFoundHandler(w, r)
		}
	})
	c, err := a.Commit("actions/checkout", "v5.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if c.SHA != shaA || !c.Date.Equal(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)) {
		t.Errorf("got %+v", c)
	}
	for _, ref := range []string{shaB, shaC} {
		if _, err := a.Commit("actions/checkout", ref); !errors.Is(err, ErrNotFound) {
			t.Errorf("Commit(%s) returned %v, want ErrNotFound", ref, err)
		}
	}
}

func TestRESTServerErrorIsNotNotFound(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusForbidden, map[string]string{"message": "API rate limit exceeded"})
	})
	_, err := a.LatestRelease("actions/checkout")
	if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "rate limit") {
		t.Errorf("got %v, want a rate limit error", err)
	}
}

func TestRESTListDir(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/contents/.github/workflows" {
			notFoundHandler(w, r)
			return
		}
		writeJSON(w, http.StatusOK, []map[string]string{
			{"path": ".github/workflows/ci.yml", "type": "file"},
			{"path": ".github/workflows/nested", "type": "dir"},
			{"path": ".github/workflows/release.yaml", "type": "file"},
		})
	})
	paths, err := a.ListDir("owner/repo", ".github/workflows")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".github/workflows/ci.yml", ".github/workflows/release.yaml"}; !slices.Equal(paths, want) {
		t.Errorf("got %v, want %v", paths, want)
	}
	if _, err := a.ListDir("owner/other", ".github/workflows"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestRESTGetAndPutFile(t *testing.T) {
	var put map[string]string
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/contents/.github/workflows/ci.yml" {
			notFoundHandler(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			// GitHub wraps base64 content at 60 characters.
			encoded := base64.StdEncoding.EncodeToString([]byte(sampleWorkflow))
			var wrapped strings.Builder
			for len(encoded) > 60 {
				wrapped.WriteString(encoded[:60] + "\n")
				encoded = encoded[60:]
			}
			wrapped.WriteString(encoded)
			writeJSON(w, http.StatusOK, map[string]string{"content": wrapped.String(), "encoding": "base64", "sha": "blob-sha"})
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(body, &put); err != nil {
				t.Errorf("invalid body %s: %v", body, err)
			}
			writeJSON(w, http.StatusOK, map[string]any{"content": map[string]string{}})
		}
	})
	content, sha, err := a.GetFile("owner/repo", ".github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != sampleWorkflow || sha != "blob-sha" {
		t.Errorf("got %q, %q", content, sha)
	}
	if _, _, err := a.GetFile("owner/repo", ".github/workflows/missing.yml"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}

	if err := a.PutFile("owner/repo", ".github/workflows/ci.yml", "chore: update", []byte("new"), "blob-sha"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"message": "chore: update", "content": base64.StdEncoding.EncodeToString([]byte("new")), "sha": "blob-sha"}
	if len(put) != len(want) || put["message"] != want["message"] || put["content"] != want["content"] || put["sha"] != want["sha"] {
		t.Errorf("PUT body = %v, want %v", put, want)
	}
}

func TestAnonymousClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected Authorization header")
		}
		if r.URL.Path == "/repos/actions/checkout/releases/latest" {
			writeJSON(w, http.StatusOK, map[string]string{"tag_name": "v5.0.0", "created_at": "2026-01-01T00:00:00Z"})
			return
		}
		notFoundHandler(w, r)
	}))
	defer server.Close()
	a := &restAPI{client: anonymousClient{http: server.Client(), baseURL: server.URL + "/"}}
	rel, err := a.LatestRelease("actions/checkout")
	if err != nil {
		t.Fatal(err)
	}
	// Without published_at, the creation time is used.
	if rel.Tag != "v5.0.0" || !rel.Published.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("got %+v", rel)
	}
	if _, err := a.LatestRelease("actions/none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestEscapePath(t *testing.T) {
	if got := escapePath("owner/repo/.github/workflows/my workflow.yml"); got != "owner/repo/.github/workflows/my%20workflow.yml" {
		t.Errorf("got %q", got)
	}
}

func TestRESTListRuns(t *testing.T) {
	var queries []string
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/actions/workflows/ci.yml/runs" {
			notFoundHandler(w, r)
			return
		}
		queries = append(queries, r.URL.RawQuery)
		page := r.URL.Query().Get("page")
		var runs []map[string]any
		for i := range 2 {
			runs = append(runs, map[string]any{"id": len(page)*10 + i, "status": "completed", "conclusion": nil,
				"run_started_at": "2026-12-19T10:00:00Z", "actor": map[string]any{"login": "octocat"}})
		}
		writeJSON(w, http.StatusOK, map[string]any{"workflow_runs": runs})
	})
	runs, err := a.ListRuns("owner/repo", RunFilter{Workflow: "ci.yml", Branch: "main", Status: "failure"}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].Actor.Login != "octocat" || runs[0].Conclusion != "" ||
		!runs[0].RunStartedAt.Equal(at("10:00:00")) {
		t.Errorf("runs = %+v", runs)
	}
	// A page with fewer runs than asked for is the last one.
	if want := []string{"branch=main&page=1&per_page=3&status=failure"}; !slices.Equal(queries, want) {
		t.Errorf("queries = %q, want %q", queries, want)
	}

	if _, err := a.ListRuns("owner/other", RunFilter{}, 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown repo: err = %v, want ErrNotFound", err)
	}
}

func TestRESTListRunsPages(t *testing.T) {
	var pages []string
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		pages = append(pages, r.URL.Query().Get("page"))
		runs := make([]map[string]any, 100)
		for i := range runs {
			runs[i] = map[string]any{"id": i}
		}
		writeJSON(w, http.StatusOK, map[string]any{"workflow_runs": runs})
	})
	runs, err := a.ListRuns("owner/repo", RunFilter{}, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 150 || !slices.Equal(pages, []string{"1", "2"}) {
		t.Errorf("got %d runs from pages %v, want 150 from pages 1 and 2", len(runs), pages)
	}
}

func TestRESTListJobs(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/actions/runs/42/jobs" || r.URL.Query().Get("filter") != "latest" {
			notFoundHandler(w, r)
			return
		}
		jobs := []map[string]any{{"id": 1, "name": "build", "steps": []map[string]any{{"number": 1, "name": "Set up job"}}}}
		if r.URL.Query().Get("page") == "2" {
			jobs = []map[string]any{{"id": 2, "name": "test", "completed_at": nil}}
		}
		writeJSON(w, http.StatusOK, map[string]any{"total_count": 2, "jobs": jobs})
	})
	jobs, err := a.ListJobs("owner/repo", 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].Steps[0].Name != "Set up job" || jobs[1].Name != "test" || !jobs[1].CompletedAt.IsZero() {
		t.Errorf("jobs = %+v", jobs)
	}
}

func TestRESTJobLogFollowsRedirectWithoutToken(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/owner/repo/actions/jobs/7/logs":
			if r.Header.Get("Authorization") == "" {
				t.Error("the API request should carry the token")
			}
			http.Redirect(w, r, "https://logs.blob.example.com/job-7.txt?sig=abc", http.StatusFound)
		case r.URL.Path == "/job-7.txt":
			if auth := r.Header.Get("Authorization"); auth != "" {
				t.Errorf("the token was sent to the storage host: %q", auth)
			}
			_, _ = io.WriteString(w, "2026-12-19T10:00:00.0000000Z hello\n")
		default:
			notFoundHandler(w, r)
		}
	})
	body, err := a.JobLog("owner/repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	content, err := io.ReadAll(body)
	if err != nil || !strings.Contains(string(content), "hello") {
		t.Errorf("log = %q, %v", content, err)
	}

	if _, err := a.JobLog("owner/repo", 8); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing log: err = %v, want ErrNotFound", err)
	}
}

func TestRESTGetFileAt(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/contents/.github/workflows/ci.yml" || r.URL.Query().Get("ref") != "a/b&c" {
			notFoundHandler(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"encoding": "base64",
			"content": base64.StdEncoding.EncodeToString([]byte(sampleWorkflow))})
	})
	content, err := a.GetFileAt("owner/repo", ".github/workflows/ci.yml", "a/b&c")
	if err != nil || string(content) != sampleWorkflow {
		t.Errorf("content = %q, %v", content, err)
	}
	if _, err := a.GetFileAt("owner/repo", ".github/workflows/ci.yml", "main"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestRESTDeployments(t *testing.T) {
	var posted string
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/actions/runs/42/pending_deployments" {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "Not a\nreviewer"})
			return
		}
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			posted = string(body)
		}
		writeJSON(w, http.StatusOK, []map[string]any{{
			"environment": map[string]any{"id": 7, "name": "production"}, "wait_timer": 30, "wait_timer_started_at": nil,
			"current_user_can_approve": true, "reviewers": []map[string]any{
				{"type": "User", "reviewer": map[string]any{"login": "octocat"}},
				{"type": "Team", "reviewer": map[string]any{"slug": "ops"}}}}})
	})
	got, err := a.PendingDeployments("owner/repo", 42)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if d := got[0]; d.Environment.ID != 7 || d.WaitTimer != 30 || !d.WaitTimerStartedAt.IsZero() ||
		!d.CurrentUserCanApprove || d.Reviewers[0].Reviewer.Login != "octocat" || d.Reviewers[1].Reviewer.Slug != "ops" {
		t.Errorf("got %+v", d)
	}
	if err := a.ReviewDeployments("owner/repo", 42, DeploymentReview{EnvironmentIDs: []int64{7}, State: StateApproved}); err != nil {
		t.Fatal(err)
	}
	if want := `{"environment_ids":[7],"state":"approved","comment":""}`; posted != want {
		t.Errorf("posted %s, want %s", posted, want)
	}
	err = a.ReviewDeployments("owner/repo", 43, DeploymentReview{})
	if ErrorStatus(err) != http.StatusForbidden || ErrorMessage(err) != "Not a reviewer" {
		t.Errorf("refused: %d %q", ErrorStatus(err), ErrorMessage(err))
	}
}

func TestRESTListWorkflows(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/actions/workflows" {
			notFoundHandler(w, r)
			return
		}
		workflows := []map[string]any{{"id": 1, "name": "CI", "path": ".github/workflows/ci.yml", "state": "active"}}
		if r.URL.Query().Get("page") == "2" {
			workflows = []map[string]any{{"id": 2, "name": "Old", "state": "disabled_manually"}}
		}
		writeJSON(w, http.StatusOK, map[string]any{"total_count": 2, "workflows": workflows})
	})
	got, err := a.ListWorkflows("owner/repo")
	if err != nil || len(got) != 2 || got[0].Path != ".github/workflows/ci.yml" || got[1].State != "disabled_manually" {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := a.ListWorkflows("owner/none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestRESTArtifacts(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/actions/runs/42/artifacts":
			artifacts := []map[string]any{{"id": 1, "name": "app", "size_in_bytes": 123, "expires_at": "2026-12-19T10:00:00Z"}}
			if r.URL.Query().Get("page") == "2" {
				artifacts = []map[string]any{{"id": 2, "name": "old", "expired": true, "expires_at": nil}}
			}
			writeJSON(w, http.StatusOK, map[string]any{"total_count": 2, "artifacts": artifacts})
		case "/repos/owner/repo/actions/artifacts/1/zip":
			http.Redirect(w, r, "https://artifacts.blob.example.com/app.zip?sig=abc", http.StatusFound)
		case "/app.zip":
			if auth := r.Header.Get("Authorization"); auth != "" {
				t.Errorf("the token was sent to the storage host: %q", auth)
			}
			_, _ = io.WriteString(w, "zipped")
		default:
			writeJSON(w, http.StatusGone, map[string]string{"message": "Artifact has expired"})
		}
	})
	got, err := a.ListArtifacts("owner/repo", 42)
	if err != nil || len(got) != 2 || got[0].Size != 123 || !got[0].ExpiresAt.Equal(at("10:00:00")) || !got[1].Expired {
		t.Errorf("got %+v, %v", got, err)
	}
	body, err := a.DownloadArtifact("owner/repo", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if content, err := io.ReadAll(body); err != nil || string(content) != "zipped" {
		t.Errorf("content %q, %v", content, err)
	}
	if _, err := a.DownloadArtifact("owner/repo", 2); ErrorStatus(err) != http.StatusGone {
		t.Errorf("expired: %v", err)
	}
}

func TestRESTDispatchWorkflow(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refuse  bool // the server doesn't know return_run_details
		status  int
		want    int64
		wantLen int // requests
	}{
		{"run ID", false, http.StatusOK, 77, 1},
		{"no content", false, http.StatusNoContent, 0, 1},
		{"older server", true, http.StatusNoContent, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posted []string
			a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/repos/owner/repo/actions/workflows/5/dispatches" {
					notFoundHandler(w, r)
					return
				}
				body, _ := io.ReadAll(r.Body)
				posted = append(posted, string(body))
				switch {
				case tc.refuse && strings.Contains(string(body), "return_run_details"):
					writeJSON(w, http.StatusUnprocessableEntity,
						map[string]string{"message": `"return_run_details" is not a permitted key.`})
				case tc.status == http.StatusNoContent:
					w.WriteHeader(tc.status)
				default:
					writeJSON(w, tc.status, map[string]any{"workflow_run_id": 77})
				}
			})
			got, err := a.DispatchWorkflow("owner/repo", 5, "main", map[string]string{"dry-run": "true"})
			if err != nil || got != tc.want || len(posted) != tc.wantLen {
				t.Fatalf("got %d, %v, after %q", got, err, posted)
			}
			if want := `{"inputs":{"dry-run":"true"},"ref":"main","return_run_details":true}`; posted[0] != want {
				t.Errorf("posted %s, want %s", posted[0], want)
			}
			if _, err := a.DispatchWorkflow("owner/repo", 6, "main", nil); ErrorStatus(err) != http.StatusNotFound {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestRESTRepositoryDetails(t *testing.T) {
	a := newTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo":
			writeJSON(w, http.StatusOK, map[string]string{"default_branch": "trunk"})
		case "/repos/owner/repo/environments":
			writeJSON(w, http.StatusOK, map[string]any{"total_count": 2,
				"environments": []map[string]any{{"id": 1, "name": "env" + r.URL.Query().Get("page")}}})
		default:
			notFoundHandler(w, r)
		}
	})
	if branch, err := a.DefaultBranch("owner/repo"); err != nil || branch != "trunk" {
		t.Errorf("default branch %q, %v", branch, err)
	}
	if envs, err := a.ListEnvironments("owner/repo"); err != nil || !slices.Equal(envs, []string{"env1", "env2"}) {
		t.Errorf("environments %v, %v", envs, err)
	}
	if _, err := a.ListEnvironments("owner/none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestNewWithoutTokenAsksTheHost(t *testing.T) {
	for host, want := range map[string]string{
		"":                "https://api.github.com/",
		"github.com":      "https://api.github.com/",
		"acme.ghe.com":    "https://api.acme.ghe.com/",
		"git.example.com": "https://git.example.com/api/v3/",
	} {
		a, err := New("", host)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.(*restAPI).client.(anonymousClient).baseURL; got != want {
			t.Errorf("host %q: requests go to %s, want %s", host, got, want)
		}
	}
}
