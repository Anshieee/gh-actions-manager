// Command api is a make-believe GitHub API with the sample repositories that feature-gifs.sh records: nothing it shows
// is real, and starting a workflow or approving a deployment there does nothing. It listens on a free port of the local
// machine, prints its address, and is meant to be used as an HTTP proxy, for the host github.localhost:
//
//	HTTP_PROXY=http://ADDRESS GH_HOST=github.localhost gh-actions-manager --github-token demo --repo acme/shop
package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type object = map[string]any

type step struct {
	name, conclusion string
	seconds          int
	log              []string
}

type job struct {
	id                       int64
	name, status, conclusion string
	steps                    []step
}

type run struct {
	id                        int64
	workflow                  int64
	number                    int
	title, event, branch, who string
	status, conclusion        string
	started                   time.Time
	seconds                   int
	jobs                      []job
	artifacts                 []object
}

type server struct {
	mu   sync.Mutex
	runs map[string][]*run // repository -> runs, newest first
}

const (
	workflowCI = iota + 1
	workflowDeploy
	workflowNightly
)

var workflowNames = map[int64][2]string{
	workflowCI:      {"CI", ".github/workflows/ci.yml"},
	workflowDeploy:  {"Deploy", ".github/workflows/deploy.yml"},
	workflowNightly: {"Nightly", ".github/workflows/nightly.yml"},
}

const ciFile = `name: CI
on:
  push:
    branches: [main]
  pull_request:

jobs:
  lint:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - run: make lint

  test:
    runs-on: ubuntu-latest
    services:
      postgres:
        image: postgres:18
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version-file: go.mod
      - run: make test

  build:
    needs: [lint]
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - run: make build
      - uses: actions/upload-artifact@v6
        with:
          name: shop-linux-amd64
          path: dist/
`

const deployFile = `name: Deploy
on:
  workflow_dispatch:
    inputs:
      environment:
        description: Where to deploy
        type: environment
        required: true
      version:
        description: The version to deploy, such as 2.4.0
        required: true
      log_level:
        type: choice
        options: [info, debug, warning]
      dry_run:
        description: Only show what would change
        type: boolean
        default: false
jobs:
  deploy:
    runs-on: ubuntu-latest
    environment: ${{ inputs.environment }}
    steps:
      - uses: actions/checkout@v7
      - run: make deploy
`

const nightlyFile = `name: Nightly
on:
  schedule:
    - cron: "0 3 * * *"
  workflow_dispatch:
jobs:
  e2e:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - run: make e2e
`

func setUp() step {
	return step{"Set up job", "success", 2, []string{"Current runner version: '2.338.2'",
		"##[group]Runner Image", "Image: ubuntu-26.04", "##[endgroup]", "Prepare all required actions",
		"Download action repository 'actions/checkout@v7'"}}
}

func checkout() step {
	return step{"Run actions/checkout@v7", "success", 1, []string{"##[group]Run actions/checkout@v7",
		"with:", "  repository: acme/shop", "##[endgroup]", "Syncing repository: acme/shop"}}
}

func command(cmd, conclusion string, seconds int, lines ...string) step {
	return step{"Run " + cmd, conclusion, seconds,
		append([]string{"##[group]Run " + cmd, "[command]" + cmd, "##[endgroup]"}, lines...)}
}

func done(name, conclusion string, steps ...step) job {
	return job{name: name, status: "completed", conclusion: conclusion,
		steps: append([]step{setUp(), checkout()}, steps...)}
}

func ciJobs(failing bool) []job {
	test := done("test", "success", command("make test", "success", 48, "ok   acme/shop/cart      0.412s",
		"ok   acme/shop/checkout  1.873s", "ok   acme/shop/giftcard  0.094s", "ok   acme/shop/stock     0.730s"))
	if failing {
		// Long enough to scroll, so that the view is seen to open on the error.
		lines := []string{"go: downloading github.com/jackc/pgx/v5 v5.9.2",
			"go: downloading github.com/shopspring/decimal v1.4.0", "?    acme/shop/cmd/shop  [no test files]"}
		passed := func(packages ...string) {
			for _, pkg := range packages {
				lines = append(lines, fmt.Sprintf("ok   acme/shop/%-10s %d.%03ds", pkg, len(pkg)%3, 97*len(pkg)%1000))
			}
		}
		passed("accounts", "address", "audit", "basket", "billing", "cart", "catalog")
		lines = append(lines, "--- FAIL: TestDiscountedTotal (0.02s)", "    checkout_test.go:88: total = 4.91, want 4.90",
			"FAIL acme/shop/checkout  1.901s")
		passed("coupons", "currency", "customers", "emails", "events", "fraud", "giftcard", "inventory", "invoices",
			"loyalty", "orders", "payments", "search", "shipping", "stock")
		lines = append(lines, "FAIL", "make: *** [Makefile:12: test] Error 1", "##[error]Process completed with exit code 2.")
		test = done("test", "failure", command("make test", "failure", 41, lines...))
	}
	return []job{
		done("lint", "success", command("make lint", "success", 12, "0 issues.")),
		test,
		done("build", "success", command("make build", "success", 27, "Building shop for linux/amd64",
			"Wrote dist/shop (18.2 MB)")),
	}
}

