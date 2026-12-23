package runs

import (
	"fmt"
	"path"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/cmdutil"
	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// reposView shows one of several repositories: its runs view, whose title opens the list to choose another from. The
// views don't know about each other: the messages their commands return are wrapped in a repoMsg, which takes them back
// to their own view, whichever is shown by then.
type reposView struct {
	repos         []repoView
	shown         int
	picker        *listCursor // the list of the repositories, which has the keyboard, nil while it is closed
	width, height int
}

type repoView struct {
	folder string // of its clone
	view   *runsView
}

// repoMsg is a message for a repository's view.
type repoMsg struct {
	repo int
	msg  tea.Msg
}

const (
	// hiddenRefresh is how many intervals pass between two refreshes of a hidden repository.
	hiddenRefresh = 4
	// maxHiddenRuns is how many runs a hidden repository loads at most: what GitHub returns to a single request.
	maxHiddenRuns = 100
	// maxFirstLoads bounds the hidden repositories that load their runs at the same time when the view opens.
	maxFirstLoads = 4
	// freshFor is how long after a refresh showing a repository doesn't refresh it again.
	freshFor = 10 * time.Second
)

func newReposView(api github.API, clones []clone, opts runsViewOptions) *reposView {
	t := &reposView{}
	shared := newDownloads()
	for i, c := range clones {
		view := newRunsView(api, c.repo, opts)
		view.oneOfSeveral, view.hidden, view.downloads = true, i > 0, shared
		t.repos = append(t.repos, repoView{folder: c.name, view: view})
	}
	return t
}

func (t *reposView) current() *runsView { return t.repos[t.shown].view }

func (t *reposView) Init() tea.Cmd {
	cmds := []tea.Cmd{wrapCmd(0, t.repos[0].view.Init())}
	slots := make(chan struct{}, maxFirstLoads)
	for i, r := range t.repos[1:] {
		load := r.view.loadRuns()
		cmds = append(cmds, wrapCmd(i+1, func() tea.Msg {
			slots <- struct{}{}
			defer func() { <-slots }()
			return load()
		}), wrapCmd(i+1, r.view.scheduleRefresh()))
	}
	return tea.Batch(cmds...)
}

// wrapCmd makes the messages of a repository's command find their way back to its view.
func wrapCmd(repo int, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		switch msg := cmd().(type) {
		case nil:
			return nil
		case tea.BatchMsg:
			wrapped := make(tea.BatchMsg, len(msg))
			for i, c := range msg {
				wrapped[i] = wrapCmd(repo, c)
			}
			return wrapped
		case tea.QuitMsg:
			return msg
		default:
			return repoMsg{repo: repo, msg: msg}
		}
	}
}

func (t *reposView) deliver(repo int, msg tea.Msg) tea.Cmd {
	_, cmd := t.repos[repo].view.Update(msg)
	return wrapCmd(repo, cmd)
}

func (t *reposView) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case repoMsg:
		return t, t.deliver(msg.repo, msg.msg)
	case tea.WindowSizeMsg:
		t.width, t.height = msg.Width, msg.Height
		if t.pickerHeight() == 0 {
			t.picker = nil
		}
		t.movePicker(0)
		var cmds []tea.Cmd
		for i := range t.repos {
			cmds = append(cmds, t.deliver(i, msg))
		}
		return t, tea.Batch(cmds...)
	case tea.KeyPressMsg:
		if t.picker != nil {
			return t, t.handlePickerKey(msg.String())
		}
		if !t.current().hasKeyboard() {
			switch msg.String() {
			case "p":
				t.openPicker()
				return t, nil
			case "<":
				return t, t.show(t.shown - 1)
			case ">":
				return t, t.show(t.shown + 1)
			}
		}
	case tea.MouseClickMsg:
		if t.picker != nil {
			return t, t.clickPicker(tea.Mouse(msg))
		}
		onTitle := msg.Y == 0 && msg.X < ansi.StringWidth(t.current().repoTitle())
		if onTitle && msg.Button == tea.MouseLeft && !t.current().hasKeyboard() {
			t.openPicker()
			return t, nil
		}
	case tea.MouseWheelMsg:
		if t.picker != nil {
			switch msg.Button {
			case tea.MouseWheelDown:
				t.movePicker(1)
			case tea.MouseWheelUp:
				t.movePicker(-1)
			}
			return t, nil
		}
	}
	return t, t.deliver(t.shown, msg)
}

// show shows a repository, around the ends.
func (t *reposView) show(repo int) tea.Cmd {
	n := len(t.repos)
	repo = (repo%n + n) % n
	if repo == t.shown {
		return nil
	}
	t.current().hide()
	t.shown = repo
	return wrapCmd(repo, t.current().show())
}

// openPicker opens the list of the repositories, on the one shown.
func (t *reposView) openPicker() {
	t.current().status = ""
	if t.pickerHeight() == 0 {
		t.current().status = "No room for the list of repositories: enlarge the window, or switch with < and >"
		return
	}
	t.picker = &listCursor{index: t.shown}
	t.movePicker(0)
}

// pickerHeight is how many repositories the list shows at once, 0 if the window has no room for it.
func (t *reposView) pickerHeight() int {
	return max(0, min(len(t.repos), t.height-4)) // without the header, the footer and the list's border
}

func (t *reposView) movePicker(delta int) {
	if p := t.picker; p != nil {
		p.index = min(max(p.index+delta, 0), len(t.repos)-1)
		p.offset = clampOffset(p.offset, p.index, t.pickerHeight(), len(t.repos))
	}
}

