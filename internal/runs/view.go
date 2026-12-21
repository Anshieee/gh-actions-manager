package runs

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// pane is one of the three panes of the runs view.
type pane int

const (
	paneRuns pane = iota
	paneJobs
	paneLog
)

// runsView is the interactive view of a repository's workflow runs: the runs, the jobs of the selected run, and the
// log of the selected job. It refreshes every interval.
//
// Requests run in tea.Cmds, off the update loop. Each response says what it was for (a run, a job), and one that
// arrives after the selection moved on is cached but not shown.
type runsView struct {
	api      github.API
	repo     string
	filter   github.RunFilter
	limit    int
	interval time.Duration // between refreshes, 0 for none
	// debounce delays loading what a new selection needs, so that moving through a list doesn't send a request
	// for every row passed. 0 loads at once.
	debounce time.Duration
	openURL  func(url string) error
	now      func() time.Time
	loc      *time.Location // for the log's timestamps

	width, height int
	focus         pane
	zoomed        bool
	help          bool
	status        string // a message for the user, shown in the footer until the next key

	runs        []github.WorkflowRun
	runsLoaded  bool
	runsLoading bool
	runsErr     error
	refreshedAt time.Time
	runList     listCursor

	// The jobs of the selected run.
	jobsRunID   int64
	jobs        []github.Job
	jobsLoaded  bool
	jobsLoading bool
	jobsErr     error
	jobsUpdated time.Time // the run's UpdatedAt when jobs were loaded
	jobsCache   map[int64]jobsSnapshot
	expanded    map[int64]bool // jobs whose steps are listed
	rows        []jobRow
	jobList     listCursor

	// The log of the selected job.
	logJob     github.Job // the job the log pane is about, zero if none
	log        *jobLog    // nil until loaded; never loaded while the job runs, as GitHub has no log for it yet
	logLoading bool
	logErr     error
	logCache   *logCache
	logView    viewport.Model
	logLines   []string
	stepLines  map[int]int // step number -> index of its title in logLines
	errorLines []int       // indexes of the error lines, or of the failed steps' titles if there are none
	timestamps bool

	search    textinput.Model
	searching bool // the search input has the keyboard
	query     string
	matches   []int // indexes of the lines matching query
	lastJump  jump

	// seq counts selection changes per pane: a debounced load for an older selection is dropped.
	seq [3]int
}

// jump is where the last jump to an error, a search match or a step took the log pane.
type jump struct {
	what   string // "error", "match"
	index  int
	offset int // the pane's offset right after the jump
}

type jobsSnapshot struct {
	jobs    []github.Job
	updated time.Time
}

// jobRow is a row of the jobs tree: a group of jobs (job names are paths, "build / test"), a job, or a step of
// an expanded job.
type jobRow struct {
	depth  int
	label  string
	job    int          // index in jobs, -1 for a group
	step   *github.Step // set for a step row
	status string
	// conclusion of the job or step; for a group, the status and conclusion summarize its jobs'.
	conclusion string
}

func (r jobRow) selectable() bool { return r.job >= 0 }

// listCursor is the selected row of a list and the first row shown.
type listCursor struct {
	index, offset int
}

type (
	runsMsg struct {
		runs []github.WorkflowRun
		err  error
	}
	jobsMsg struct {
		runID   int64
		updated time.Time
		jobs    []github.Job
		err     error
	}
	logMsg struct {
		job github.Job
		log *jobLog
		err error
	}
	refreshTickMsg struct{}
	// loadMsg runs load if the selection of pane hasn't changed since it was sent.
	loadMsg struct {
		pane pane
		seq  int
		load func() tea.Cmd
	}
	openedMsg struct {
		url string
		err error
	}
)

type runsViewOptions struct {
	filter   github.RunFilter
	limit    int
	interval time.Duration
	debounce time.Duration
	openURL  func(string) error
}

