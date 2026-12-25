package runs

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// The view uses the terminal's 16 colors, so that it follows its light or dark theme.
var (
	styleBold    = lipgloss.NewStyle().Bold(true)
	styleFaint   = lipgloss.NewStyle().Faint(true)
	styleRed     = lipgloss.NewStyle().Foreground(lipgloss.Red)
	styleGreen   = lipgloss.NewStyle().Foreground(lipgloss.Green)
	styleYellow  = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	styleBlue    = lipgloss.NewStyle().Foreground(lipgloss.Blue)
	styleCyan    = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	styleGray    = lipgloss.NewStyle().Foreground(lipgloss.BrightBlack)
	styleAccent  = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	styleFocused = lipgloss.NewStyle().Foreground(lipgloss.Cyan).Bold(true)
)

// highlightOn and highlightOff mark a search match in a log line: reverse video, which works with any colors.
const (
	highlightOn  = "\x1b[7m"
	highlightOff = "\x1b[27m"
)

// statusIcon is the icon of a run, job or step.
func statusIcon(status, conclusion string) string {
	switch status {
	case "completed":
		switch {
		case conclusion == "success":
			return styleGreen.Render("✓")
		case failed(conclusion):
			return styleRed.Render("✗")
		case conclusion == "cancelled":
			return styleFaint.Render("⊘")
		case conclusion == "skipped":
			return styleFaint.Render("-")
		case conclusion == "action_required":
			return styleYellow.Render("!")
		default: // neutral, stale
			return styleFaint.Render("○")
		}
	case "in_progress":
		return styleYellow.Render("●")
	default: // queued, waiting, pending, requested
		return styleYellow.Render("○")
	}
}

// statusText describes a status that isn't plain success, "" for success.
func statusText(status, conclusion string) string {
	if status != "completed" {
		return strings.ReplaceAll(status, "_", " ")
	}
	switch conclusion {
	case "success":
		return ""
	case "failure":
		return "failed"
	default:
		return strings.ReplaceAll(conclusion, "_", " ")
	}
}

// formatDuration formats a duration as 45s, 2m 5s or 1h 3m.
func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// elapsed is how long something that started at start took, or has been running for: "" if it hasn't started.
func elapsed(start, end, now time.Time) string {
	if start.IsZero() {
		return ""
	}
	if end.IsZero() || end.Before(start) {
		end = now
	}
	return formatDuration(end.Sub(start))
}

// timeAgo formats t relative to now: 5m ago, 3h ago, or the date after a week.
func timeAgo(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	case t.Year() == now.Year():
		return t.Format("Jan 2")
	default:
		return t.Format("Jan 2, 2006")
	}
}

// rect is the size of a pane, borders included. A zero size hides the pane.
type rect struct{ w, h int }

type layout struct {
	runs, jobs, artifacts, log rect
	side                       bool // the log is beside the runs and jobs, not under them
}

const (
	sideBySideMinWidth = 110
	minPaneHeight      = 3
	maxArtifactRows    = 6
	// spareHeight is the height a pane keeps when it gives room to the artifacts: 3 rows and its border.
	spareHeight = 5
)

// layout splits the window between the panes: the runs over the jobs, with the log beside them on a wide window
// and under them on a narrow one. A zoomed pane, or the focused one on a window too short for three, takes it all.
func (v *runsView) layout() layout {
	if v.onePane() {
		full := rect{v.width, v.bodyHeight()}
		var l layout
		switch v.focus {
		case paneRuns:
			l.runs = full
		case paneJobs:
			l.jobs = full
		case paneArtifacts:
			l.artifacts = full
		default:
			l.log = full
		}
		return l
	}
	return v.split()
}

func (v *runsView) bodyHeight() int { return max(0, v.height-2) } // without the header and footer lines

// onePane reports whether only the focused pane shows.
func (v *runsView) onePane() bool { return v.zoomed || v.bodyHeight() < 3*minPaneHeight }

