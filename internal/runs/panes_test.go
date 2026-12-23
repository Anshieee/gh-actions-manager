package runs

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestPaneNumbersInTitles(t *testing.T) {
	screen := newTestView(t, newTestRunsAPI(), 140, 30).screen()
	for _, want := range []string{"[1] Runs · 2", "[2] Jobs · CI #12", "[3] Log · test"} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}
	// A title cut to fit keeps its number.
	if screen := newTestView(t, newTestRunsAPI(), 14, 30).screen(); !strings.Contains(screen, "[2] Jobs") {
		t.Errorf("a narrow window lost the pane's number:\n%s", screen)
	}
}

func TestDigitsFocusPanes(t *testing.T) {
	for _, from := range []string{"1", "2", "3"} {
		for i, to := range []string{"1", "2", "3"} {
			t.Run(from+" to "+to, func(t *testing.T) {
				tv := newTestView(t, newTestRunsAPI(), 140, 30)
				tv.press(from, to)
				if tv.focus != pane(i) {
					t.Errorf("focus = %d, want %d", tv.focus, i)
				}
			})
		}
	}
}

func TestDigitsMoveTheZoom(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	tv.press("z", "3")
	if l := tv.layout(); !tv.zoomed || l.log.w != 140 || l.runs.h != 0 {
		t.Errorf("zoomed %v, layout %+v", tv.zoomed, tv.layout())
	}
	if screen := tv.screen(); !strings.Contains(screen, "FAIL: TestX") {
		t.Errorf("the zoomed log is empty:\n%s", screen)
	}
}

func TestDigitsOnAShortWindow(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 100, 9)
	for key, want := range map[string]string{"2": "[2] Jobs", "3": "Process completed", "1": "[1] Runs"} {
		tv.press(key)
		if screen := tv.screen(); !strings.Contains(screen, want) {
			t.Errorf("after %s the screen lacks %q:\n%s", key, want, screen)
		}
	}
}

func TestDigitsAreTextInTheSearch(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	tv.press("3", "/")
	tv.typeText("12")
	if tv.search.Value() != "12" || tv.focus != paneLog {
		t.Errorf("search %q, focus %d", tv.search.Value(), tv.focus)
	}
}

func TestDigitsDoNothingOnTheKeysScreen(t *testing.T) {
	tv := newTestView(t, newTestRunsAPI(), 140, 30)
	tv.press("?", "3")
	if tv.focus != paneRuns || !tv.help {
		t.Errorf("focus %d, help %v", tv.focus, tv.help)
	}
}

func TestKeysScreenShowsEveryKey(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {140, 40}, {80, 24}, {60, 12}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			tv := newTestView(t, newTestRunsAPI(), size[0], size[1])
			tv.press("?")
			seen := tv.screen()
			for range 80 {
				tv.press("down")
				seen += tv.screen()
			}
			for _, want := range []string{"1 2 3", "Mouse", "shift+drag    ", "wheel"} {
				if !strings.Contains(seen, want) {
					t.Errorf("the keys never show %q", want)
				}
			}
			tv.press("?", "?")
			if tv.helpOffset != 0 {
				t.Errorf("the keys opened again at line %d", tv.helpOffset)
			}
		})
	}
	tv := newTestView(t, newTestRunsAPI(), 80, 24)
	tv.press("?")
	tv.wheel(5, 5, tea.MouseWheelDown)
	if tv.helpOffset == 0 {
		t.Error("the wheel should scroll the keys")
	}
}

func TestHintsFit(t *testing.T) {
	for _, width := range []int{200, 100, 80, 60} {
		tv := newTestView(t, newTestRunsAPI(), width, 30)
		for _, key := range []string{"1", "2", "3"} {
			tv.press(key)
			footer := strings.TrimSpace(ansi.Strip(tv.renderFooter()))
			if !strings.HasSuffix(footer, "? keys · q quit") || strings.Contains(footer, "…") {
				t.Errorf("width %d, pane %s: footer %q", width, key, footer)
			}
			if width >= 100 && !strings.Contains(footer, "tab 1-3 pane") {
				t.Errorf("width %d, pane %s: footer %q doesn't mention the digits", width, key, footer)
			}
		}
	}
}