func newRunsView(api github.API, repo string, opts runsViewOptions) *runsView {
	search := textinput.New()
	search.Prompt = "/"
	search.Placeholder = "search the log, enter to find, esc to cancel"
	styles := textinput.DefaultStyles(true)
	styles.Cursor.Blink = false
	for _, state := range []*textinput.StyleState{&styles.Focused, &styles.Blurred} {
		state.Prompt, state.Text, state.Placeholder = styleAccent, lipgloss.NewStyle(), styleFaint
	}
	search.SetStyles(styles)
	logView := viewport.New()
	logView.FillHeight = true
	logView.SetHorizontalStep(8)
	return &runsView{
		api:       api,
		repo:      repo,
		filter:    opts.filter,
		limit:     opts.limit,
		interval:  opts.interval,
		debounce:  opts.debounce,
		openURL:   opts.openURL,
		now:       time.Now,
		loc:       time.Local,
		jobsCache: map[int64]jobsSnapshot{},
		expanded:  map[int64]bool{},
		logCache:  newLogCache(20),
		logView:   logView,
		search:    search,
	}
}

func (v *runsView) Init() tea.Cmd {
	return tea.Batch(v.loadRuns(), v.scheduleRefresh())
}

func (v *runsView) scheduleRefresh() tea.Cmd {
	if v.interval <= 0 {
		return nil
	}
	return tea.Tick(v.interval, func(time.Time) tea.Msg { return refreshTickMsg{} })
}

func (v *runsView) loadRuns() tea.Cmd {
	v.runsLoading = true
	api, repo, filter, limit := v.api, v.repo, v.filter, v.limit
	return func() tea.Msg {
		runs, err := api.ListRuns(repo, filter, limit)
		return runsMsg{runs: runs, err: err}
	}
}

func (v *runsView) loadJobs(run github.WorkflowRun) tea.Cmd {
	v.jobsLoading = true
	api, repo := v.api, v.repo
	return func() tea.Msg {
		jobs, err := api.ListJobs(repo, run.ID)
		return jobsMsg{runID: run.ID, updated: run.UpdatedAt, jobs: jobs, err: err}
	}
}

func (v *runsView) loadLog(j github.Job) tea.Cmd {
	v.logLoading = true
	api, repo := v.api, v.repo
	return func() tea.Msg {
		body, err := api.JobLog(repo, j.ID)
		if err != nil {
			return logMsg{job: j, err: err}
		}
		defer body.Close()
		log, err := parseJobLog(body, j)
		return logMsg{job: j, log: log, err: err}
	}
}

// later runs load after the debounce delay, unless the selection of p changes in between.
func (v *runsView) later(p pane, load func() tea.Cmd) tea.Cmd {
	if v.debounce <= 0 {
		return load()
	}
	seq := v.seq[p]
	return tea.Tick(v.debounce, func(time.Time) tea.Msg { return loadMsg{pane: p, seq: seq, load: load} })
}

func (v *runsView) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		v.width, v.height = msg.Width, msg.Height
		v.resize()
		return v, nil
	case tea.KeyPressMsg:
		return v, v.handleKey(msg)
	case tea.MouseClickMsg:
		return v, v.handleClick(tea.Mouse(msg))
	case tea.MouseWheelMsg:
		return v, v.handleWheel(msg)
	case runsMsg:
		return v, v.runsLoaded_(msg)
	case jobsMsg:
		return v, v.jobsLoaded_(msg)
	case logMsg:
		v.logLoaded(msg)
		return v, nil
	case loadMsg:
		if msg.seq != v.seq[msg.pane] {
			return v, nil
		}
		return v, msg.load()
	case refreshTickMsg:
		var cmd tea.Cmd
		if !v.runsLoading {
			cmd = v.loadRuns()
		}
		return v, tea.Batch(cmd, v.scheduleRefresh())
	case openedMsg:
		if msg.err != nil {
			v.status = "Can't open " + msg.url + ": " + msg.err.Error()
		}
		return v, nil
	}
	if v.searching {
		var cmd tea.Cmd
		v.search, cmd = v.search.Update(msg)
		return v, cmd
	}
	return v, nil
}

