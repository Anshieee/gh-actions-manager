package cmdutil

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// ANSI SGR codes.
const (
	Bold       = "1"
	Red        = "31"
	Green      = "32"
	Yellow     = "33"
	Cyan       = "36"
	Gray       = "90"
	BrightBlue = "94"
	BrightCyan = "96"
)

// Styler colors text with ANSI codes when enabled.
type Styler bool

func (s Styler) Style(text string, codes ...string) string {
	if !s || len(codes) == 0 {
		return text
	}
	return "\x1b[" + strings.Join(codes, ";") + "m" + text + "\x1b[0m"
}

// Printable drops the escape sequences and control characters of a text that others wrote, such as a remote
// repository's workflow names or a pull request's title: they could do anything to the terminal it is printed on.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, ansi.Strip(s))
}

// PrintableLines is Printable for a text of several lines, such as an error, which it keeps apart.
func PrintableLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = Printable(line)
	}
	return strings.Join(lines, "\n")
}

type logLevel int

const (
	levelDebug logLevel = iota
	levelInfo
	levelWarn
	levelError
)

// Logger writes leveled diagnostics to stderr. It is safe for concurrent use.
type Logger struct {
	mu    sync.Mutex
	w     io.Writer
	level logLevel
	color Styler
}

// NewLogger returns a logger of warnings and errors to w.
func NewLogger(w io.Writer, color Styler) *Logger {
	return &Logger{w: w, level: levelWarn, color: color}
}

// SetVerbosity shows the info messages from 1 on, and the debug messages from 2 on.
func (l *Logger) SetVerbosity(v int) {
	switch {
	case v >= 2:
		l.level = levelDebug
	case v == 1:
		l.level = levelInfo
	}
}

func (l *Logger) logf(level logLevel, format string, args ...any) {
	if level < l.level {
		return
	}
	var label string
	switch level {
	case levelDebug:
		label = l.color.Style("DEBUG", Gray)
	case levelInfo:
		label = l.color.Style("INFO", Cyan)
	case levelWarn:
		label = l.color.Style("WARNING", Yellow)
	default:
		label = l.color.Style("ERROR", Red)
	}
	msg := PrintableLines(fmt.Sprintf(format, args...))
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(l.w, "%s %s\n", label, msg)
}

func (l *Logger) Debugf(format string, args ...any) { l.logf(levelDebug, format, args...) }
func (l *Logger) Infof(format string, args ...any)  { l.logf(levelInfo, format, args...) }
func (l *Logger) Warnf(format string, args ...any)  { l.logf(levelWarn, format, args...) }