func deployJobs(status, conclusion string) []job {
	deploy := job{name: "deploy", status: status, conclusion: conclusion}
	if status == "completed" {
		deploy = done("deploy", conclusion, command("make deploy", conclusion, 33, "Deploying to production", "Healthy"))
	}
	return []job{done("build", "success", command("make build", "success", 27, "Building shop for linux/amd64")), deploy}
}

func newServer() *server {
	now := time.Now().UTC()
	ago := func(minutes int) time.Time { return now.Add(-time.Duration(minutes) * time.Minute) }
	artifact := func(id int64, name string, size int64) object {
		return object{"id": id, "name": name, "size_in_bytes": size, "expires_at": now.Add(90 * 24 * time.Hour)}
	}
	built := func() []object {
		return []object{artifact(1, "shop-linux-amd64", 7_340_032), artifact(2, "shop-darwin-arm64", 7_130_316),
			artifact(3, "coverage-report", 412_300)}
	}
	ok := func(id int64, number int, title, branch, who string, minutes int) *run {
		event := "push"
		if branch != "main" {
			event = "pull_request"
		}
		return &run{id: id, workflow: workflowCI, number: number, title: title, event: event, branch: branch, who: who,
			status: "completed", conclusion: "success", started: ago(minutes), seconds: 74, jobs: ciJobs(false)}
	}
	failedRun := func(r *run) *run {
		r.conclusion, r.jobs = "failure", ciJobs(true)
		return r
	}
	withArtifacts := func(r *run) *run {
		r.artifacts = built()
		return r
	}
	s := &server{runs: map[string][]*run{
		"acme/shop": {
			{id: 120, workflow: workflowDeploy, number: 31, title: "Deploy 2.4.0", event: "workflow_dispatch",
				branch: "main", who: "mona", status: "waiting", started: ago(4), jobs: deployJobs("waiting", "")},
			withArtifacts(ok(119, 418, "Round discounts to the cent", "main", "mona", 9)),
			failedRun(ok(118, 417, "Pay with a gift card", "gift-cards", "hubot", 26)),
			ok(117, 416, "Show the stock on the product page", "stock", "octocat", 58),
			{id: 116, workflow: workflowNightly, number: 204, title: "Nightly", event: "schedule", branch: "main",
				who: "mona", status: "completed", conclusion: "success", started: ago(310), seconds: 412,
				jobs: []job{done("e2e", "success", command("make e2e", "success", 390, "42 passed"))}},
			failedRun(ok(115, 415, "Add gift cards", "gift-cards", "hubot", 340)),
			ok(114, 414, "Speed up the search", "main", "octocat", 420),
			{id: 113, workflow: workflowDeploy, number: 30, title: "Deploy 2.3.1", event: "workflow_dispatch",
				branch: "main", who: "mona", status: "completed", conclusion: "success", started: ago(1500), seconds: 64,
				jobs: deployJobs("completed", "success")},
		},
		"acme/api": {failedRun(ok(220, 902, "Limit the requests per key", "rate-limit", "octocat", 3)),
			ok(219, 901, "List the orders by date", "main", "mona", 95)},
		"acme/docs":   {ok(320, 77, "Explain gift cards", "main", "hubot", 41)},
		"acme/mobile": {ok(420, 512, "Dark mode", "main", "octocat", 12)},
	}}
	running := s.runs["acme/mobile"][0]
	running.status, running.conclusion = "in_progress", ""
	running.jobs[1] = job{name: "test", status: "in_progress"}
	for _, runs := range s.runs {
		for _, r := range runs {
			r.setJobIDs(r.id)
		}
	}
	return s
}

// setJobIDs gives the jobs of a run their IDs.
func (r *run) setJobIDs(id int64) {
	for i := range r.jobs {
		r.jobs[i].id = id*10 + int64(i)
	}
}