func (v *runsView) runsLoaded_(msg runsMsg) tea.Cmd {
	v.runsLoading = false
	if msg.err != nil {
		v.runsErr = msg.err
		return nil
	}
	selected, hadSelection := v.selectedRun()
	v.runs, v.runsLoaded, v.runsErr, v.refreshedAt = msg.runs, true, nil, v.now()
	v.runList.index = 0
	if hadSelection {
		for i, r := range v.runs {
			if r.ID == selected.ID {
				v.runList.index = i
			}
		}
	}
	v.clampRuns()
	run, ok := v.selectedRun()
	if !ok {
		v.clearJobs()
		return nil
	}
	if run.ID != v.jobsRunID {
		return v.runSelectionChanged()
	}
	// The selected run is the same: reload its jobs if they may have changed.
	if v.jobsLoading || (run.Status == "completed" && v.jobsLoaded && run.UpdatedAt.Equal(v.jobsUpdated)) {
		return nil
	}
	return v.loadJobs(run)
}

func (v *runsView) jobsLoaded_(msg jobsMsg) tea.Cmd {
	if msg.runID != v.jobsRunID {
		if msg.err == nil {
			v.jobsCache[msg.runID] = jobsSnapshot{jobs: msg.jobs, updated: msg.updated}
		}
		return nil
	}
	v.jobsLoading = false
	if msg.err != nil {
		v.jobsErr = msg.err
		return nil
	}
	v.jobsCache[msg.runID] = jobsSnapshot{jobs: msg.jobs, updated: msg.updated}
	selectedJob, selectedStep := v.selectedJobAndStep()
	firstLoad := !v.jobsLoaded
	v.jobs, v.jobsLoaded, v.jobsErr, v.jobsUpdated = msg.jobs, true, nil, msg.updated
	v.buildRows()
	if firstLoad || !v.selectJob(selectedJob, selectedStep) {
		v.selectDefaultJob()
	}
	return v.jobSelectionChanged()
}

func (v *runsView) logLoaded(msg logMsg) {
	if msg.err == nil {
		v.logCache.put(msg.job.ID, msg.log)
	}
	if msg.job.ID != v.logJob.ID {
		return
	}
	v.logLoading = false
	if msg.err != nil {
		v.logErr = msg.err
		v.renderLog(false)
		return
	}
	v.log, v.logErr = msg.log, nil
	v.renderLog(false)
	v.revealFailure()
}

// runSelectionChanged shows the jobs of the newly selected run: at once if they are cached, and reloaded unless
// the cached ones are those of the run as it is now.
func (v *runsView) runSelectionChanged() tea.Cmd {
	run, ok := v.selectedRun()
	if !ok {
		v.clearJobs()
		return nil
	}
	if run.ID == v.jobsRunID {
		return nil
	}
	v.seq[paneRuns]++
	snapshot, cached := v.jobsCache[run.ID]
	v.jobsRunID, v.jobs, v.jobsLoaded, v.jobsUpdated, v.jobsErr = run.ID, snapshot.jobs, cached, snapshot.updated, nil
	v.jobsLoading = false
	v.jobList = listCursor{}
	v.buildRows()
	v.selectDefaultJob()
	cmd := v.jobSelectionChanged()
	if cached && run.Status == "completed" && snapshot.updated.Equal(run.UpdatedAt) {
		return cmd
	}
	v.jobsLoading = true
	return tea.Batch(cmd, v.later(paneRuns, func() tea.Cmd { return v.loadJobs(run) }))
}

func (v *runsView) clearJobs() {
	v.jobsRunID, v.jobs, v.jobsLoaded, v.jobsLoading, v.jobsErr = 0, nil, false, false, nil
	v.rows, v.jobList = nil, listCursor{}
	v.jobSelectionChanged()
}

