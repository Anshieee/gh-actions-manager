package runs

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// window is a form drawn over the panes, which has the keyboard until it closes.
type window interface {
	title() string
	form() *form // nil while there is none
	// notice is what shows in place of the form or under it, such as an error; "" for nothing.
	notice() string
	keys() []string // the hints at the bottom
	handleKey(msg tea.KeyPressMsg) tea.Cmd
	update(msg tea.Msg) tea.Cmd // any other message for the field with the cursor, such as pasted text
}

// windowWidth is the width of a window, on a screen wide enough for it.
const windowWidth = 66

// drawWindow draws w over the middle of the body, or in its place if it is too small.
func drawWindow(w window, body string, width, height int) string {
	boxWidth := windowWidth
	if width < windowWidth+4 {
		boxWidth = width
	}
	inner := max(1, boxWidth-2)

	var lines []string
	from, to := 0, 0
	if f := w.form(); f != nil {
		lines, from, to = f.lines(inner)
	}
	var bottom []string
	if notice := w.notice(); notice != "" {
		bottom = append(bottom, "")
		for _, line := range strings.Split(ansi.Wrap(notice, max(1, inner-4), ""), "\n") {
			bottom = append(bottom, "  "+line)
		}
	}
	bottom = append(bottom, "")
	for _, line := range wrapHints(w.keys(), inner-4) {
		bottom = append(bottom, "  "+styleFaint.Render(line))
	}

	boxHeight := len(lines) + len(bottom) + 2
	if boxHeight > height {
		// The field with the cursor stays in sight, then what is said at the bottom.
		room := max(to-from, height-2-len(bottom), 1)
		first := min(max(0, to-room), from)
		lines = lines[first:min(first+room, len(lines))]
		boxHeight = height
	}
	drawn := box(w.title(), append(lines, bottom...), boxWidth, boxHeight, true)
	if boxWidth == width && boxHeight == height {
		return drawn
	}
	return drawOver(body, drawn, (width-boxWidth)/2, (height-boxHeight)/2, width, height)
}

// drawOver draws a box over the body, which is width×height cells, with its top-left corner at (x, y).
func drawOver(body, drawn string, x, y, width, height int) string {
	canvas := lipgloss.NewCompositor(lipgloss.NewLayer(body), lipgloss.NewLayer(drawn).X(x).Y(y).Z(1)).Render()
	// The canvas trims the ends of the lines.
	out := strings.Split(canvas, "\n")
	for len(out) < height {
		out = append(out, "")
	}
	for i := range out {
		out[i] = fit(out[i], width)
	}
	return strings.Join(out[:height], "\n")
}

// wrapHints joins hints in as few lines as fit width.
func wrapHints(hints []string, width int) []string {
	var lines []string
	for _, h := range hints {
		if n := len(lines); n > 0 && ansi.StringWidth(lines[n-1]+" · "+h) <= width {
			lines[n-1] += " · " + h
		} else {
			lines = append(lines, h)
		}
	}
	return lines
}