func (r *run) json() object {
	name := workflowNames[r.workflow]
	end := r.started.Add(time.Duration(r.seconds) * time.Second)
	return object{"id": r.id, "name": name[0], "path": name[1], "display_title": r.title, "run_number": r.number,
		"run_attempt": 1, "event": r.event, "status": r.status, "conclusion": r.conclusion, "head_branch": r.branch,
		"head_sha": "4f2a91c07be35d1886ea0c94d2b7f3615a8e9d02", "created_at": r.started, "run_started_at": r.started,
		"updated_at": end, "actor": object{"login": r.who}}
}

func (r *run) jobsJSON() []object {
	var jobs []object
	for _, j := range r.jobs {
		at := r.started
		var steps []object
		for i, st := range j.steps {
			end := at.Add(time.Duration(st.seconds) * time.Second)
			steps = append(steps, object{"number": i + 1, "name": st.name, "status": "completed",
				"conclusion": st.conclusion, "started_at": at, "completed_at": end})
			at = end
		}
		o := object{"id": j.id, "run_id": r.id, "name": j.name, "status": j.status, "conclusion": j.conclusion,
			"steps": steps}
		if j.status == "completed" || j.status == "in_progress" {
			o["started_at"] = r.started
		}
		if j.status == "completed" {
			o["completed_at"] = at
		}
		jobs = append(jobs, o)
	}
	return jobs
}

func (s *server) find(r *http.Request) *run {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	for _, candidate := range s.runs[repoOf(r)] {
		if candidate.id == id {
			return candidate
		}
	}
	return nil
}

func repoOf(r *http.Request) string { return r.PathValue("owner") + "/" + r.PathValue("repo") }

func reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Print(err)
	}
}

func (s *server) listRuns(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	matches := func(run *run) bool {
		is := func(key, value string) bool { return q.Get(key) == "" || q.Get(key) == value }
		file := strings.TrimPrefix(workflowNames[run.workflow][1], ".github/workflows/")
		workflow := r.PathValue("workflow")
		return (workflow == "" || workflow == file || workflow == strconv.FormatInt(run.workflow, 10)) &&
			is("branch", run.branch) && is("event", run.event) && is("actor", run.who) &&
			(is("status", run.status) || is("status", run.conclusion))
	}
	runs := []object{}
	for _, run := range s.runs[repoOf(r)] {
		if matches(run) {
			runs = append(runs, run.json())
		}
	}
	reply(w, object{"total_count": len(runs), "workflow_runs": runs})
}

func (s *server) jobLog(w http.ResponseWriter, r *http.Request) {
	for _, run := range s.runs[repoOf(r)] {
		for _, j := range run.jobs {
			if strconv.FormatInt(j.id, 10) != r.PathValue("id") {
				continue
			}
			at := run.started
			for _, st := range j.steps {
				for i, line := range st.log {
					t := at.Add(time.Duration(i+1) * time.Millisecond)
					fmt.Fprintf(w, "%s %s\n", t.Format("2006-01-02T15:04:05.0000000Z"),
						strings.ReplaceAll(line, "acme/shop", repoOf(r)))
				}
				at = at.Add(time.Duration(st.seconds) * time.Second)
			}
			return
		}
	}
	http.NotFound(w, r)
}