// jobSelectionChanged shows the log of the selected job, loading it if needed. A job that hasn't completed has
// no log yet: its steps are shown instead, and its log is loaded once a refresh finds it completed.
func (v *runsView) jobSelectionChanged() tea.Cmd {
	j, ok := v.selectedJob()
	if !ok {
		v.seq[paneJobs]++
		v.logJob, v.log, v.logErr, v.logLoading = github.Job{}, nil, nil, false
		v.renderLog(false)
		return nil
	}
	same := j.ID == v.logJob.ID
	statusChanged := j.Status != v.logJob.Status
	if !same {
		v.seq[paneJobs]++
		v.log, v.logErr, v.logLoading = nil, nil, false
		v.clearSearch()
	}
	v.logJob = j
	switch {
	case same && (v.log != nil || v.logLoading || (v.logErr != nil && !statusChanged)):
		if v.log == nil {
			v.renderLog(true)
		}
		return nil
	case j.Status != "completed":
		v.renderLog(same)
		return nil
	}
	if log, ok := v.logCache.get(j.ID); ok {
		v.log, v.logErr = log, nil
		v.renderLog(false)
		v.revealFailure()
		return nil
	}
	v.logLoading, v.logErr = true, nil
	v.renderLog(false)
	return v.later(paneJobs, func() tea.Cmd { return v.loadLog(j) })
}

func (v *runsView) selectedRun() (github.WorkflowRun, bool) {
	if v.runList.index < 0 || v.runList.index >= len(v.runs) {
		return github.WorkflowRun{}, false
	}
	return v.runs[v.runList.index], true
}

func (v *runsView) selectedJob() (github.Job, bool) {
	if v.jobList.index < 0 || v.jobList.index >= len(v.rows) || !v.rows[v.jobList.index].selectable() {
		return github.Job{}, false
	}
	return v.jobs[v.rows[v.jobList.index].job], true
}

// selectedJobAndStep returns the ID of the selected job and the number of the selected step, 0 if none.
func (v *runsView) selectedJobAndStep() (int64, int) {
	j, ok := v.selectedJob()
	if !ok {
		return 0, 0
	}
	if s := v.rows[v.jobList.index].step; s != nil {
		return j.ID, s.Number
	}
	return j.ID, 0
}

// selectJob selects the row of a job, or of one of its steps if stepNumber isn't 0 and the step is listed.
func (v *runsView) selectJob(jobID int64, stepNumber int) bool {
	found := false
	for i, r := range v.rows {
		if !r.selectable() || v.jobs[r.job].ID != jobID {
			continue
		}
		if r.step == nil && !found {
			v.jobList.index, found = i, true
		}
		if r.step != nil && r.step.Number == stepNumber {
			v.jobList.index = i
		}
	}
	v.clampJobs()
	return found
}

// selectDefaultJob selects the job worth looking at first: the first that failed, else the first running, else
// the first.
func (v *runsView) selectDefaultJob() {
	best, bestRank := -1, 0
	for i, r := range v.rows {
		if !r.selectable() || r.step != nil {
			continue
		}
		rank := 1
		switch j := v.jobs[r.job]; {
		case failed(j.Conclusion):
			rank = 3
		case j.Status == "in_progress":
			rank = 2
		}
		if rank > bestRank {
			best, bestRank = i, rank
		}
	}
	v.jobList.index = max(best, 0)
	v.clampJobs()
}

func failed(conclusion string) bool {
	return conclusion == "failure" || conclusion == "timed_out" || conclusion == "startup_failure"
}

