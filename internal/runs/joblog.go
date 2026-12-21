package runs

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// jobLog is a job's log, split into the job's steps.
type jobLog struct {
	steps []stepLog
}

type stepLog struct {
	step  github.Step
	lines []logLine
	// truncated is set when the step logged more than maxStepLines lines, or a line longer than maxLineBytes.
	truncated bool
}

type logLine struct {
	time time.Time // when the line was logged, zero if it has no timestamp
	text string    // the line without its timestamp; its only escape sequences are colours, reset at its end
}

const (
	// maxStepLines bounds the lines kept for a step: past that, the step's log is shown as a link to GitHub.
	maxStepLines = 100_000
	// maxLineBytes bounds the length of a line: minified files and progress output can make huge ones.
	maxLineBytes = 10_000
	// timestampLen is the length of the timestamp GitHub puts at the start of each line, with the space after it:
	// 2026-12-19T21:20:07.1234567Z.
	timestampLen = 29
)

// parseJobLog reads a job's raw log and splits it into j's steps. The log is one stream of timestamped lines;
// GitHub doesn't say where a step starts, so a line that may start a step (a group, or the post-job cleanup) is
// matched by its time against the times of the steps. A read error is returned as is,
// so a truncated log is never shown as if it were complete.
func parseJobLog(r io.Reader, j github.Job) (*jobLog, error) {
	steps := j.Steps
	if len(steps) == 0 {
		steps = []github.Step{{Number: 1, Name: j.Name, Status: j.Status, Conclusion: j.Conclusion}}
	}
	byNumber := make(map[int]int, len(steps)) // step number -> index in steps
	last := 0
	for i, s := range steps {
		byNumber[s.Number] = i
		last = max(last, s.Number)
	}
	log := &jobLog{steps: make([]stepLog, len(steps))}
	for i, s := range steps {
		log.steps[i].step = s
	}

	current := steps[0].Number
	reader := bufio.NewReaderSize(r, 64*1024)
	for first := true; ; first = false {
		line, err := readLine(reader)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if line == "" && errors.Is(err, io.EOF) {
			break
		}
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		t, text := splitTimestamp(line)
		if !t.IsZero() && (strings.Contains(text, "##[group]") || strings.Contains(text, "Post job cleanup") ||
			strings.Contains(text, "Cleaning up orphan processes")) {
			current = stepAt(steps, byNumber, last, current, t)
		}
		sl := &log.steps[byNumber[current]]
		if len(sl.lines) >= maxStepLines {
			sl.truncated = true
		} else {
			if len(text) > maxLineBytes {
				text, _ = truncateUTF8(text, maxLineBytes)
				text, sl.truncated = text+" …", true
			}
			sl.lines = append(sl.lines, logLine{time: t, text: sanitizeLogText(text)})
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	return log, nil
}

// readLine reads a line without its line ending. A line longer than the reader's buffer is still read whole.
func readLine(r *bufio.Reader) (string, error) {
	var b strings.Builder
	for {
		chunk, isPrefix, err := r.ReadLine()
		if b.Len() < maxLineBytes+utf8.UTFMax {
			b.Write(chunk)
		}
		if err != nil || !isPrefix {
			return b.String(), err
		}
	}
}

// stepAt returns the step a line logged at t, which may start a step, belongs to: current, unless current
// completed before t, in which case the next step that wasn't skipped.
func stepAt(steps []github.Step, byNumber map[int]int, last, current int, t time.Time) int {
	if i, ok := byNumber[current]; ok {
		s := steps[i]
		if s.StartedAt.After(t) || s.CompletedAt.IsZero() || !s.CompletedAt.Before(t) {
			return current
		}
	}
	for n := current + 1; n < last; n++ {
		if i, ok := byNumber[n]; ok && steps[i].Conclusion != "skipped" {
			return n
		}
	}
	return last
}

// splitTimestamp splits GitHub's timestamp off a log line. It returns the zero time and the line as is when the
// line doesn't start with one.
func splitTimestamp(line string) (time.Time, string) {
	if len(line) < timestampLen || line[4] != '-' || line[10] != 'T' || line[timestampLen-2] != 'Z' ||
		line[timestampLen-1] != ' ' {
		return time.Time{}, line
	}
	t, err := time.Parse(time.RFC3339Nano, line[:timestampLen-1])
	if err != nil {
		return time.Time{}, line
	}
	return t, line[timestampLen:]
}

func truncateUTF8(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n], true
}

// sanitizeLogText makes a log line safe to draw in the terminal: it keeps the colour codes (SGR sequences) and
// drops every other escape sequence and control character, which could move the cursor or clear the screen.
// Like a terminal, it keeps what follows the last carriage return, which progress bars use to redraw a line.
// Tabs become spaces, and a line that sets a colour resets it at its end.
func sanitizeLogText(s string) string {
	s = strings.TrimSuffix(s, "\r")
	if i := strings.LastIndexByte(s, '\r'); i >= 0 {
		s = s[i+1:]
	}
	var b strings.Builder
	b.Grow(len(s))
	colored, col := false, 0
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == 0x1b:
			n, sgr := escapeSequenceLen(s[i:])
			if sgr {
				b.WriteString(s[i : i+n])
				colored = true
			}
			i += n
		case c == '\t':
			spaces := 8 - col%8
			b.WriteString(strings.Repeat(" ", spaces))
			col += spaces
			i++
		case c < 0x20 || c == 0x7f:
			i++
		default:
			r, size := utf8.DecodeRuneInString(s[i:])
			switch {
			case r == utf8.RuneError && size == 1:
				b.WriteRune(utf8.RuneError)
				col++
			case r >= 0x80 && r <= 0x9f: // C1 control characters
			default:
				b.WriteString(s[i : i+size])
				col++
			}
			i += size
		}
	}
	if colored {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

// escapeSequenceLen returns the length of the escape sequence s starts with (s[0] is ESC), and whether it is an
// SGR sequence: colours and text attributes, the only kind worth keeping.
func escapeSequenceLen(s string) (n int, sgr bool) {
	if len(s) < 2 {
		return len(s), false
	}
	switch s[1] {
	case '[': // CSI: parameter and intermediate bytes, then a final byte
		for j := 2; j < len(s); j++ {
			switch c := s[j]; {
			case c >= 0x40 && c <= 0x7e:
				return j + 1, c == 'm' && strings.Trim(s[2:j], "0123456789;:") == ""
			case c < 0x20 || c > 0x3f:
				return j, false // not a valid CSI sequence: drop what was read so far
			}
		}
		return len(s), false
	case ']', 'P', 'X', '^', '_': // OSC, DCS, SOS, PM, APC: a string ended by BEL or ST (ESC \)
		for j := 2; j < len(s); j++ {
			if s[j] == 0x07 {
				return j + 1, false
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2, false
			}
		}
		return len(s), false
	default:
		return 2, false
	}
}