func (s *server) dispatch(w http.ResponseWriter, r *http.Request) {
	workflow, _ := strconv.ParseInt(r.PathValue("workflow"), 10, 64)
	var request struct {
		Ref    string            `json:"ref"`
		Inputs map[string]string `json:"inputs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.runs[repoOf(r)] = append([]*run{{id: 121, workflow: workflow, number: 32,
		title: strings.TrimSpace(workflowNames[workflow][0] + " " + request.Inputs["version"]), event: "workflow_dispatch",
		branch: request.Ref, who: "mona", status: "queued", started: time.Now().UTC(),
		jobs: []job{{id: 1210, name: "build", status: "queued"}, {id: 1211, name: "deploy", status: "queued"}},
	}}, s.runs[repoOf(r)]...)
	reply(w, object{"workflow_run_id": 121})
}

func (s *server) review(w http.ResponseWriter, r *http.Request) {
	run := s.find(r)
	if run == nil {
		http.NotFound(w, r)
		return
	}
	run.status = "in_progress"
	run.jobs[1].status = "in_progress"
	run.started = time.Now().UTC().Add(-40 * time.Second)
	reply(w, []object{})
}

func (s *server) pending(w http.ResponseWriter, r *http.Request) {
	deployments := []object{}
	if run := s.find(r); run != nil && run.status == "waiting" {
		deployments = append(deployments, object{"environment": object{"id": 1, "name": "production"},
			"current_user_can_approve": true})
	}
	reply(w, deployments)
}

// artifact sends a zip slowly enough to see the progress.
func artifact(w http.ResponseWriter, r *http.Request) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, size := range map[string]int{"shop": 7_300_000, "README.md": 2_000, "LICENSE": 1_100} {
		f, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			log.Fatal(err)
		}
		content := make([]byte, size)
		rand.New(rand.NewSource(1)).Read(content)
		if _, err := f.Write(content); err != nil {
			log.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		log.Fatal(err)
	}
	for b.Len() > 0 {
		if _, err := w.Write(b.Next(256 << 10)); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		time.Sleep(100 * time.Millisecond)
	}
}

var releases = map[string][2]string{ // the latest release, and its commit
	"actions/checkout":        {"v7.0.1", "1af3b93b6815bc44a9784bd300feb67ff0d1eeb3"},
	"actions/setup-go":        {"v7.1.0", "7a3fe6cf4cb3a834922a1244abfce67bcef6a0c5"},
	"actions/upload-artifact": {"v6.0.0", "b7c566a772e6b6bfb58ed0dc250532a479d7789f"},
	"acme/workflows":          {"v3.2.0", "9c1e4d07a2b85f36e0d9c7418ab25f6e3d10c94b"},
}

func latestRelease(w http.ResponseWriter, r *http.Request) {
	release, ok := releases[repoOf(r)]
	if !ok {
		http.NotFound(w, r)
		return
	}
	reply(w, object{"tag_name": release[0], "published_at": time.Now()})
}

func commit(w http.ResponseWriter, r *http.Request) {
	ref, date := r.PathValue("ref"), time.Now().AddDate(-1, 0, 0)
	if release := releases[repoOf(r)]; ref == release[0] {
		ref, date = release[1], time.Now()
	}
	reply(w, object{"sha": ref, "commit": object{"committer": object{"date": date}}})
}

func contents(w http.ResponseWriter, r *http.Request) {
	files := map[string]string{"ci.yml": ciFile, "deploy.yml": deployFile, "nightly.yml": nightlyFile}
	content, ok := files[r.PathValue("file")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	reply(w, object{"encoding": "base64", "sha": "0", "content": base64.StdEncoding.EncodeToString([]byte(content))})
}

func main() {
	s := newServer()
	locked := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			defer s.mu.Unlock()
			h(w, r)
		}
	}
	const repo = "/repos/{owner}/{repo}"
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+repo, func(w http.ResponseWriter, r *http.Request) {
		reply(w, object{"default_branch": "main"})
	})
	mux.HandleFunc("GET "+repo+"/actions/runs", locked(s.listRuns))
	mux.HandleFunc("GET "+repo+"/actions/workflows/{workflow}/runs", locked(s.listRuns))
	mux.HandleFunc("GET "+repo+"/actions/workflows", func(w http.ResponseWriter, r *http.Request) {
		var workflows []object
		for id := int64(workflowCI); id <= workflowNightly; id++ {
			name := workflowNames[id]
			workflows = append(workflows, object{"id": id, "name": name[0], "path": name[1], "state": "active"})
		}
		reply(w, object{"total_count": len(workflows), "workflows": workflows})
	})
	mux.HandleFunc("POST "+repo+"/actions/workflows/{workflow}/dispatches", locked(s.dispatch))
	mux.HandleFunc("GET "+repo+"/actions/runs/{id}/jobs", locked(func(w http.ResponseWriter, r *http.Request) {
		if run := s.find(r); run != nil {
			reply(w, object{"total_count": len(run.jobs), "jobs": run.jobsJSON()})
		}
	}))
	mux.HandleFunc("GET "+repo+"/actions/runs/{id}/artifacts", locked(func(w http.ResponseWriter, r *http.Request) {
		if run := s.find(r); run != nil {
			reply(w, object{"total_count": len(run.artifacts), "artifacts": run.artifacts})
		}
	}))
	mux.HandleFunc("GET "+repo+"/actions/runs/{id}/pending_deployments", locked(s.pending))
	mux.HandleFunc("POST "+repo+"/actions/runs/{id}/pending_deployments", locked(s.review))
	mux.HandleFunc("GET "+repo+"/actions/jobs/{id}/logs", locked(s.jobLog))
	mux.HandleFunc("GET "+repo+"/actions/artifacts/{id}/zip", artifact)
	mux.HandleFunc("GET "+repo+"/environments", func(w http.ResponseWriter, r *http.Request) {
		reply(w, object{"total_count": 2, "environments": []object{{"id": 2, "name": "staging"},
			{"id": 1, "name": "production"}}})
	})
	mux.HandleFunc("GET "+repo+"/contents/.github/workflows/{file}", contents)
	mux.HandleFunc("GET "+repo+"/releases/latest", latestRelease)
	mux.HandleFunc("GET "+repo+"/commits/{ref}", commit)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(listener.Addr())
	log.Fatal(http.Serve(listener, mux))
}
