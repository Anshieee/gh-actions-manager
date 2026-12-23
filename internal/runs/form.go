package runs

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type fieldKind int

const (
	fieldText fieldKind = iota
	fieldList
	fieldCheck
)

// choice is a value of a list field, and how the list shows it.
type choice struct{ value, label string }

// formField is a line of a form: a text, a list to choose from, or a checkbox.
type formField struct {
	name        string
	kind        fieldKind
	required    bool   // marked with a *
	description string // shown under the field
	loading     bool   // the choices are being loaded
	spaced      bool   // a blank line comes before
	initial     string // the value before the user changed it

	input   textinput.Model // of a text
	choices []choice        // of a list
	index   int             // the choice made
	checked bool            // of a checkbox
}

func newTextField(name, value string, suggestions []string) *formField {
	f := &formField{name: name, kind: fieldText, input: newTextInput("")}
	// ↓ and ↑ move between the fields.
	f.input.KeyMap.NextSuggestion.SetKeys("ctrl+n")
	f.input.KeyMap.PrevSuggestion.SetKeys("ctrl+p")
	f.input.ShowSuggestions = true
	f.input.SetSuggestions(suggestions)
	f.input.SetValue(value)
	f.input.CursorEnd()
	return f
}

func newListField(name, value string, choices []choice) *formField {
	f := &formField{name: name, kind: fieldList}
	f.setChoices(choices, value)
	return f
}

// setChoices replaces the choices of a list, and chooses value, or the first if it isn't one of them.
func (f *formField) setChoices(choices []choice, value string) {
	f.choices, f.index = choices, 0
	for i, c := range choices {
		if c.value == value {
			f.index = i
			return
		}
	}
}

// setValue sets what the user could have chosen or typed; a list keeps its choice if value isn't one of its own.
func (f *formField) setValue(value string) {
	switch f.kind {
	case fieldList:
		if i := slices.IndexFunc(f.choices, func(c choice) bool { return c.value == value }); i >= 0 {
			f.index = i
		}
	case fieldCheck:
		f.checked = value == "true"
	default:
		f.input.SetValue(value)
	}
}

func (f *formField) value() string {
	switch f.kind {
	case fieldList:
		if len(f.choices) == 0 {
			return ""
		}
		return f.choices[f.index].value
	case fieldCheck:
		if f.checked {
			return "true"
		}
		return "false"
	default:
		return f.input.Value()
	}
}

// form is a list of fields, one of which has the cursor.
type form struct {
	fields []*formField
	cursor int
}

func (f *form) current() *formField { return f.fields[f.cursor] }

// focus moves the cursor to a field.
func (f *form) focus(i int) tea.Cmd {
	n := len(f.fields)
	f.cursor = (i%n + n) % n
	var cmd tea.Cmd
	for i, field := range f.fields {
		if field.kind != fieldText {
			continue
		}
		if i == f.cursor {
			cmd = field.input.Focus()
		} else {
			field.input.Blur()
		}
	}
	return cmd
}

// handleKey moves between the fields, or changes the one with the cursor.
func (f *form) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	field := f.current()
	switch key := msg.String(); {
	case key == "up":
		return f.focus(f.cursor - 1)
	case key == "down":
		return f.focus(f.cursor + 1)
	case field.kind == fieldText:
		return f.update(msg)
	case field.kind == fieldCheck && key == "space":
		field.checked = !field.checked
	case field.kind == fieldList && len(field.choices) > 0 && (key == "left" || key == "right"):
		delta := 1
		if key == "left" {
			delta = len(field.choices) - 1
		}
		field.index = (field.index + delta) % len(field.choices)
	}
	return nil
}

// update passes a message on to the text field with the cursor, if it is one.
func (f *form) update(msg tea.Msg) tea.Cmd {
	field := f.current()
	if field.kind != fieldText {
		return nil
	}
	var cmd tea.Cmd
	field.input, cmd = field.input.Update(msg)
	return cmd
}

// lines renders the fields for a width. from and to are the lines of the field with the cursor.
func (f *form) lines(width int) (lines []string, from, to int) {
	nameWidth := 0
	for _, field := range f.fields {
		nameWidth = max(nameWidth, ansi.StringWidth(field.label()))
	}
	nameWidth = min(nameWidth, max(6, width/3))
	indent := strings.Repeat(" ", 2+nameWidth+2)
	valueWidth := max(1, width-len(indent)-1)
	for i, field := range f.fields {
		name := fit(field.label(), nameWidth)
		if field.spaced {
			lines = append(lines, "")
		}
		if i == f.cursor {
			from, name = len(lines), styleFocused.Render(name)
		}
		lines = append(lines, "  "+name+"  "+field.render(valueWidth, i == f.cursor))
		if field.description != "" {
			description := ansi.Truncate(firstLine(field.description), valueWidth, "…")
			lines = append(lines, indent+styleFaint.Render(description))
		}
		if i == f.cursor {
			to = len(lines)
		}
	}
	return lines, from, to
}

func (f *formField) label() string {
	if f.required {
		return f.name + "*"
	}
	return f.name
}

func (f *formField) render(width int, focused bool) string {
	switch f.kind {
	case fieldCheck:
		if f.checked {
			return "[x]"
		}
		return "[ ]"
	case fieldList:
		label, suffix := "", ""
		if len(f.choices) > 0 {
			label = f.choices[f.index].label
		}
		if f.loading {
			suffix = styleFaint.Render(" loading…")
		}
		return "◂ " + ansi.Truncate(label, max(1, width-4-ansi.StringWidth(suffix)), "…") + " ▸" + suffix
	}
	if !focused {
		return ansi.Truncate(f.input.Value(), width, "…")
	}
	setInputWidth(&f.input, max(1, width-1)) // the cursor takes a cell after the text
	return f.input.View()
}