// split is the layout when every pane shows. The artifacts, if the run has any, take what their rows need under the
// jobs: from the jobs, or from the log when it is under them.
func (v *runsView) split() layout {
	bodyH := v.bodyHeight()
	artifactsH := func(giver int) int {
		n := len(v.shownArtifacts())
		h := min(n, maxArtifactRows) + 2
		if h = min(h, giver-spareHeight); n == 0 || h < minPaneHeight {
			return 0
		}
		return h
	}
	if v.width >= sideBySideMinWidth {
		left := min(max(v.width*2/5, 44), 72)
		runsH := bodyH * 11 / 20
		h := artifactsH(bodyH - runsH)
		return layout{
			runs:      rect{left, runsH},
			jobs:      rect{left, bodyH - runsH - h},
			artifacts: rect{left, h},
			log:       rect{v.width - left, bodyH},
			side:      true,
		}
	}
	runsH := max(minPaneHeight, bodyH*3/10)
	jobsH := max(minPaneHeight, bodyH/4)
	logH := bodyH - runsH - jobsH
	h := artifactsH(logH)
	return layout{
		runs:      rect{v.width, runsH},
		jobs:      rect{v.width, jobsH},
		artifacts: rect{v.width, h},
		log:       rect{v.width, logH - h},
	}
}

// innerHeight returns the number of lines inside a pane's borders.
func (v *runsView) innerHeight(p pane) int {
	_, h := v.innerSize(p)
	return h
}

// innerSize returns the number of cells inside a pane's borders, across and down.
func (v *runsView) innerSize(p pane) (w, h int) {
	l := v.layout()
	r := [...]rect{l.runs, l.jobs, l.log, l.artifacts}[p]
	return max(0, r.w-2), max(0, r.h-2)
}

// paneAt returns the pane drawn at a cell of the screen, and where the cell is inside the pane's border: (0, 0) is
// its first content cell, -1 or the inner size its border. ok is false off every pane, on the header and the footer.
func (v *runsView) paneAt(x, y int) (p pane, col, row int, ok bool) {
	l := v.layout()
	type placed struct {
		p    pane
		r    rect
		x, y int // the top-left corner
	}
	// The body starts under the header line.
	panes := []placed{{paneRuns, l.runs, 0, 1}, {paneJobs, l.jobs, 0, 1 + l.runs.h}, {paneLog, l.log, l.runs.w, 1},
		{paneArtifacts, l.artifacts, 0, 1 + l.runs.h + l.jobs.h}}
	if !l.side {
		panes[2] = placed{paneLog, l.log, 0, 1 + l.runs.h + l.jobs.h + l.artifacts.h}
	}
	for _, pl := range panes {
		if x >= pl.x && x < pl.x+pl.r.w && y >= pl.y && y < pl.y+pl.r.h {
			return pl.p, x - pl.x - 1, y - pl.y - 1, true
		}
	}
	return 0, 0, 0, false
}

func (v *runsView) View() tea.View {
	view := tea.NewView(v.render())
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion // text is selected with shift+drag, or option+drag on macOS
	view.WindowTitle = "Actions · " + v.repo
	return view
}

func (v *runsView) render() string {
	if v.width <= 0 || v.height <= 0 {
		return "Loading…"
	}
	header, footer := v.renderHeader(), v.renderFooter()
	if v.height < 3 {
		return header
	}
	var body string
	if v.help {
		body = box("Keys", v.visibleHelp(), v.width, v.height-2, true)
	} else {
		l := v.layout()
		var runs, jobs, artifacts, log string
		if l.runs.h > 0 {
			runs = box(v.runsTitle(), v.runLines(l.runs), l.runs.w, l.runs.h, v.focus == paneRuns)
		}
		if l.jobs.h > 0 {
			jobs = box(v.jobsTitle(), v.jobLines(l.jobs), l.jobs.w, l.jobs.h, v.focus == paneJobs)
		}
		if l.artifacts.h > 0 {
			title := fmt.Sprintf("[4] Artifacts · %d", len(v.shownArtifacts()))
			artifacts = box(title, v.artifactLines(l.artifacts), l.artifacts.w, l.artifacts.h, v.focus == paneArtifacts)
		}
		if l.log.h > 0 {
			log = box(v.logTitle(), strings.Split(v.text().viewport.View(), "\n"), l.log.w, l.log.h, v.focus == paneLog)
		}
		if l.side {
			left := lipgloss.JoinVertical(lipgloss.Left, nonEmpty([]string{runs, jobs, artifacts})...)
			body = lipgloss.JoinHorizontal(lipgloss.Top, left, log)
		} else {
			body = lipgloss.JoinVertical(lipgloss.Left, nonEmpty([]string{runs, jobs, artifacts, log})...)
		}
		if v.window != nil {
			body = drawWindow(v.window, body, v.width, v.height-2)
		}
	}
	return header + "\n" + body + "\n" + footer
}