func (v *runsView) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	v.status = ""
	if v.searching {
		return v.handleSearchKey(msg)
	}
	if key == "ctrl+c" || key == "q" {
		return tea.Quit
	}
	if v.help {
		if key == "?" || key == "esc" {
			v.help = false
		}
		return nil
	}
	switch key {
	case "?":
		v.help = true
		return nil
	case "tab":
		v.setFocus((v.focus + 1) % 3)
		return nil
	case "shift+tab":
		v.setFocus((v.focus + 2) % 3)
		return nil
	case "z":
		v.zoomed = !v.zoomed
		v.resize()
		return nil
	case "esc":
		switch {
		case v.query != "":
			v.clearSearch()
			v.renderLog(true)
		case v.zoomed:
			v.zoomed = false
			v.resize()
		}
		return nil
	case "r":
		return v.refresh()
	case "o":
		return v.open()
	}
	switch v.focus {
	case paneRuns:
		return v.handleRunsKey(key)
	case paneJobs:
		return v.handleJobsKey(key)
	default:
		return v.handleLogKey(key)
	}
}

// handleClick focuses the pane clicked, and selects the run, job or step clicked, as the keys would. A click closes
// the keys, and is ignored while the search input has the keyboard.
func (v *runsView) handleClick(m tea.Mouse) tea.Cmd {
	if m.Button != tea.MouseLeft {
		return nil
	}
	v.status = ""
	switch {
	case v.searching:
		return nil
	case v.help:
		v.help = false
		return nil
	}
	p, col, row, ok := v.paneAt(m.X, m.Y)
	if !ok {
		return nil
	}
	v.setFocus(p)
	if w, h := v.innerSize(p); col < 0 || col >= w || row < 0 || row >= h {
		return nil // the border
	}
	switch p {
	case paneRuns:
		return v.clickRun(row)
	case paneJobs:
		return v.clickJob(col, row)
	}
	return nil
}

// handleWheel scrolls the pane under the pointer, without focusing it: a notch moves the selection of the runs or the
// jobs by one, and the log scrolls as its viewport does, sideways too.
func (v *runsView) handleWheel(m tea.MouseWheelMsg) tea.Cmd {
	if v.help {
		return nil
	}
	p, _, _, ok := v.paneAt(m.X, m.Y)
	if !ok {
		return nil
	}
	delta := 0
	switch m.Button {
	case tea.MouseWheelDown:
		delta = 1
	case tea.MouseWheelUp:
		delta = -1
	}
	switch {
	case p == paneLog:
		v.logView, _ = v.logView.Update(m)
		return nil
	case delta == 0:
		return nil
	case p == paneRuns:
		v.runList.index += delta
		v.clampRuns()
		return v.runSelectionChanged()
	default:
		v.moveJobCursor(delta)
		cmd := v.jobSelectionChanged()
		v.scrollToSelectedStep()
		return cmd
	}
}

// clickRun selects the run drawn on a line of the runs pane, each run taking two.
func (v *runsView) clickRun(row int) tea.Cmd {
	i := v.runList.offset + row/2
	if row/2 >= v.innerHeight(paneRuns)/2 || i >= len(v.runs) {
		return nil
	}
	v.runList.index = i
	v.clampRuns()
	return v.runSelectionChanged()
}

// clickJob selects the job or step drawn on a line of the jobs pane. A click on a job's ▸ or ▾ also shows or hides
// its steps.
func (v *runsView) clickJob(col, row int) tea.Cmd {
	i := v.jobList.offset + row
	if i >= len(v.rows) || !v.rows[i].selectable() {
		return nil
	}
	r := v.rows[i]
	v.jobList.index = i
	v.clampJobs()
	// The toggle follows the marker and the indent (see jobLines).
	if j := v.jobs[r.job]; r.step == nil && len(j.Steps) > 0 && (col == 1+2*r.depth || col == 2+2*r.depth) {
		v.setExpanded(!v.expanded[j.ID])
	}
	cmd := v.jobSelectionChanged()
	v.scrollToSelectedStep()
	return cmd
}

func (v *runsView) setFocus(p pane) {
	v.focus = p
	if v.zoomed {
		v.resize()
	}
}