func (t *reposView) handlePickerKey(key string) tea.Cmd {
	switch key {
	case "up", "k":
		t.movePicker(-1)
	case "down", "j":
		t.movePicker(1)
	case "pgup", "ctrl+b":
		t.movePicker(-t.pickerHeight())
	case "pgdown", "ctrl+f", "space":
		t.movePicker(t.pickerHeight())
	case "home", "g":
		t.movePicker(-len(t.repos))
	case "end", "G":
		t.movePicker(len(t.repos))
	case "enter":
		return t.pick(t.picker.index)
	case "esc", "p", "q", "ctrl+c":
		t.picker = nil
	}
	return nil
}

func (t *reposView) pick(repo int) tea.Cmd {
	t.picker = nil
	return t.show(repo)
}

// clickPicker shows the repository clicked. A click off the list closes it.
func (t *reposView) clickPicker(m tea.Mouse) tea.Cmd {
	if m.Button != tea.MouseLeft {
		return nil
	}
	// The list's border is under the header line.
	width, col, row := t.pickerWidth(), m.X-1, m.Y-2
	switch {
	case col >= 0 && col < width-2 && row >= 0 && row < t.pickerHeight():
		return t.pick(t.picker.offset + row)
	case m.X >= width || m.Y == 0 || row > t.pickerHeight():
		t.picker = nil
	}
	return nil
}

func (t *reposView) pickerTitle() string { return fmt.Sprintf("Repositories · %d", len(t.repos)) }

// pickerWidth fits the longest repository, border included, as far as the window has room.
func (t *reposView) pickerWidth() int {
	width := ansi.StringWidth(t.pickerTitle()) + 5 // the title's corners, the spaces around it and a bit of border
	for i := range t.repos {
		width = max(width, ansi.StringWidth(t.pickerRow(i))+3) // a space at the end
	}
	return min(width, t.width)
}

// pickerRow is a line of the list: a repository with the status of its newest run, and the folder of its clone if that
// isn't its name.
func (t *reposView) pickerRow(i int) string {
	r := t.repos[i]
	marker, icon, name := " ", r.view.newestIcon(), r.view.repo
	if t.picker != nil && i == t.picker.index {
		marker = styleAccent.Render("▌")
	}
	if icon == "" {
		icon = " "
	}
	if i == t.shown {
		name = styleFocused.Render(name)
	}
	row := marker + icon + " " + name
	if r.folder != path.Base(r.view.repo) {
		row += styleFaint.Render("  " + cmdutil.Printable(r.folder))
	}
	return row
}

func (t *reposView) render() string {
	content := t.current().render()
	if t.picker == nil {
		return content
	}
	var rows []string
	for i := range t.pickerHeight() {
		rows = append(rows, t.pickerRow(t.picker.offset+i))
	}
	drawn := box(t.pickerTitle(), rows, t.pickerWidth(), len(rows)+2, true)
	lines := strings.Split(content, "\n")
	last := len(lines) - 1
	body := drawOver(strings.Join(lines[1:last], "\n"), drawn, 0, 0, t.width, t.height-2)
	hints := " ↑↓ select · enter show · esc close"
	return lines[0] + "\n" + body + "\n" + fit(styleFaint.Render(hints), t.width)
}

func (t *reposView) View() tea.View {
	view := t.current().View()
	view.SetContent(t.render())
	return view
}

// hasKeyboard reports whether keys go to an input, a window or a question, not to the panes.
func (v *runsView) hasKeyboard() bool {
	return v.searching || v.approval != nil || v.window != nil || v.help || v.quitQuestionShows()
}

// newestIcon is the icon of the newest run, "" until it is known.
func (v *runsView) newestIcon() string {
	switch {
	case v.runsErr != nil:
		return styleRed.Render("!")
	case len(v.runs) == 0:
		return ""
	}
	return statusIcon(v.runs[0].Status, v.runs[0].Conclusion)
}

func (v *runsView) hide() {
	v.hidden, v.hiddenTicks, v.status = true, 0, ""
}

// show handles what arrived while the view was hidden, and refreshes it unless it was a moment ago.
func (v *runsView) show() tea.Cmd {
	v.hidden, v.hiddenTicks = false, 0
	msgs := v.deferred
	v.deferred = nil
	var cmds []tea.Cmd
	for _, msg := range msgs {
		_, cmd := v.Update(msg)
		cmds = append(cmds, cmd)
	}
	if v.limit > maxHiddenRuns { // hidden, it only loaded the first ones
		cmds = append(cmds, v.loadRuns())
	}
	if v.runsLoaded {
		cmds = append(cmds, v.followRuns())
	}
	if v.now().Sub(v.refreshedAt) >= freshFor {
		cmds = append(cmds, v.refresh())
	}
	return tea.Batch(cmds...)
}

// deferWhileHidden reports whether a hidden view leaves a message for when it is shown, as handling it may lead to more
// requests.
func deferWhileHidden(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.WindowSizeMsg, runsMsg, refreshTickMsg, downloadProgressMsg, downloadDoneMsg:
		return false
	}
	return true
}

// mergeRuns adds the older runs known to the newest ones, up to limit.
func mergeRuns(newest, known []github.WorkflowRun, limit int) []github.WorkflowRun {
	ids := map[int64]bool{}
	for _, r := range newest {
		ids[r.ID] = true
	}
	merged := newest[:len(newest):len(newest)]
	for _, r := range known {
		if len(merged) < limit && !ids[r.ID] {
			merged = append(merged, r)
		}
	}
	return merged
}