// repoTitle is the repository at the start of the header, with an arrow if there are others to choose from.
func (v *runsView) repoTitle() string {
	if v.oneOfSeveral {
		return " " + v.repo + " ▾"
	}
	return " " + v.repo
}

func (v *runsView) renderHeader() string {
	left := styleBold.Render(v.repoTitle())
	var filters []string
	for _, f := range []struct{ name, value string }{
		{"workflow", v.workflowName(v.filter.Workflow)}, {"branch", v.filter.Branch}, {"event", v.filter.Event},
		{"status", v.filter.Status}, {"user", v.filter.Actor},
	} {
		if f.value != "" {
			filters = append(filters, f.name+":"+f.value)
		}
	}
	if len(filters) > 0 {
		left += styleFaint.Render(" · " + strings.Join(filters, " "))
	}
	var right string
	switch {
	case v.runsErr != nil:
		right = styleRed.Render("Can't load the runs: " + firstLine(v.runsErrorText()))
	case v.runsLoading:
		right = styleFaint.Render("loading…")
	case !v.refreshedAt.IsZero():
		right = styleFaint.Render("updated " + v.refreshedAt.In(v.loc).Format("15:04:05"))
	}
	right += " "
	gap := v.width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		return fit(left+" "+right, v.width)
	}
	return left + strings.Repeat(" ", gap) + right
}

func (v *runsView) renderFooter() string {
	if v.searching {
		return fit(v.search.View(), v.width)
	}
	if v.approval != nil {
		return v.renderApproval()
	}
	if v.quitQuestionShows() {
		return fit(" "+v.quitQuestion(), v.width)
	}
	if v.status != "" {
		return fit(" "+v.status, v.width)
	}
	if v.window != nil {
		return fit("", v.width) // the window has its own hints
	}
	return fit(styleFaint.Render(" "+strings.Join(v.hints(), " · ")), v.width)
}

// hints are the keys the footer lists: those of the focused pane, then those of every pane. The ones that don't fit
// the window are left out, the last first, but never the way to the full list and out.
func (v *runsView) hints() []string {
	last := []string{"? keys", "q quit"}
	panes := "tab 1-3 pane"
	if v.artifactsFit() {
		panes = "tab 1-4 pane"
	}
	var hints []string
	switch {
	case v.help:
		hints = []string{"↑↓ scroll", "? close", "shift+drag selects text (option+drag on macOS)"}
		last = []string{"q quit"}
	case v.focus == paneRuns:
		hints = []string{"↑↓ select", "enter jobs", "/ filter", "d run workflow", panes, "v file", "y copy URL",
			"R refresh", "z zoom"}
	case v.focus == paneJobs:
		hints = []string{"↑↓ select", "→ steps", "enter log", panes, "v file", "y copy URL", "R refresh",
			"z zoom"}
	case v.focus == paneArtifacts:
		hints = []string{"↑↓ select", "enter download", panes, "v file", "y copy URL", "R refresh", "z zoom"}
	case v.fileShown:
		hints = []string{"↑↓ scroll", "[ ] job", "/ search", "v log", panes, "y copy URL", "w wrap", "z zoom"}
	default:
		hints = []string{"↑↓ scroll", "[ ] step", "e E error", "/ search", panes, "v file", "y copy URL", "t time",
			"w wrap", "z zoom"}
	}
	if run, ok := v.selectedRun(); ok && run.Status == "waiting" && !v.help && v.focus != paneLog {
		hints = slices.Insert(hints, 2, "a approve")
	}
	if v.oneOfSeveral && !v.help {
		hints = slices.Insert(hints, 3, "r repo")
	}
	for len(hints) > 0 && 1+ansi.StringWidth(strings.Join(append(slices.Clone(hints), last...), " · ")) > v.width {
		hints = hints[:len(hints)-1]
	}
	return append(hints, last...)
}