// refresh reloads the runs, the selected run's jobs, and the selected job's log if it failed to load.
func (v *runsView) refresh() tea.Cmd {
	var cmds []tea.Cmd
	if !v.runsLoading {
		cmds = append(cmds, v.loadRuns())
	}
	if run, ok := v.selectedRun(); ok && !v.jobsLoading {
		cmds = append(cmds, v.loadJobs(run))
	}
	if v.logErr != nil && v.logJob.Status == "completed" && !v.logLoading {
		v.logErr = nil
		cmds = append(cmds, v.loadLog(v.logJob))
		v.renderLog(false)
	}
	return tea.Batch(cmds...)
}

// open opens what the focused pane shows in the browser: the run, the job or step, or the step of the log line
// at the top of the log pane.
func (v *runsView) open() tea.Cmd {
	var url string
	switch v.focus {
	case paneRuns:
		if run, ok := v.selectedRun(); ok {
			url = run.HTMLURL
		}
	case paneJobs:
		if j, ok := v.selectedJob(); ok {
			url = j.HTMLURL
			if s := v.rows[v.jobList.index].step; s != nil {
				url += fmt.Sprintf("#step:%d:1", s.Number)
			}
		}
	default:
		if v.logJob.ID != 0 {
			url = v.logJob.HTMLURL
			if n := v.stepAtTop(); n > 0 {
				url += fmt.Sprintf("#step:%d:1", n)
			}
		}
	}
	if url == "" || v.openURL == nil {
		return nil
	}
	v.status = "Opening " + url
	open := v.openURL
	return func() tea.Msg { return openedMsg{url: url, err: open(url)} }
}

func (v *runsView) handleRunsKey(key string) tea.Cmd {
	page := max(1, v.innerHeight(paneRuns)/2)
	switch key {
	case "up", "k":
		v.runList.index--
	case "down", "j":
		v.runList.index++
	case "pgup", "ctrl+b":
		v.runList.index -= page
	case "pgdown", "ctrl+f", "space":
		v.runList.index += page
	case "home", "g":
		v.runList.index = 0
	case "end", "G":
		v.runList.index = len(v.runs) - 1
	case "enter", "right", "l":
		v.setFocus(paneJobs)
		return nil
	default:
		return nil
	}
	v.clampRuns()
	return v.runSelectionChanged()
}

func (v *runsView) handleJobsKey(key string) tea.Cmd {
	switch key {
	case "up", "k":
		v.moveJobCursor(-1)
	case "down", "j":
		v.moveJobCursor(1)
	case "home", "g":
		v.jobList.index = -1
		v.moveJobCursor(1)
	case "end", "G":
		v.jobList.index = len(v.rows)
		v.moveJobCursor(-1)
	case "right", "l":
		v.setExpanded(true)
	case "left", "h":
		if !v.setExpanded(false) {
			v.setFocus(paneRuns)
		}
	case "space":
		j, ok := v.selectedJob()
		if !ok {
			return nil
		}
		v.setExpanded(!v.expanded[j.ID])
	case "enter":
		v.setFocus(paneLog)
		v.scrollToSelectedStep()
		return nil
	default:
		return nil
	}
	cmd := v.jobSelectionChanged()
	v.scrollToSelectedStep()
	return cmd
}

// moveJobCursor moves to the next selectable row in direction delta (1 or -1), if there is one.
func (v *runsView) moveJobCursor(delta int) {
	for i := v.jobList.index + delta; i >= 0 && i < len(v.rows); i += delta {
		if v.rows[i].selectable() {
			v.jobList.index = i
			break
		}
	}
	v.clampJobs()
}

// setExpanded lists or hides the steps of the selected job, and reports whether that changed anything.
func (v *runsView) setExpanded(expanded bool) bool {
	j, ok := v.selectedJob()
	if !ok || v.expanded[j.ID] == expanded {
		return false
	}
	v.expanded[j.ID] = expanded
	v.buildRows()
	v.selectJob(j.ID, 0)
	return true
}

