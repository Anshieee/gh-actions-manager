# gh actions-manager

Debug CI failures without leaving your terminal, and keep your pinned actions current.

![A failed run opens on its error; then a search of its log](docs/runs.gif)

- **From a red run to its error in one key.** A failed run opens on its first error, its log is split by step, and
  `e`, `[` `]` and `/` move through it.
- **Nothing to set up.** A [GitHub CLI](https://cli.github.com/) extension that uses your `gh` login, in any clone,
  or on any repository with `--repo OWNER/REPO`.
- **One tool for your CI.** Browse runs, start workflows, approve deployments and download artifacts, and update
  outdated actions in local clones or remote repositories, keeping those pinned to a commit pinned.

Free and open source (BSD 3-Clause). Actions Manager, in your terminal and in your IDE: for JetBrains IDEs, see the
[GitHub Actions Manager plugin](https://plugins.jetbrains.com/plugin/19347-github-actions-manager).

## Features

- [Browse runs, jobs and logs](#runs-default): logs split into steps, errors first, with search. It refreshes by itself.
- [Switch between repositories](#switch-between-repositories), from a folder of clones.
- [Filter the runs](#filter-the-runs) by workflow, branch, user, event or status.
- [Read the workflow file](#read-the-workflow-file-of-a-run) as it was for the run.
- [Download artifacts](#download-artifacts), unzipped.
- [Run a workflow by hand](#run-a-workflow-by-hand), with a form for its inputs.
- [Approve deployments](#approve-deployments) that wait for a review.
- [Update outdated actions](#update-actions) and reusable workflows, keeping those pinned to a commit SHA pinned.

## Installation

Requires the [GitHub CLI](https://cli.github.com/) (`gh`).

```shell
gh extension install dsoftwareinc/gh-actions-manager
```

This installs a precompiled binary for your platform (Linux, macOS, Windows or FreeBSD) and adds the
`gh actions-manager` command.

```shell
# Upgrade to the latest release
gh extension upgrade actions-manager

# Uninstall
gh extension remove actions-manager
```

It also runs without the GitHub CLI, as the standalone `gh-actions-manager` command: download the binary for your
platform from the [releases page](https://github.com/dsoftwareinc/gh-actions-manager/releases), or install it with Go:

```shell
go install github.com/dsoftwareinc/gh-actions-manager/v2@latest
```

### Coming from `gh actions-update` or `github-actions-cli`

> [!NOTE]
> From v2.0.0 on, this extension is written in Go. Up to v1.2.5 it was the `github-actions-cli` Python package, which
> is no longer maintained. The `analyze-orgs` command was dropped in the rewrite; see the [changelog](CHANGELOG.md)
> for the other changes.
>
> The extension used to be called `gh actions-update` (repository `dsoftwareinc/gh-actions-update`). To switch an
> existing install to the new name:
>
> ```shell
> gh extension remove actions-update
> gh extension install dsoftwareinc/gh-actions-manager
> ```

## Quick start

Run inside a local repository clone (or any directory in it) to browse its latest workflow runs, the jobs of a run and
their logs:

```shell
gh actions-manager
```

A failed run opens on its first error. Press `?` in the view for its keys; see [`runs`](#runs-default) for more.

To see which actions have updates available:

```shell
gh actions-manager update-actions
```

```text
GitHub Actions CLI, scanning repo in /path/to/repo
.github/workflows/publish.yml (Upload Python Package):
	actions/checkout                           v5 ==> v7.0.1
	actions/setup-python                       v6 ==> v7.1.0
	pypa/gh-action-pypi-publish        release/v1
```

Actions with an `==>` have a newer version available. To apply the updates, pass `--update`:

```shell
gh actions-manager update-actions --update
```

If your workflows pin major tags (`actions/checkout@v5`), add `-m` to keep them that way. Without it, the latest
full version is suggested (`v7.0.1`), and even an up-to-date `@v7` is flagged because `v7.0.1` is newer:

```shell
gh actions-manager update-actions -m --update
```

```text
.github/workflows/publish.yml (Upload Python Package):
	actions/checkout                           v5 ==> v7
	actions/setup-python                       v6 ==> v7
	pypa/gh-action-pypi-publish        release/v1
```

Actions pinned to a commit SHA are flagged when the commit of the latest release is newer than the pinned one. They stay
pinned when updated: `actions/checkout@<old SHA> # v5.0.0` becomes `actions/checkout@<new SHA> # v7.0.1`.

Reusable workflows that a job calls (`uses: OWNER/REPO/.github/workflows/build.yml@v1`) are checked like actions.

## Authentication

If you are logged in with `gh auth login`, there is nothing else to set up: the extension uses your GitHub CLI token.

A token is needed to query the GitHub API for the latest action versions. It is taken from, in order:

1. the `--github-token` option
2. the `GH_TOKEN` or `GITHUB_TOKEN` environment variable
3. the GitHub CLI's logged-in account (`gh auth token`)

Without a token, the extension still works with public repositories, but GitHub allows only 60 unauthenticated API
requests per hour.

Updating a **remote** repository commits to it, so the token needs push access to that repository.

The `runs` view uses the same token to read the runs, jobs, logs and artifacts of a repository.
Running a workflow by hand needs write access to the repository's Actions (the `repo` scope for a classic token).

## Commands

### `runs` (default)

Browse a repository's latest workflow runs, the jobs of a run and the log of a job, in a full-screen view.

This is the command that runs when you invoke `gh actions-manager` with no subcommand, and it takes the same options
either way.

```shell
gh actions-manager runs
gh actions-manager runs --branch main --workflow ci.yml
gh actions-manager --repo OWNER/REPO runs --status failure
```

- The runs are listed newest first, with the jobs of the selected run under them and the log of the selected job
  beside them (under them in a narrow terminal). Jobs named `group / job`, as reusable workflows name theirs, are
  grouped.
- Started in a folder that isn't in a git repository, the view looks for clones in its sub-folders, 3 levels down, and
  shows the first one. `r`, or a click on the repository's name at the top (`OWNER/REPO ▾`), lists them all with the
  status of their newest runs, to choose another; `/` there narrows the list to those that match what you type. Those
  not shown only refresh their status, every 4 intervals.
- The log is split into the job's steps, with GitHub's errors, warnings and commands in color.
- A failed run opens on its first failed job, scrolled to its first error.
- The view refreshes every 30 seconds (`--interval`). GitHub only provides the log of a job once it has completed:
  until then, its steps and their status are shown.
- A run that waits for approval shows the environments it waits for. `a` opens a prompt with room for a comment:
  `enter` approves the deployments, `ctrl+r` rejects them. You must be a required reviewer of the environment.
- `d` in the runs pane starts a workflow that has a `workflow_dispatch` trigger, on a branch or tag, with a form for its
  inputs. The new run is selected when it appears.
- When the selected run has artifacts, a pane lists them with their size and when they expire. `enter` there downloads
  one and unzips it into a new folder named after it, in the current directory. It never overwrites: if the folder
  exists, it says so and downloads nothing. Downloading needs a token, even from a public repository.
- In a local clone, the repository is the one its git remotes point to: the one `gh repo set-default` chose, else
  `upstream`, `github` or `origin`.

| Keys                        | Action                                                                 |
|-----------------------------|------------------------------------------------------------------------|
| `tab`, `shift+tab`          | Next, previous pane                                                    |
| `1` `2` `3` `4`             | Go to the runs, the jobs, the log, the artifacts                       |
| `↑` `↓` (`k` `j`)           | Select a run or a job, scroll the log                                  |
| `enter`                     | Go to the jobs, then to the log; download the selected artifact        |
| `→` `←`                     | Show, hide a job's steps: selecting a step scrolls the log to it       |
| `v`                         | View the run's workflow file at the run's commit, or the log again     |
| `[` `]`                     | Previous, next step of the log, or job of the workflow file            |
| `e` `E`                     | Next, previous error of the log                                        |
| `/`                         | In the runs: filter them by workflow, branch, user, event or status    |
| `d`                         | In the runs: run a workflow by hand                                    |
| `/`, `n` `N`, `esc`         | In the log: search it, next, previous match, clear the search          |
| `t`, `w`                    | Show the time of each log line, wrap long lines                        |
| `a`                         | Approve or reject the deployments the run waits for                    |
| `r`                         | Choose the repository, when there are several; `/` there searches them |
| `<` `>`                     | Previous, next repository, when there are several                      |
| `z`                         | Zoom the pane in and out                                               |
| `R`                         | Refresh now                                                            |
| `?`                         | Show the keys                                                          |
| `q`                         | Quit                                                                   |

The mouse works too: click a pane to focus it, or a run, job or step to select it (a job's ▸ shows its steps), and
scroll with the wheel. To select text, hold Shift while dragging (Option in iTerm2 and Terminal.app).

```text
Usage:
  gh actions-manager runs [flags]

Flags:
      --actor string        Show the runs started by a user
  -b, --branch string       Show the runs of a branch
  -e, --event string        Show the runs triggered by an event, e.g. push
      --interval duration   Time between refreshes, 0 to turn them off (default 30s)
  -L, --limit int           Number of runs to show (default 50)
  -s, --status string       Show the runs with a status or conclusion, e.g. in_progress or failure
  -w, --workflow string     Show the runs of a workflow, by file name (ci.yml) or ID
```

#### Switch between repositories

In a folder of clones, `r` or a click on the repository's name lists the repositories, with the status of their newest
runs. `/` narrows the list as you type: to the repositories whose name or folder contains each of the words, in any
order. `enter` shows the one selected, `esc` goes back to the whole list.

![Choosing another repository from the list under the title, then searching for one](docs/repos.gif)

#### Filter the runs

`/` in the runs pane opens the filter. `tab` completes branches, users and events from the runs loaded so far.

![Filtering the runs by workflow, branch and status](docs/filter.gif)

#### Read the workflow file of a run

`v` shows the file as it was at the run's commit, at the definition of the selected job.

![The workflow file following the selected job](docs/workflow-file.gif)

#### Download artifacts

`4` goes to the artifacts of the run, and `enter` downloads and unzips one.

![Downloading an artifact](docs/artifacts.gif)

#### Run a workflow by hand

`d` in the runs pane asks for the workflow, the branch and the workflow's inputs, then selects the new run.

![Filling in the inputs of a workflow and starting it](docs/dispatch.gif)

#### Approve deployments

`a` approves or rejects the deployments a run waits for, with an optional comment.

![Approving a deployment to production](docs/approve.gif)

### `update-actions`

Lists actions that have updates available. Pass `--update` (`-u`) to apply the changes: local workflow files are
rewritten in place, and remote repositories get one commit per updated workflow.

Use `--check` in CI to exit with status 1 when an update is available. This mode only reports changes.

```shell
# Check for updates in the current repository
gh actions-manager update-actions

# Fail a CI job if updates are available
gh actions-manager update-actions --check

# Apply updates to local workflow files
gh actions-manager update-actions --update

# Check and update a remote repository
gh actions-manager --repo OWNER/REPO update-actions --update

# Use a custom commit message when updating a remote repository
gh actions-manager --repo OWNER/REPO update-actions --update --commit-msg "chore: update actions"
```

![Updating actions: a pinned one gets the new commit, and its version in the comment](docs/update-actions.gif)

```text
Usage:
  gh actions-manager update-actions [flags]

Flags:
      --check[=true|false]    Exit with status 1 if any updates are available, without writing changes
      --commit-msg string     Commit message, only used for remote repos (default "chore(ci):update actions")
  -h, --help[=true|false]     help for update-actions
  -u, --update[=true|false]   Update actions in workflows (remote repos: commit the changes, local repos: rewrite the files)
```

### `list-workflows`

Lists all workflow files found in a repository.

```shell
gh actions-manager list-workflows
gh actions-manager --repo OWNER/REPO list-workflows
```

```text
.github/workflows/publish.yml - Publish
.github/workflows/test.yml - Test
```

### `list-actions`

Lists every action and reusable workflow referenced in a workflow file, given by its path or its file name in `.github/workflows`.

```shell
gh actions-manager list-actions test.yml
gh actions-manager --repo OWNER/REPO list-actions .github/workflows/test.yml
```

```text
actions/checkout@v3
actions/setup-python@v4
release-drafter/release-drafter@v5
```

## Global options

Global options can go before or after the command name, for example
`gh actions-manager --repo OWNER/REPO -m update-actions`.

```text
Usage:
  gh actions-manager [flags]
  gh actions-manager [command]

Available Commands:
  help           Help about any command
  list-actions   List actions in a workflow
  list-workflows List workflows in repository
  runs           Browse workflow runs, their jobs and logs
  update-actions Show actions that have updates in repository workflows, and optionally update them

Flags:
      --actor string          Show the runs started by a user
  -b, --branch string         Show the runs of a branch
  -e, --event string          Show the runs triggered by an event, e.g. push
      --github-token string   GitHub token to use. Defaults to GH_TOKEN or GITHUB_TOKEN, then to "gh auth token"
  -h, --help                  help for gh actions-manager
      --interval duration     Time between refreshes, 0 to turn them off (default 30s)
  -L, --limit int             Number of runs to show (default 50)
  -m, --major-only            Update major versions only, e.g., v1.2.3 will not be upgraded to v1.2.4 but to v2
      --repo string           Repository to analyze, a local directory or OWNER/REPO (default ".")
  -s, --status string         Show the runs with a status or conclusion, e.g. in_progress or failure
  -v, --verbose count         Increase verbosity: -v shows progress, -vv debug details
      --version               version for gh actions-manager
  -w, --workflow string       Show the runs of a workflow, by file name (ci.yml) or ID
```

## Development

Requires Go (see `go.mod` for the version).

```shell
# Run the tests
go test ./...

# Build, then run your build as `gh actions-manager`
go build -o gh-actions-manager .
gh extension install .
```

Publishing a GitHub release builds the binaries for all platforms and attaches them to it
(`.github/workflows/gh-extension.yml`).