// box draws a pane: lines inside a rounded border, with title on its top edge. It is exactly w×h cells.
func box(title string, lines []string, w, h int, focused bool) string {
	if w < 4 || h < 2 {
		return strings.Repeat(strings.Repeat(" ", max(w, 0))+"\n", max(h-1, 0)) + strings.Repeat(" ", max(w, 0))
	}
	border, titleStyle := styleFaint, styleBold
	if focused {
		border, titleStyle = styleAccent, styleFocused
	}
	inner := w - 2
	title = ansi.Truncate(" "+title+" ", inner-1, "… ")
	var b strings.Builder
	b.WriteString(border.Render("╭─") + titleStyle.Render(title) +
		border.Render(strings.Repeat("─", max(0, inner-1-ansi.StringWidth(title)))+"╮") + "\n")
	side := border.Render("│")
	for i := range h - 2 {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		b.WriteString(side + fit(line, inner) + side + "\n")
	}
	b.WriteString(border.Render("╰" + strings.Repeat("─", inner) + "╯"))
	return b.String()
}

// fit truncates or pads a line to exactly width cells, and resets its colors at the end.
func fit(line string, width int) string {
	line = ansi.Truncate(line, width, "…")
	if strings.ContainsRune(line, '\x1b') {
		line += "\x1b[0m"
	}
	return line + strings.Repeat(" ", max(0, width-ansi.StringWidth(line)))
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func (v *runsView) runsTitle() string {
	if !v.runsLoaded {
		return "[1] Runs"
	}
	return fmt.Sprintf("[1] Runs · %d", len(v.runs))
}

func (v *runsView) runLines(r rect) []string {
	switch {
	case !v.runsLoaded && v.runsErr != nil:
		var lines []string
		for _, line := range strings.Split(ansi.Wrap(v.runsErrorText(), max(1, r.w-4), ""), "\n") {
			lines = append(lines, styleRed.Render(" "+line))
		}
		return lines
	case !v.runsLoaded:
		return []string{styleFaint.Render(" Loading the runs…")}
	case len(v.runs) == 0 && v.filter != (github.RunFilter{}):
		return []string{styleFaint.Render(" No runs match this filter · / to change it")}
	case len(v.runs) == 0:
		return []string{styleFaint.Render(" No runs")}
	}
	now := v.now()
	var lines []string
	for i := v.runList.offset; i < len(v.runs) && len(lines)+2 <= r.h-2; i++ {
		run := v.runs[i]
		marker := " "
		title := firstLine(run.DisplayTitle)
		if title == "" {
			title = run.Name
		}
		if i == v.runList.index {
			marker = v.marker(paneRuns)
			title = styleBold.Render(title)
		}
		number := fmt.Sprintf("#%d", run.RunNumber)
		if run.RunAttempt > 1 {
			number += fmt.Sprintf(" (attempt %d)", run.RunAttempt)
		}
		started := run.RunStartedAt
		if started.IsZero() {
			started = run.CreatedAt
		}
		name := run.Name + " " + number
		if run.Name == firstLine(run.DisplayTitle) { // runs that aren't triggered by a commit, e.g. Dependabot's
			name = number
		}
		details := []string{name}
		if run.Status == "waiting" { // first, as the end of the line is often cut
			details = append(details, "waiting", v.waitingFor(run))
		}
		details = append(details, run.HeadBranch, run.Event)
		if run.Actor.Login != "" {
			details = append(details, run.Actor.Login)
		}
		details = append(details, timeAgo(started, now))
		if run.Status == "completed" {
			details = append(details, elapsed(started, run.UpdatedAt, now))
		} else if run.Status != "waiting" {
			details = append(details, statusText(run.Status, run.Conclusion))
		}
		lines = append(lines,
			marker+statusIcon(run.Status, run.Conclusion)+" "+title,
			marker+"  "+styleFaint.Render(strings.Join(nonEmpty(details), " · ")))
	}
	return lines
}

func nonEmpty(values []string) []string {
	var out []string
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// marker marks the selected row of a pane: bright when the pane has the focus.
func (v *runsView) marker(p pane) string {
	if v.focus == p {
		return styleAccent.Render("▌")
	}
	return styleFaint.Render("▌")
}

func (v *runsView) jobsTitle() string {
	run, ok := v.selectedRun()
	if !ok {
		return "[2] Jobs"
	}
	title := "[2] Jobs · " + runName(run)
	if names := v.waitingFor(run); names != "" {
		title += " · waiting for " + names
	}
	if v.jobsLoading && v.jobsLoaded {
		title += " · refreshing…"
	}
	return title
}

func (v *runsView) jobLines(r rect) []string {
	switch {
	case v.jobsRunID == 0:
		return nil
	case v.jobsErr != nil && !v.jobsLoaded:
		return []string{styleRed.Render(" Can't load the jobs: " + firstLine(v.jobsErr.Error()))}
	case !v.jobsLoaded:
		return []string{styleFaint.Render(" Loading the jobs…")}
	case len(v.rows) == 0:
		return []string{styleFaint.Render(" No jobs")}
	}
	now := v.now()
	width := r.w - 2
	var lines []string
	for i := v.jobList.offset; i < len(v.rows) && len(lines) < r.h-2; i++ {
		row := v.rows[i]
		marker := " "
		label := row.label
		if i == v.jobList.index {
			marker = v.marker(paneJobs)
			label = styleBold.Render(label)
		}
		var duration, toggle string
		switch {
		case row.step != nil:
			duration = elapsed(row.step.StartedAt, row.step.CompletedAt, now)
			label = styleFaint.Render(strconv.Itoa(row.step.Number)+" ") + label
		case row.job >= 0:
			j := v.jobs[row.job]
			duration = elapsed(j.StartedAt, j.CompletedAt, now)
			toggle = "▸ "
			if v.expanded[j.ID] {
				toggle = "▾ "
			}
			if len(j.Steps) == 0 {
				toggle = "  "
			}
		default:
			label = styleFaint.Render(label)
		}
		if row.status == "completed" && row.conclusion == "skipped" {
			duration = "skipped"
		}
		left := marker + strings.Repeat("  ", row.depth) + styleFaint.Render(toggle) +
			statusIcon(row.status, row.conclusion) + " " + label
		right := styleFaint.Render(duration)
		if gap := width - ansi.StringWidth(left) - ansi.StringWidth(right) - 1; duration != "" && gap > 0 {
			left += strings.Repeat(" ", gap) + right
		}
		lines = append(lines, left)
	}
	return lines
}

func (v *runsView) logTitle() string {
	var title string
	switch {
	case v.fileShown:
		title = v.fileTitle()
	case v.logJob.ID == 0:
		return "[3] Log"
	default:
		title = "[3] Log · " + v.logJob.Name
		if v.timestamps {
			title += " · times"
		}
	}
	p := v.text()
	if p.viewport.SoftWrap {
		title += " · wrapped"
	}
	if p.query != "" {
		title += fmt.Sprintf(" · /%s (%d)", p.query, len(p.matches))
	}
	return title
}

// buildRows lays the jobs out as a tree: a job named "a / b" is job b in group a, as reusable workflows and
// matrices name them. Groups keep the order of their first job, and an expanded job lists its steps.
func (v *runsView) buildRows() {
	type node struct {
		name     string
		job      int // -1 for a group
		children []*node
		groups   map[string]*node
	}
	root := &node{job: -1, groups: map[string]*node{}}
	for i, j := range v.jobs {
		parts := strings.Split(j.Name, " / ")
		parent := root
		for _, name := range parts[:len(parts)-1] {
			group := parent.groups[name]
			if group == nil {
				group = &node{name: name, job: -1, groups: map[string]*node{}}
				parent.groups[name] = group
				parent.children = append(parent.children, group)
			}
			parent = group
		}
		parent.children = append(parent.children, &node{name: parts[len(parts)-1], job: i})
	}
	v.rows = v.rows[:0]
	var walk func(n *node, depth int) (statuses []github.Job)
	walk = func(n *node, depth int) []github.Job {
		var jobs []github.Job
		for _, c := range n.children {
			if c.job >= 0 {
				j := v.jobs[c.job]
				jobs = append(jobs, j)
				v.rows = append(v.rows, jobRow{depth: depth, label: c.name, job: c.job,
					status: j.Status, conclusion: j.Conclusion})
				if v.expanded[j.ID] {
					for k := range j.Steps {
						s := &j.Steps[k]
						v.rows = append(v.rows, jobRow{depth: depth + 2, label: s.Name, job: c.job, step: s,
							status: s.Status, conclusion: s.Conclusion})
					}
				}
				continue
			}
			at := len(v.rows)
			v.rows = append(v.rows, jobRow{depth: depth, label: c.name, job: -1})
			sub := walk(c, depth+1)
			v.rows[at].status, v.rows[at].conclusion = summarize(sub)
			jobs = append(jobs, sub...)
		}
		return jobs
	}
	walk(root, 0)
	v.clampJobs()
}

// summarize sums the statuses of jobs up: running while one is, failed if one failed, and so on.
func summarize(jobs []github.Job) (status, conclusion string) {
	running, waiting := false, false
	counts := map[string]int{}
	for _, j := range jobs {
		switch j.Status {
		case "completed":
			counts[j.Conclusion]++
		case "in_progress":
			running = true
		default:
			waiting = true
		}
	}
	switch {
	case running:
		return "in_progress", ""
	case waiting:
		return "queued", ""
	}
	for _, c := range []string{"failure", "timed_out", "startup_failure", "cancelled", "action_required", "success"} {
		if counts[c] > 0 {
			return "completed", c
		}
	}
	if counts["skipped"] > 0 {
		return "completed", "skipped"
	}
	return "completed", "neutral"
}

// renderLog fills the log pane for the selected job: its log split into steps, or what is known while there is
// none. With keepOffset, the pane stays where it was scrolled to.
func (v *runsView) renderLog(keepOffset bool) {
	v.lines, v.stepLines, v.errorLines, v.matches = nil, map[int]int{}, nil, nil
	j := v.logJob
	add := func(line string) { v.lines = append(v.lines, line) }
	switch {
	case j.ID == 0:
		if v.jobsLoaded && len(v.jobs) > 0 {
			add(styleFaint.Render("Select a job to see its log."))
		}
	case v.log != nil:
		var failedTitles []int
		for _, s := range v.log.steps {
			v.stepLines[s.step.Number] = len(v.lines)
			if failed(s.step.Conclusion) {
				failedTitles = append(failedTitles, len(v.lines))
			}
			add(stepTitle(s.step, v.now()))
			if s.step.Conclusion == "skipped" {
				continue
			}
			for _, l := range s.lines {
				line, isError, ok := renderLogLine(l, v.timestamps, v.loc)
				if !ok {
					continue
				}
				if isError {
					v.errorLines = append(v.errorLines, len(v.lines))
				}
				add(v.highlight(line))
			}
			if s.truncated {
				add(styleYellow.Render(fmt.Sprintf("This step's log is too long to show in full, see %s#step:%d:1",
					j.HTMLURL, s.step.Number)))
			}
		}
		if len(v.errorLines) == 0 {
			v.errorLines = failedTitles
		}
	default:
		for _, s := range j.Steps {
			v.stepLines[s.Number] = len(v.lines)
			add(stepTitle(s, v.now()))
		}
		if len(j.Steps) > 0 {
			add("")
		}
		switch {
		case v.logLoading, v.jobsLoading && j.Status == "completed" && v.logErr == nil:
			add(styleFaint.Render("Loading the log…"))
		case v.logErr != nil:
			add(styleRed.Render(logErrorText(v.logErr)))
		case j.Status != "completed":
			add(styleFaint.Render("GitHub provides the log of a job once it has completed. " +
				"This view refreshes by itself."))
		}
	}
	v.setLines(keepOffset)
}

// stepTitle is the title line of a step in the log.
func stepTitle(s github.Step, now time.Time) string {
	style := styleBold
	switch {
	case failed(s.Conclusion):
		style = styleBold.Foreground(lipgloss.Red)
	case s.Conclusion == "success":
		style = styleBold.Foreground(lipgloss.Green)
	case s.Status == "in_progress":
		style = styleBold.Foreground(lipgloss.Yellow)
	case s.Conclusion == "skipped" || s.Conclusion == "cancelled" || s.Status != "completed":
		style = styleBold.Faint(true)
	}
	var details []string
	if text := statusText(s.Status, s.Conclusion); text != "" {
		details = append(details, text)
	}
	if s.Conclusion != "skipped" {
		if d := elapsed(s.StartedAt, s.CompletedAt, now); d != "" {
			details = append(details, d)
		}
	}
	title := style.Render(fmt.Sprintf("── %d. %s", s.Number, s.Name))
	if len(details) > 0 {
		title += styleFaint.Render(" · " + strings.Join(details, " · "))
	}
	return title
}

// renderLogLine renders a log line as GitHub's log page does: its commands (##[error], ##[group]...) become
// colors, and their markers are dropped. ok is false for a line that isn't shown (##[endgroup]).
func renderLogLine(l logLine, timestamps bool, loc *time.Location) (line string, isError, ok bool) {
	text := l.text
	marker, rest, _ := strings.Cut(text, "]")
	switch marker {
	case "##[error":
		text, isError = styleRed.Render("Error: "+rest), true
	case "##[warning":
		text = styleYellow.Render("Warning: " + rest)
	case "##[notice":
		text = styleCyan.Render("Notice: " + rest)
	case "##[command", "[command":
		text = styleBlue.Render(rest)
	case "##[debug":
		text = styleGray.Render(rest)
	case "##[group":
		text = styleBold.Render("▾ " + rest)
	case "##[endgroup":
		return "", false, false
	}
	if timestamps && !l.time.IsZero() {
		text = styleGray.Render(l.time.In(loc).Format("15:04:05")) + " " + text
	}
	return text, isError, true
}

// highlight marks the occurrences of query in line, ignoring case, and reports whether there are any. The
// line's own escape sequences, colors only, are left alone and never matched.
func highlight(line, query string) (string, bool) {
	// The visible text of the line, and where each of its bytes is in line.
	var plain strings.Builder
	var at []int
	for i := 0; i < len(line); {
		if line[i] == 0x1b {
			n, _ := escapeSequenceLen(line[i:])
			i += n
			continue
		}
		plain.WriteByte(line[i])
		at = append(at, i)
		i++
	}
	text, q := plain.String(), query
	if lower := strings.ToLower(text); len(lower) == len(text) {
		text, q = lower, strings.ToLower(query)
	}
	var b strings.Builder
	last, found := 0, false
	for start := 0; ; {
		i := strings.Index(text[start:], q)
		if i < 0 || q == "" {
			break
		}
		from, to := at[start+i], at[start+i+len(q)-1]+1
		b.WriteString(line[last:from] + highlightOn + line[from:to] + highlightOff)
		last, start, found = to, start+i+len(q), true
	}
	if !found {
		return line, false
	}
	return b.String() + line[last:], true
}

// logCache keeps the logs of the last completed jobs viewed: those don't change.
type logCache struct {
	size  int
	order []int64
	logs  map[int64]*jobLog
}

func newLogCache(size int) *logCache {
	return &logCache{size: size, logs: map[int64]*jobLog{}}
}

func (c *logCache) get(jobID int64) (*jobLog, bool) {
	log, ok := c.logs[jobID]
	return log, ok
}

func (c *logCache) put(jobID int64, log *jobLog) {
	if _, ok := c.logs[jobID]; !ok {
		c.order = append(c.order, jobID)
	}
	c.logs[jobID] = log
	for len(c.order) > c.size {
		delete(c.logs, c.order[0])
		c.order = c.order[1:]
	}
}