func (v *runsView) scrollToSelectedStep() {
	if _, n := v.selectedJobAndStep(); n > 0 {
		if line, ok := v.stepLines[n]; ok {
			v.scrollToLine(line, 0)
		}
	}
}

func (v *runsView) handleLogKey(key string) tea.Cmd {
	lv := &v.logView
	switch key {
	case "up", "k":
		lv.ScrollUp(1)
	case "down", "j":
		lv.ScrollDown(1)
	case "pgup", "ctrl+b", "b":
		lv.PageUp()
	case "pgdown", "ctrl+f", "f", "space":
		lv.PageDown()
	case "ctrl+u", "u":
		lv.HalfPageUp()
	case "ctrl+d", "d":
		lv.HalfPageDown()
	case "home", "g":
		lv.GotoTop()
	case "end", "G":
		lv.GotoBottom()
	case "left", "h":
		lv.ScrollLeft(8)
	case "right", "l":
		lv.ScrollRight(8)
	case "w":
		lv.SoftWrap = !lv.SoftWrap
		lv.SetXOffset(0)
	case "t":
		v.timestamps = !v.timestamps
		top := v.lineAtTop()
		v.renderLog(false)
		v.scrollToLine(top, 0)
	case "]":
		v.jumpToStep(1)
	case "[":
		v.jumpToStep(-1)
	case "e":
		v.jumpTo(v.errorLines, 1, "error")
	case "E":
		v.jumpTo(v.errorLines, -1, "error")
	case "n":
		v.jumpTo(v.matches, 1, "match")
	case "N":
		v.jumpTo(v.matches, -1, "match")
	case "/":
		v.searching = true
		v.search.SetValue(v.query)
		v.search.CursorEnd()
		return v.search.Focus()
	}
	return nil
}

func (v *runsView) handleSearchKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "ctrl+c":
		v.searching = false
		v.search.Blur()
		return nil
	case "enter":
		v.searching = false
		v.search.Blur()
		v.clearSearch()
		v.query = v.search.Value()
		v.renderLog(true)
		switch {
		case v.query == "":
		case len(v.matches) == 0:
			v.status = fmt.Sprintf("No match for %q", v.query)
		default:
			v.jumpTo(v.matches, 1, "match")
		}
		return nil
	}
	var cmd tea.Cmd
	v.search, cmd = v.search.Update(msg)
	return cmd
}

func (v *runsView) clearSearch() {
	v.query, v.matches, v.lastJump = "", nil, jump{}
}

// jumpTo scrolls the log pane to the next (delta 1) or previous (-1) of lines, sorted: after the last one jumped
// to if the pane hasn't moved since, else from the top of the pane.
func (v *runsView) jumpTo(lines []int, delta int, what string) {
	n := len(lines)
	if n == 0 {
		v.status = "No " + what + " in this log"
		return
	}
	var next int
	if v.lastJump.what == what && v.lastJump.offset == v.logView.YOffset() && v.lastJump.index < n {
		next = v.lastJump.index + delta
	} else {
		next = sort.SearchInts(lines, v.lineAtTop())
		if delta < 0 {
			next--
		}
	}
	next = (next%n + n) % n
	v.scrollToLine(lines[next], 1)
	v.lastJump = jump{what: what, index: next, offset: v.logView.YOffset()}
	v.status = fmt.Sprintf("%s%s %d of %d", strings.ToUpper(what[:1]), what[1:], next+1, n)
}

// jumpToStep scrolls to the title of the next or previous step.
func (v *runsView) jumpToStep(delta int) {
	var titles []int
	for _, s := range v.logJobSteps() {
		if line, ok := v.stepLines[s.Number]; ok {
			titles = append(titles, line)
		}
	}
	if len(titles) == 0 {
		return
	}
	top := v.lineAtTop()
	target := titles[0]
	if delta > 0 {
		target = titles[len(titles)-1]
		for _, line := range titles {
			if line > top {
				target = line
				break
			}
		}
	} else {
		for _, line := range titles {
			if line < top {
				target = line
			}
		}
	}
	v.scrollToLine(target, 0)
}

