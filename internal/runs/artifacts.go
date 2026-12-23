package runs

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// artifactsSnapshot is what a run's artifacts were when last asked.
type artifactsSnapshot struct {
	list    []github.Artifact
	loaded  bool
	loading bool
	err     error // of the last request
}

type artifactsMsg struct {
	runID     int64
	artifacts []github.Artifact
	err       error
}

func (v *runsView) loadArtifacts(run github.WorkflowRun) tea.Cmd {
	s := v.artifacts[run.ID]
	s.loading = true
	v.artifacts[run.ID] = s
	api, repo := v.api, v.repo
	return func() tea.Msg {
		artifacts, err := api.ListArtifacts(repo, run.ID)
		return artifactsMsg{runID: run.ID, artifacts: artifacts, err: err}
	}
}

// loadMissingArtifacts loads the artifacts of a run whose jobs don't need loading, if they failed to load with them.
func (v *runsView) loadMissingArtifacts(run github.WorkflowRun) tea.Cmd {
	if s := v.artifacts[run.ID]; s.loaded || s.loading {
		return nil
	}
	return v.loadArtifacts(run)
}

func (v *runsView) artifactsLoaded(msg artifactsMsg) {
	s := v.artifacts[msg.runID]
	s.loading, s.err = false, msg.err
	if msg.err != nil { // keep what is known, and try again at the next refresh
		v.artifacts[msg.runID] = s
		return
	}
	shown := msg.runID == v.jobsRunID
	var selected github.Artifact
	if shown && v.artifactList.index < len(s.list) {
		selected = s.list[v.artifactList.index]
	}
	s.list, s.loaded = msg.artifacts, true
	v.artifacts[msg.runID] = s
	if shown {
		same := func(a github.Artifact) bool { return a.ID == selected.ID }
		v.artifactList.index = max(0, slices.IndexFunc(s.list, same))
		v.resize()
	}
}

// shownArtifacts returns the artifacts of the selected run, as far as they are known.
func (v *runsView) shownArtifacts() []github.Artifact { return v.artifacts[v.jobsRunID].list }

// artifactsFit reports whether the artifacts pane shows, or would if it had the focus.
func (v *runsView) artifactsFit() bool {
	return len(v.shownArtifacts()) > 0 && (v.onePane() || v.split().artifacts.h > 0)
}

// focusArtifacts focuses the artifacts pane, or says why it isn't there.
func (v *runsView) focusArtifacts() {
	run, ok := v.selectedRun()
	s := v.artifacts[run.ID]
	switch {
	case v.artifactsFit():
		v.setFocus(paneArtifacts)
	case !ok:
	case len(s.list) > 0:
		v.status = "No room for the artifacts of " + runName(run) + ": zoom (z), or enlarge the window"
	case s.loaded:
		v.status = runName(run) + " has no artifacts"
	case s.err != nil && !s.loading:
		v.status = "Can't load the artifacts of " + runName(run) + ": " + github.ErrorMessage(s.err)
	default:
		v.status = "Loading the artifacts of " + runName(run) + "…"
	}
}

func (v *runsView) handleArtifactsKey(key string) tea.Cmd {
	switch key {
	case "up", "k":
		v.artifactList.index--
	case "down", "j":
		v.artifactList.index++
	case "home", "g":
		v.artifactList.index = 0
	case "end", "G":
		v.artifactList.index = len(v.shownArtifacts()) - 1
	case "enter":
		return v.startDownload()
	}
	v.clampArtifacts()
	return nil
}

func (v *runsView) clickArtifact(row int) {
	if i := v.artifactList.offset + row; i < len(v.shownArtifacts()) {
		v.artifactList.index = i
		v.clampArtifacts()
	}
}

func (v *runsView) clampArtifacts() {
	n := len(v.shownArtifacts())
	v.artifactList.index = min(max(v.artifactList.index, 0), max(n-1, 0))
	visible := max(1, v.innerHeight(paneArtifacts))
	v.artifactList.offset = clampOffset(v.artifactList.offset, v.artifactList.index, visible, n)
}

func (v *runsView) artifactLines(r rect) []string {
	artifacts, now, width := v.shownArtifacts(), v.now(), r.w-2
	var lines []string
	for i := v.artifactList.offset; i < len(artifacts) && len(lines) < r.h-2; i++ {
		a := artifacts[i]
		state := expiry(a, now)
		if d := v.downloads.active[a.ID]; d != nil {
			state = fmt.Sprintf("downloading %d%%", d.percent())
		}
		right := strings.Join(nonEmpty([]string{formatSize(a.Size), state}), " · ")
		name := ansi.Truncate(sanitizeLogText(a.Name), max(8, width-ansi.StringWidth(right)-4), "…")
		marker := " "
		if i == v.artifactList.index {
			marker, name = v.marker(paneArtifacts), styleBold.Render(name)
		}
		left := marker + " " + name
		gap := max(1, width-ansi.StringWidth(left)-ansi.StringWidth(right)-1)
		lines = append(lines, left+strings.Repeat(" ", gap)+styleFaint.Render(right))
	}
	return lines
}

// formatSize formats a size as 999 B, 12.3 MB.
func formatSize(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d B", n)
	}
	size := float64(n)
	for _, unit := range []string{"KB", "MB", "GB"} {
		size /= 1000
		if size < 999.95 {
			return fmt.Sprintf("%.1f %s", size, unit)
		}
	}
	return fmt.Sprintf("%.1f TB", size/1000)
}

func isExpired(a github.Artifact, now time.Time) bool {
	return a.Expired || (!a.ExpiresAt.IsZero() && !a.ExpiresAt.After(now))
}

// expiry says when an artifact expires, or that it has; "" if GitHub doesn't say.
func expiry(a github.Artifact, now time.Time) string {
	left := a.ExpiresAt.Sub(now)
	switch {
	case isExpired(a, now):
		return "expired"
	case a.ExpiresAt.IsZero():
		return ""
	case left >= 24*time.Hour:
		return fmt.Sprintf("expires in %dd", int(left.Hours()/24))
	case left >= time.Hour:
		return fmt.Sprintf("expires in %dh", int(left.Hours()))
	default:
		return fmt.Sprintf("expires in %dm", int(left.Minutes()))
	}
}
