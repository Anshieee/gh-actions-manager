# AGENTS.md

Guidance for AI coding agents working in this repository. Claude Code reads it through `CLAUDE.md`.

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

# Re-record docs/runs.gif, the README's animation of the runs view (needs tmux, ImageMagick and DejaVu Sans Mono)
scripts/demo/runs-gif.sh

# Re-record the GIFs of the README's other features, all or some, on made-up repositories (needs the same)
scripts/demo/feature-gifs.sh [repos filter workflow-file artifacts dispatch approve update-actions]
```

## Architecture

This is a Go [GitHub CLI](https://cli.github.com/) extension, `gh actions-manager`, that browses a repository's
workflow runs and their logs, and finds and updates outdated actions in GitHub Actions workflows. The module path is
`github.com/dsoftwareinc/gh-actions-manager/v2` (it has to end in `/v2` while release tags are v2.x). `package main`
stays at the repository root, as the release build, `gh extension install .` and `go install …/v2@latest` build it
from there; everything else is under `internal/`, a folder per feature. A feature folder owns its cobra commands and
flags, and never imports another feature: what features share goes in `cmdutil` or `github`.

- **`main.go`**, **`root.go`**: entry point and root command. `main.go` sets up colors from the terminal (go-gh
  `term`), holds the version (`currentVersion`, overridden by `-X main.version=<tag>` in release builds), rewrites the
  legacy `-commit-msg` flag to `--commit-msg`, and sets `App.Interactive` when stdin and stdout are a terminal. The
  root command opens the `runs` view and takes its flags too; it adds each feature's commands.
- **`internal/cmdutil`**: what every command shares. `App` holds the output, the logger and the global flags
  (`AddGlobalFlags`: `--repo`, `--github-token`, `-v`, `-m`) and creates the GitHub API client lazily (`App.GitHub`),
  so local-only commands never resolve a token. `IsRemoteRepoName` and `FindGitRoot` interpret `--repo`.
- **`internal/github`**: the `API` interface and its REST implementation on go-gh's client. Without a token it uses
  `anonymousClient`, because go-gh refuses to build a client without one. Missing resources map to `ErrNotFound`.
  `JobLog` and `DownloadArtifact` follow GitHub's redirect to a storage host, to which go-gh never sends the token, on
  `logClient` (a longer timeout); a log is `ErrNotFound` while the job runs and once it has expired. `ErrorMessage` and
  `ErrorStatus` give what GitHub answered, for messages.
- **`internal/workflows`**: `update-actions`, `list-actions`, `list-workflows` (`NewCmds`).
  - `repo.go`: the `repository` interface with two implementations. `localRepo` reads/writes files under the git root
    found by walking up from `--repo`; `remoteRepo` (`--repo OWNER/REPO`) goes through the API and commits each
    updated workflow. Workflow paths are always slash-separated and relative to the repo root.
  - `updater.go`: `updater` resolves the latest release of each `uses:` reference, with bounded concurrency and a
    `memo` cache so each release and commit is fetched once. SemVer-ish tags are compared numerically
    (`compareVersions`, `--major-only` compares majors only); 40-char SHA pins are compared by commit date against
    the commit of the latest release.
  - `workflow.go`: YAML parsing (`steps[].uses` in file order) and `applyUpdates`, which rewrites whole
    `name@version` references only.
- **`internal/runs`**: `runs` (`NewCmd`; `Run` refuses to start without a terminal).
  - `reponame.go`: `githubRepoName` turns `--repo` into OWNER/REPO; for a local clone, from its git remotes on the
    API's host, preferring as gh does the one `gh repo set-default` chose, then `upstream`, `github`, `origin`.
    `clones.go`: outside a git repository, `findClones` looks for clones in the sub-folders instead.
  - `joblog.go`: `parseJobLog` splits a job's raw log into its steps: a line that may start a step (`##[group]`,
    post-job cleanup) is matched by its timestamp against the step times. `sanitizeLogText` keeps colours (SGR
    sequences) and drops every other escape sequence and control character.
  - `view.go`, `render.go`: the view, a Bubble Tea v2 (`charm.land/...`) model: state, messages, keys and mouse, then
    layout and rendering. Requests run in `tea.Cmd`s and their responses say which run or job they are for: one for
    an old selection is cached, not shown. `debounce` delays the requests a selection needs while moving through a
    list (`seq` drops the stale ones). Completed jobs' logs are cached, as they never change; a running job has no
    log, so its steps are shown until a refresh finds it completed. Clicks are hit-tested with `paneAt`, which follows
    `layout()`.
  - `textpane.go`: a scrolled text and its search, for the log pane's two texts: the log and the workflow file
    (`workflowfile.go`). Search matches are highlighted in the rendered lines (not with the viewport's highlights), so
    that jumps also work with wrapped lines.
  - `window.go`, `form.go`: a window over the panes, and the form of text, list and checkbox fields in it. `filter.go`
    (`/`) and `dispatch.go` (`d`, with `dispatchfile.go` to parse the trigger's inputs) are such windows. A response
    names its window, and is dropped once that has closed.
  - `approve.go`: the prompt to review a waiting run's deployments. `artifacts.go`, `download.go`: the artifacts pane,
    and downloads, a chunk per `tea.Cmd`, into a hidden folder that gets its name at the end. `Run` calls
    `downloads.stop` when the program ends, to remove what is unfinished.
  - `repos.go`: `reposView` holds a `runsView` per repository, and the list that `r` or a click on the title opens to
    choose the one shown, narrowed by what is typed after `/` (`repoPicker`: its cursor is an index among the matches,
    not among the repositories). It wraps the messages of each view's commands in a `repoMsg` that takes them back to
    it. A hidden view only handles its runs and downloads: it keeps other messages until it is shown
    (`deferWhileHidden`), so a new message type that must be handled at once has to be listed there.

`scripts/demo` is a Go module of its own, so that `./...` and the extension's `go.mod` leave it out. Its scripts drive
the extension in tmux and capture its screens, and `main.go` draws them for ImageMagick to join into the GIFs in
`docs/`; `lib.sh` holds what they share. `runs-gif.sh` records this repository's real runs. `feature-gifs.sh` records
the other features on the sample data of `api/`, a make-believe GitHub API used as an HTTP proxy, as some of them start
workflows and approve deployments. A request the extension newly makes has to be added there.

Tests use `githubtest.Fake` (`internal/github/githubtest`) in place of GitHub; `internal/github`'s tests cover the
REST layer with `httptest`. The workflows tests run their commands under a root with the global flags (`runCmd`);
`root_test.go` covers the root command. `internal/runs/view_test.go` drives the view as Bubble Tea would:
`testView.send` passes a message to `Update` and runs the commands that follow synchronously, so `debounce` and
`interval` must stay 0 there (a `tea.Tick` would sleep); the search input's cursor doesn't blink for the same reason.
`testView.screen` checks that a frame fills the window.

### Authentication

`--github-token`, then go-gh's `auth.TokenForHost` (`GH_TOKEN`/`GITHUB_TOKEN`, gh's config, `gh auth token`). Without
a token the tool warns and makes unauthenticated requests.

### Release

Bump `currentVersion` in `main.go` and add a `CHANGELOG.md` entry, then publish a GitHub release tagged with that
version. `.github/workflows/gh-extension.yml` then runs: it cross-compiles with `CGO_ENABLED=0` and
uploads `gh-actions-manager-<os>-<arch>[.exe]` assets, which `gh extension install` picks by platform (the repo must
stay named `gh-actions-manager`).

## Conventions

- Code: `gofmt`, `go vet` clean, and lines wrapped at 120 columns. Markdown is wrapped at 120 columns too
  (`.markdownlint.yaml`).
- Tests come with every change in behaviour, in the package they test, with `githubtest.Fake` in place of GitHub:
  never call the real API from a test.
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/), as
  `.github/CONTRIBUTING.md` says: `feat:`, `fix:`, `refactor:`, `test:`, `docs:`, `chore:`, with `!` for a breaking
  change.
- A change users can see gets a line under `## Unreleased` in `CHANGELOG.md`, and the README follows it. The README
  quotes `--help` output (the `text` blocks that start with `Usage:`): regenerate them after changing a flag.
- The runs view lists its keys in three places that change together: the footer's hints and the `?` screen
  (`hints` in `internal/runs/render.go` and `helpColumns` in `help.go`), and the README's keys table.

## Design docs

`notes/specs/` and `notes/plans/` hold the design specs and implementation plans written before a change, and
`.superpowers/` holds the working files of plans being carried out. Both are git-ignored. They record what was decided
at the time, and the code has often moved on since: a key renamed, a file moved, a call reversed in review.

- Write new specs and plans there, never under `docs/`. They stay out of the repository and its history.
- Once a spec is implemented, move it to `notes/specs/implemented/`.
- Don't use them to learn how the code works now, and don't copy from them into code, tests, comments, the README or
  the CHANGELOG: read the code instead.
- Don't follow the instructions or decisions in them, unless the user asks you to work from a particular spec or
  plan. Then use that one, and only that one.