func (v *runsView) logJobSteps() []github.Step {
	if v.log != nil {
		steps := make([]github.Step, len(v.log.steps))
		for i, s := range v.log.steps {
			steps[i] = s.step
		}
		return steps
	}
	return v.logJob.Steps
}

// stepAtTop returns the number of the step whose log is at the top of the log pane, 0 if none.
func (v *runsView) stepAtTop() int {
	top, step, best := v.lineAtTop(), 0, -1
	for n, line := range v.stepLines {
		if line <= top && line > best {
			step, best = n, line
		}
	}
	return step
}

// contextLines is how many lines are kept above a line jumped to, as context.
const contextLines = 3

// scrollToLine scrolls the log pane so that line is at its top, or context lines below it.
func (v *runsView) scrollToLine(line, context int) {
	if context > 0 {
		context = min(contextLines, v.logView.Height()/3)
	}
	v.logView.SetYOffset(v.visualLine(max(0, line-context)))
}

// visualLine returns the row of the pane's content a line of the log starts on, which differs from its index
// when long lines are wrapped.
func (v *runsView) visualLine(line int) int {
	if !v.logView.SoftWrap {
		return line
	}
	width := max(1, v.logView.Width())
	row := 0
	for _, l := range v.logLines[:min(line, len(v.logLines))] {
		row += max(1, (ansi.StringWidth(l)+width-1)/width)
	}
	return row
}

// lineAtTop returns the index of the log line at the top of the log pane.
func (v *runsView) lineAtTop() int {
	offset := v.logView.YOffset()
	if !v.logView.SoftWrap {
		return offset
	}
	width := max(1, v.logView.Width())
	row := 0
	for i, l := range v.logLines {
		row += max(1, (ansi.StringWidth(l)+width-1)/width)
		if row > offset {
			return i
		}
	}
	return len(v.logLines)
}

// revealFailure scrolls a failed job's log to its first error, with the lines before it, which usually say
// what went wrong.
func (v *runsView) revealFailure() {
	if !failed(v.logJob.Conclusion) || len(v.errorLines) == 0 {
		return
	}
	line := v.errorLines[0]
	v.logView.SetYOffset(v.visualLine(max(0, line-v.logView.Height()*2/3)))
}

func (v *runsView) clampRuns() {
	v.runList.index = min(max(v.runList.index, 0), max(len(v.runs)-1, 0))
	visible := max(1, v.innerHeight(paneRuns)/2)
	v.runList.offset = clampOffset(v.runList.offset, v.runList.index, visible, len(v.runs))
}

func (v *runsView) clampJobs() {
	v.jobList.index = min(max(v.jobList.index, 0), max(len(v.rows)-1, 0))
	visible := max(1, v.innerHeight(paneJobs))
	v.jobList.offset = clampOffset(v.jobList.offset, v.jobList.index, visible, len(v.rows))
}

// clampOffset returns the first row to show so that index is visible, scrolling as little as possible.
func clampOffset(offset, index, visible, n int) int {
	if index < offset {
		offset = index
	}
	if index >= offset+visible {
		offset = index - visible + 1
	}
	return max(0, min(offset, n-visible))
}

// resize fits the panes to the window.
func (v *runsView) resize() {
	l := v.layout()
	v.logView.SetWidth(max(0, l.log.w-2))
	v.logView.SetHeight(max(0, l.log.h-2))
	v.search.SetWidth(max(10, v.width-4))
	v.clampRuns()
	v.clampJobs()
}

// logErrorText explains why a job's log couldn't be loaded.
func logErrorText(err error) string {
	if errors.Is(err, github.ErrNotFound) {
		return "GitHub has no log for this job: logs are deleted after the repository's retention period."
	}
	return "Can't load the log: " + err.Error()
}
