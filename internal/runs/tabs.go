package runs

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// tabsView shows several repositories, a tab each: the runs view of the one shown, with a line of tabs under its
// header. The views don't know about each other: the messages their commands return are wrapped in a tabMsg, which
// takes them back to their own view, whichever is shown by then.
type tabsView struct {
	tabs          []repoTab
	shown         int
	first         int // the first tab on the line, when they don't all fit
	width, height int
}

type repoTab struct {
	name string
	view *runsView
}

// tabMsg is a message for a tab's view.
type tabMsg struct {
	tab int
	msg tea.Msg
}

const (
	// hiddenRefresh is how many intervals pass between two refreshes of a hidden tab.
	hiddenRefresh = 4
	// maxHiddenRuns is how many runs a hidden tab loads at most: what GitHub returns to a single request.
	maxHiddenRuns = 100
	// maxFirstLoads bounds the hidden tabs that load their runs at the same time when the view opens.
	maxFirstLoads = 4
	// freshFor is how long after a refresh showing a tab doesn't refresh it again.
	freshFor = 10 * time.Second
)

func newTabsView(api github.API, clones []clone, opts runsViewOptions) *tabsView {
	t := &tabsView{}
	shared := newDownloads()
	for i, c := range clones {
		view := newRunsView(api, c.repo, opts)
		view.tabbed, view.hidden, view.downloads = true, i > 0, shared
		t.tabs = append(t.tabs, repoTab{name: c.name, view: view})
	}
	return t
}

func (t *tabsView) current() *runsView { return t.tabs[t.shown].view }

func (t *tabsView) Init() tea.Cmd {
	cmds := []tea.Cmd{wrapCmd(0, t.tabs[0].view.Init())}
	slots := make(chan struct{}, maxFirstLoads)
	for i, tab := range t.tabs[1:] {
		load := tab.view.loadRuns()
		cmds = append(cmds, wrapCmd(i+1, func() tea.Msg {
			slots <- struct{}{}
			defer func() { <-slots }()
			return load()
		}), wrapCmd(i+1, tab.view.scheduleRefresh()))
	}
	return tea.Batch(cmds...)
}

// wrapCmd makes the messages of a tab's command find their way back to it.
func wrapCmd(tab int, cmd tea.Cmd) tea.Cmd {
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
				wrapped[i] = wrapCmd(tab, c)
			}
			return wrapped
		case tea.QuitMsg:
			return msg
		default:
			return tabMsg{tab: tab, msg: msg}
		}
	}
}

func (t *tabsView) deliver(tab int, msg tea.Msg) tea.Cmd {
	_, cmd := t.tabs[tab].view.Update(msg)
	return wrapCmd(tab, cmd)
}

// hasLine reports whether the window has room for the line of tabs, which is on its second line.
func (t *tabsView) hasLine() bool { return t.height >= 4 }

func (t *tabsView) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tabMsg:
		return t, t.deliver(msg.tab, msg.msg)
	case tea.WindowSizeMsg:
		t.width, t.height = msg.Width, msg.Height
		if t.hasLine() {
			msg.Height--
		}
		var cmds []tea.Cmd
		for i := range t.tabs {
			cmds = append(cmds, t.deliver(i, msg))
		}
		return t, tea.Batch(cmds...)
	case tea.KeyPressMsg:
		if !t.current().hasKeyboard() {
			switch msg.String() {
			case "<":
				return t, t.show(t.shown - 1)
			case ">":
				return t, t.show(t.shown + 1)
			}
		}
	case tea.MouseClickMsg:
		if t.hasLine() && msg.Y == 1 {
			return t, t.clickLine(tea.Mouse(msg))
		}
		msg.Y = t.viewLine(msg.Y)
		return t, t.deliver(t.shown, msg)
	case tea.MouseWheelMsg:
		if t.hasLine() && msg.Y == 1 {
			return t, nil
		}
		msg.Y = t.viewLine(msg.Y)
		return t, t.deliver(t.shown, msg)
	}
	return t, t.deliver(t.shown, msg)
}

// viewLine returns the line of the view that is drawn on line y of the screen.
func (t *tabsView) viewLine(y int) int {
	if t.hasLine() && y > 1 {
		return y - 1
	}
	return y
}

// show shows a tab, around the ends.
func (t *tabsView) show(tab int) tea.Cmd {
	n := len(t.tabs)
	tab = (tab%n + n) % n
	if tab == t.shown {
		return nil
	}
	t.current().hide()
	t.shown = tab
	return wrapCmd(tab, t.current().show())
}

func (t *tabsView) clickLine(m tea.Mouse) tea.Cmd {
	if m.Button != tea.MouseLeft || t.current().hasKeyboard() {
		return nil
	}
	_, spans := t.renderLine()
	for _, s := range spans {
		if m.X >= s.from && m.X < s.to {
			return t.show(s.tab)
		}
	}
	return nil
}

// tabSpan is where a tab is on the line: from and to are its first cell and the one after its last.
type tabSpan struct{ tab, from, to int }

const tabSeparator = " │ "

// renderLine renders the line of tabs, scrolled so that the one shown is on it.
func (t *tabsView) renderLine() (string, []tabSpan) {
	labels := make([]string, len(t.tabs))
	widths := make([]int, len(t.tabs))
	for i, tab := range t.tabs {
		name := tab.name
		if i == t.shown {
			name = styleFocused.Render(name)
		}
		if icon := tab.view.tabIcon(); icon != "" {
			name = icon + " " + name
		}
		labels[i], widths[i] = name, ansi.StringWidth(name)
	}
	const edge = 2 // on each side, for ‹ and ›
	room := max(1, t.width-2*edge)
	// width is the room that tabs from to to take, both included.
	width := func(from, to int) int {
		w := (to - from) * ansi.StringWidth(tabSeparator)
		for _, tw := range widths[from : to+1] {
			w += tw
		}
		return w
	}
	last := len(t.tabs) - 1
	t.first = min(t.first, t.shown)
	for t.first < t.shown && width(t.first, t.shown) > room {
		t.first++
	}
	for t.first > 0 && width(t.first-1, last) <= room { // the window has grown
		t.first--
	}
	end := t.shown
	for end < last && width(t.first, end+1) <= room {
		end++
	}

	left, right := " ", " "
	if t.first > 0 {
		left = "‹"
	}
	if end < last {
		right = "›"
	}
	var spans []tabSpan
	x := edge
	for i := t.first; i <= end; i++ {
		spans = append(spans, tabSpan{tab: i, from: x, to: min(x+widths[i], edge+room)})
		x += widths[i] + ansi.StringWidth(tabSeparator)
	}
	line := strings.Join(labels[t.first:end+1], styleFaint.Render(tabSeparator))
	return fit(left+" "+fit(line, room)+" "+right, t.width), spans
}

func (t *tabsView) render() string {
	content := t.current().render()
	if !t.hasLine() {
		return content
	}
	header, rest, _ := strings.Cut(content, "\n")
	line, _ := t.renderLine()
	return header + "\n" + line + "\n" + rest
}

func (t *tabsView) View() tea.View {
	view := t.current().View()
	view.SetContent(t.render())
	return view
}

// hasKeyboard reports whether keys go to an input, a window or a question, not to the panes.
func (v *runsView) hasKeyboard() bool {
	return v.searching || v.approval != nil || v.window != nil || v.help || v.quitQuestionShows()
}

// tabIcon is the icon of the newest run, "" until it is known.
func (v *runsView) tabIcon() string {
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
