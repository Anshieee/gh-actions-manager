package runs

import (
	"sort"
	"strings"

	"charm.land/bubbles/v2/viewport"
	"github.com/charmbracelet/x/ansi"
)

// textPane is a text the log pane shows, a log or a workflow file: where it is scrolled to, and its search.
type textPane struct {
	viewport viewport.Model
	lines    []string
	gutter   int // the width of the line numbers, 0 without them

	query    string
	matches  []int // indexes of the lines matching query
	lastJump jump
}

// jump is where the last jump to an error or a search match took the pane.
type jump struct {
	what   string // "error", "match"
	index  int
	offset int // the pane's offset right after the jump
}

func newTextPane() textPane {
	view := viewport.New()
	view.FillHeight = true
	view.SetHorizontalStep(8)
	return textPane{viewport: view}
}

// setLines replaces the text. With keepOffset, the pane stays where it was scrolled to.
func (p *textPane) setLines(keepOffset bool) {
	offset, x := p.viewport.YOffset(), p.viewport.XOffset()
	p.viewport.SetContentLines(p.lines)
	if keepOffset {
		p.viewport.SetYOffset(offset)
		p.viewport.SetXOffset(x)
	} else {
		p.viewport.GotoTop()
		p.viewport.SetXOffset(0)
	}
	p.lastJump = jump{}
}

func (p *textPane) clearSearch() {
	p.query, p.matches, p.lastJump = "", nil, jump{}
}

// highlight marks the matches of the search in a line about to be added to the text.
func (p *textPane) highlight(line string) string {
	if p.query == "" {
		return line
	}
	line, matched := highlight(line, p.query)
	if matched {
		p.matches = append(p.matches, len(p.lines))
	}
	return line
}

// jumpTo scrolls to the next (delta 1) or previous (-1) of lines, sorted: after the last one jumped to if the pane
// hasn't moved since, else from the top of the pane. It returns the index of the line jumped to, false without lines.
func (p *textPane) jumpTo(lines []int, delta int, what string) (int, bool) {
	n := len(lines)
	if n == 0 {
		return 0, false
	}
	var next int
	if p.lastJump.what == what && p.lastJump.offset == p.viewport.YOffset() && p.lastJump.index < n {
		next = p.lastJump.index + delta
	} else {
		next = sort.SearchInts(lines, p.lineAtTop())
		if delta < 0 {
			next--
		}
	}
	next = (next%n + n) % n
	p.scrollToLine(lines[next], 1)
	p.lastJump = jump{what: what, index: next, offset: p.viewport.YOffset()}
	return next, true
}

// jumpToTitle scrolls to the next or previous of titles, sorted, and stops at the last and the first.
func (p *textPane) jumpToTitle(titles []int, delta int) {
	if len(titles) == 0 {
		return
	}
	top := p.lineAtTop()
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
	p.scrollToLine(target, 0)
}

// contextLines is how many lines are kept above a line jumped to, as context.
const contextLines = 3

// scrollToLine scrolls the pane so that line is at its top, or context lines below it.
func (p *textPane) scrollToLine(line, context int) {
	if context > 0 {
		context = min(contextLines, p.viewport.Height()/3)
	}
	p.viewport.SetYOffset(p.visualLine(max(0, line-context)))
}

// rows returns how many rows of the pane a line takes when long lines are wrapped.
func (p *textPane) rows(line string) int {
	width := max(1, p.viewport.Width()-p.gutter)
	return max(1, (ansi.StringWidth(line)+width-1)/width)
}

// visualLine returns the row of the pane's content a line of the text starts on, which differs from its index when
// long lines are wrapped.
func (p *textPane) visualLine(line int) int {
	if !p.viewport.SoftWrap {
		return line
	}
	row := 0
	for _, l := range p.lines[:min(line, len(p.lines))] {
		row += p.rows(l)
	}
	return row
}

// lineAtTop returns the index of the line at the top of the pane.
func (p *textPane) lineAtTop() int {
	offset := p.viewport.YOffset()
	if !p.viewport.SoftWrap {
		return offset
	}
	row := 0
	for i, l := range p.lines {
		row += p.rows(l)
		if row > offset {
			return i
		}
	}
	return len(p.lines)
}

// padForGutter lengthens the longest line by the width of the line numbers: the viewport doesn't count them when it
// limits scrolling sideways, so the end of that line would stay out of reach.
func (p *textPane) padForGutter() {
	longest := -1
	for i, l := range p.lines {
		if longest < 0 || ansi.StringWidth(l) > ansi.StringWidth(p.lines[longest]) {
			longest = i
		}
	}
	if longest >= 0 && !p.viewport.SoftWrap {
		p.lines[longest] += strings.Repeat(" ", p.gutter)
	}
}
