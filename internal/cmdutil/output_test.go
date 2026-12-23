package cmdutil

import "testing"

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"Fix the build":                   "Fix the build",
		"Ünïcödé ✓ 日本":                    "Ünïcödé ✓ 日本",
		"a\x1b[31mred\x1b[0m\x1b[2Jb":     "aredb",
		"a\x1b]0;title\ab\rc\td\ne\u009b": "abcde",
	} {
		if got := Printable(in); got != want {
			t.Errorf("Printable(%q) = %q, want %q", in, got, want)
		}
	}
	if got := PrintableLines("a\x1b[2J\nb\r\n"); got != "a\nb\n" {
		t.Errorf("PrintableLines: %q", got)
	}
}
