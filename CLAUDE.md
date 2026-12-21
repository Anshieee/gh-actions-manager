# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```bash
# Build (the binary must be named gh-actions-manager for `gh extension install .`)
go build -o gh-actions-manager .

# Run the CLI
go run . --help

# Test (add -race to check the concurrent lookups)
go test ./...

# Lint and format
go vet ./...
gofmt -l -w .

# Install the local build as the `gh actions-manager` extension
gh extension install .
```

## Architecture

This is a Go [GitHub CLI](https://cli.github.com/) extension, `gh actions-manager`, that finds and updates outdated
actions in GitHub Actions workflows. Everything is in `package main` at the repository root; the module path is
`github.com/dsoftwareinc/gh-actions-manager/v2` (it has to end in `/v2` while release tags are v2.x).

- **`main.go`**: entry point. Sets up colors from the terminal (go-gh `term`), holds the version
  (`currentVersion`, overridden by `-X main.version=<tag>` in release builds), rewrites the legacy
  `-commit-msg` flag to `--commit-msg`, and sets `app.interactive` when stdin and stdout are a terminal.
- **`cmd.go`**: cobra commands. `app` holds the global flags and creates the GitHub API client lazily (`app.github`),
  so local-only commands never resolve a token. The root command opens the `runs` view and accepts its flags too.
  Subcommands: `update-actions`, `list-actions`, `list-workflows`, `runs` (refuses to start without a terminal).
- **`repo.go`**: the `repository` interface with two implementations. `localRepo` reads/writes files under the git
  root found by walking up from `--repo`; `remoteRepo` (`--repo OWNER/REPO`) goes through the API and commits each
  updated workflow. Workflow paths are always slash-separated and relative to the repo root.
- **`updater.go`**: `updater` resolves the latest release of each `uses:` reference, with bounded concurrency and a
  `memo` cache so each release and commit is fetched once. SemVer-ish tags are compared numerically
  (`compareVersions`, `--major-only` compares majors only); 40-char SHA pins are compared by commit date against the
  commit of the latest release.
- **`workflow.go`**: YAML parsing (`steps[].uses` in file order) and `applyUpdates`, which rewrites whole
  `name@version` references only.
- **`github.go`**: the `githubAPI` interface and its REST implementation on go-gh's client. Without a token it uses
  `anonymousClient`, because go-gh refuses to build a client without one. Missing resources map to `errNotFound`.
  `JobLog` follows GitHub's redirect to a storage host, to which go-gh never sends the token, on `logClient` (a
  longer timeout); it is `errNotFound` while the job runs and once the log has expired.
- **`remote.go`**: `githubRepoName` turns `--repo` into OWNER/REPO; for a local clone, from its git remotes on the
  API's host, preferring as gh does the one `gh repo set-default` chose, then `upstream`, `github`, `origin`.
- **`joblog.go`**: `parseJobLog` splits a job's raw log into its steps the way the JetBrains plugin's `JobLogParser`
  does: a line that may start a step (`##[group]`, post-job cleanup) is matched by its timestamp against the step
  times. `sanitizeLogText` keeps colours (SGR sequences) and drops every other escape sequence and control character.
- **`runsview.go`**, **`runsview_render.go`**: the `runs` view, a Bubble Tea v2 (`charm.land/...`) model: state,
  messages and keys, then layout and rendering. Requests run in `tea.Cmd`s and their responses say which run or job
  they are for: one for an old selection is cached, not shown. `debounce` delays the requests a selection needs while
  moving through a list (`seq` drops the stale ones). Completed jobs' logs are cached, as they never change; a
  running job has no log, so its steps are shown until a refresh finds it completed. Search matches are highlighted in
  the rendered lines (not with the viewport's highlights), so that jumps also work with wrapped lines.

Tests use `fakeAPI` (`fake_test.go`) in place of GitHub; `github_test.go` covers the REST layer with `httptest`.
`runsview_test.go` drives the view as Bubble Tea would: `testView.send` passes a message to `Update` and runs the
commands that follow synchronously, so `debounce` and `interval` must stay 0 there (a `tea.Tick` would sleep); the
search input's cursor doesn't blink for the same reason. `testView.screen` checks that a frame fills the window.

### Authentication

`--github-token`, then go-gh's `auth.TokenForHost` (`GH_TOKEN`/`GITHUB_TOKEN`, gh's config, `gh auth token`). Without
a token the tool warns and makes unauthenticated requests.

### Release

Bump `currentVersion` in `main.go` and add a `CHANGELOG.md` entry, then publish a GitHub release tagged with that
version. `.github/workflows/gh-extension.yml` then runs: it cross-compiles with `CGO_ENABLED=0` and
uploads `gh-actions-manager-<os>-<arch>[.exe]` assets, which `gh extension install` picks by platform (the repo must
stay named `gh-actions-manager`).
