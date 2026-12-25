package runs

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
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
	picker        *repoPicker // the list of the repositories, which has the keyboard, nil while it is closed
	width, height int
}

type repoView struct {
	folder string // of its clone
	view   *runsView
}

// repoPicker is the list of the repositories: those that match what is typed, all of them until then.
type repoPicker struct {
	listCursor       // among the matches
	matches    []int // indexes of repositories
	searching  bool  // the search input has the keyboard
	search     textinput.Model
}

// selected is the index of the repository selected, false if none matches.
func (p *repoPicker) selected() (int, bool) {
	if len(p.matches) == 0 {
		return 0, false
	}
	return p.matches[p.index], true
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
			if isSetClipboard(msg) {
				return msg // the program writes it to the terminal itself
			}
			return repoMsg{repo: repo, msg: msg}
		}
	}
}

// isSetClipboard reports whether msg is Bubble Tea's command message that sets the clipboard. The program handles it
// itself, so it must reach the program unwrapped.
func isSetClipboard(msg tea.Msg) bool {
	return fmt.Sprintf("%T", msg) == "tea.setClipboardMsg"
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
			return t, t.handlePickerKey(msg)
		}
		if !t.current().hasKeyboard() {
			switch msg.String() {
			case "r":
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
	default:
		// The messages of the views' commands are repoMsgs, so this is pasted text or the like.
		if t.picker != nil && t.picker.searching {
			return t, t.updateSearch(msg)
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
	t.picker = &repoPicker{search: newTextInput("/")}
	t.picker.search.Placeholder = "part of a name, enter to show, esc for the whole list"
	t.narrowPicker(t.shown)
}

// narrowPicker lists the repositories that match what is typed, and selects one of them, or else the first.
func (t *reposView) narrowPicker(selected int) {
	p := t.picker
	words := strings.Fields(strings.ToLower(p.search.Value()))
	p.matches = nil
	for i, r := range t.repos {
		if r.matches(words) {
			p.matches = append(p.matches, i)
		}
	}
	p.listCursor = listCursor{index: max(0, slices.Index(p.matches, selected))}
	t.movePicker(0)
}

// matches reports whether the repository's name or folder contains each of words, which are in lower case.
func (r repoView) matches(words []string) bool {
	repo, folder := strings.ToLower(r.view.repo), strings.ToLower(r.folder)
	return !slices.ContainsFunc(words, func(w string) bool {
		return !strings.Contains(repo, w) && !strings.Contains(folder, w)
	})
}

// pickerHeight is how many lines the list shows at once, 0 if the window has no room for it.
func (t *reposView) pickerHeight() int {
	rows := len(t.repos)
	if t.picker != nil {
		rows = max(1, len(t.picker.matches)) // a line says that none matches
	}
	return max(0, min(rows, t.height-4)) // without the header, the footer and the list's border
}

func (t *reposView) movePicker(delta int) {
	if p := t.picker; p != nil {
		p.index = max(0, min(p.index+delta, len(p.matches)-1))
		p.offset = clampOffset(p.offset, p.index, t.pickerHeight(), len(p.matches))
	}
}

func (t *reposView) handlePickerKey(msg tea.KeyPressMsg) tea.Cmd {
	if t.picker.searching {
		return t.handleSearchKey(msg)
	}
	switch msg.String() {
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
		return t.pickSelected()
	case "/":
		t.picker.searching = true
		t.narrowPicker(t.shown)
		return t.picker.search.Focus()
	case "esc", "r", "q", "ctrl+c":
		t.picker = nil
	}
	return nil
}

// handleSearchKey handles a key while the user types: text, but for the few that move the selection or end the search.
func (t *reposView) handleSearchKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "up":
		t.movePicker(-1)
	case "down":
		t.movePicker(1)
	case "pgup":
		t.movePicker(-t.pickerHeight())
	case "pgdown":
		t.movePicker(t.pickerHeight())
	case "enter":
		return t.pickSelected()
	case "esc":
		selected, ok := t.picker.selected()
		if !ok {
			selected = t.shown
		}
		t.picker.searching = false
		t.picker.search.Blur()
		t.picker.search.Reset()
		t.narrowPicker(selected)
	case "ctrl+c":
		t.picker = nil
	default:
		return t.updateSearch(msg)
	}
	return nil
}

// updateSearch passes a message on to the search input, and narrows the list if that changes the text.
func (t *reposView) updateSearch(msg tea.Msg) tea.Cmd {
	p := t.picker
	before := p.search.Value()
	var cmd tea.Cmd
	p.search, cmd = p.search.Update(msg)
	switch typed := p.search.Value(); {
	case typed == before:
	case strings.TrimSpace(typed) == "":
		t.narrowPicker(t.shown)
	default:
		t.narrowPicker(-1)
	}
	return cmd
}

func (t *reposView) pickSelected() tea.Cmd {
	if repo, ok := t.picker.selected(); ok {
		return t.pick(repo)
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
		if i := t.picker.offset + row; i < len(t.picker.matches) {
			return t.pick(t.picker.matches[i])
		}
	case m.X >= width || m.Y == 0 || row > t.pickerHeight():
		t.picker = nil
	}
	return nil
}

const noRepoMatches = "   No repository matches"

func (t *reposView) pickerTitle() string {
	if strings.TrimSpace(t.picker.search.Value()) == "" {
		return fmt.Sprintf("Repositories · %d", len(t.repos))
	}
	return narrowedTitle(len(t.picker.matches), len(t.repos))
}

func narrowedTitle(matches, repos int) string {
	return fmt.Sprintf("Repositories · %d of %d", matches, repos)
}

// pickerWidth fits the longest repository, border included, as far as the window has room. It doesn't depend on what
// is typed, so that the list doesn't jump from side to side.
func (t *reposView) pickerWidth() int {
	n := len(t.repos)
	width := ansi.StringWidth(narrowedTitle(n, n)) + 5 // the corners, the spaces around the title and a bit of border
	width = max(width, ansi.StringWidth(noRepoMatches)+3)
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
	if selected, ok := t.picker.selected(); ok && i == selected {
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
	if len(t.picker.matches) == 0 {
		rows = append(rows, styleFaint.Render(noRepoMatches))
	} else {
		for _, repo := range t.picker.matches[t.picker.offset:][:t.pickerHeight()] {
			rows = append(rows, t.pickerRow(repo))
		}
	}
	drawn := box(t.pickerTitle(), rows, t.pickerWidth(), len(rows)+2, true)
	lines := strings.Split(content, "\n")
	last := len(lines) - 1
	body := drawOver(strings.Join(lines[1:last], "\n"), drawn, 0, 0, t.width, t.height-2)
	footer := styleFaint.Render(" ↑↓ select · / search · enter show · esc close")
	if t.picker.searching {
		setInputWidth(&t.picker.search, max(10, t.width-4))
		footer = t.picker.search.View()
	}
	return lines[0] + "\n" + body + "\n" + fit(footer, t.width)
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
