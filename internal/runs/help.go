package runs

import (
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type helpSection struct {
	title string
	keys  [][2]string // a key, and what it does
}

// helpColumns are the sections of the keys screen: in two columns on a wide window, one after the other otherwise.
func (v *runsView) helpColumns() [2][]helpSection {
	columns := [2][]helpSection{{
		{"Everywhere", [][2]string{
			{"tab, shift+tab", "next, previous pane"},
			{"1 2 3 4", "go to the runs, the jobs, the log, the artifacts"},
			{"v", "view the run's workflow file, or the log again"},
			{"y", "copy the selected run's URL to the clipboard"},
			{"a", "approve or reject the deployments the run waits for"},
			{"z", "zoom the pane in and out"},
			{"R", "refresh now (the view also refreshes by itself)"},
			{"q, ctrl+c", "quit"},
		}},
		{"Runs and jobs", [][2]string{
			{"↑ ↓, k j", "select"},
			{"pgup pgdn, g G", "page, first, last"},
			{"enter", "go to the jobs, or the log"},
			{"→ ←, l h, space", "show, hide a job's steps"},
			{"/", "filter the runs (in the runs pane)"},
			{"d", "run a workflow by hand (in the runs pane)"},
		}},
	}, {
		{"Log", [][2]string{
			{"↑ ↓, pgup pgdn, g G", "scroll"},
			{"← →", "scroll sideways"},
			{"[ ]", "previous, next step, or job of the workflow file"},
			{"e E", "next, previous error"},
			{"/, n N, esc", "search, next, previous match, clear"},
			{"t", "show the time of each line"},
			{"w", "wrap long lines"},
		}},
		{"Artifacts", [][2]string{
			{"enter", "download and unzip into ./NAME"},
		}},
		{"Mouse", [][2]string{
			{"click", "focus a pane, select what is under it"},
			{"click ▸ ▾", "show, hide a job's steps"},
			{"wheel", "select, scroll the log (shift: sideways)"},
			{"shift+drag", "select text (option+drag in iTerm2, Terminal)"},
		}},
	}}
	if v.oneOfSeveral {
		everywhere := &columns[0][0]
		everywhere.keys = slices.Insert(everywhere.keys, 2,
			[2]string{"r", "choose the repository (or click its name), / searches"},
			[2]string{"< >", "previous, next repository"})
	}
	return columns
}

// helpLines lays the keys out for a width, in two columns if they fit.
func (v *runsView) helpLines(width int) []string {
	columns := v.helpColumns()
	left, right := renderHelp(columns[0]), renderHelp(columns[1])
	leftWidth, rightWidth := maxWidth(left), maxWidth(right)
	if leftWidth+rightWidth > width {
		return renderHelp(slices.Concat(columns[0], columns[1]))
	}
	leftWidth += (width - leftWidth - rightWidth) / 2
	lines := make([]string, max(len(left), len(right)))
	for i := range lines {
		var l, r string
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		lines[i] = fit(l, leftWidth) + r
	}
	return lines
}

func renderHelp(sections []helpSection) []string {
	keyWidth := 0
	for _, s := range sections {
		for _, k := range s.keys {
			keyWidth = max(keyWidth, ansi.StringWidth(k[0]))
		}
	}
	var lines []string
	for i, s := range sections {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, " "+styleBold.Render(s.title))
		for _, k := range s.keys {
			lines = append(lines, "  "+k[0]+strings.Repeat(" ", keyWidth-ansi.StringWidth(k[0])+1)+k[1])
		}
	}
	return lines
}

func maxWidth(lines []string) int {
	width := 0
	for _, l := range lines {
		width = max(width, ansi.StringWidth(l))
	}
	return width
}

// helpHeight is how many lines the keys screen shows at once.
func (v *runsView) helpHeight() int { return max(1, v.height-4) }

func (v *runsView) scrollHelp(delta int) {
	last := max(0, len(v.helpLines(v.width-2))-v.helpHeight())
	v.helpOffset = min(max(v.helpOffset+delta, 0), last)
}

// visibleHelp returns the lines of the keys screen from the one scrolled to.
func (v *runsView) visibleHelp() []string {
	v.scrollHelp(0) // the window may have grown
	return v.helpLines(v.width - 2)[v.helpOffset:]
}

func (v *runsView) handleHelpKey(key string) {
	switch key {
	case "?", "esc":
		v.help = false
	case "up", "k":
		v.scrollHelp(-1)
	case "down", "j":
		v.scrollHelp(1)
	case "pgup", "b":
		v.scrollHelp(-v.helpHeight())
	case "pgdown", "f", "space":
		v.scrollHelp(v.helpHeight())
	}
}
