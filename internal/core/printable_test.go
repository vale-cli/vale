package core

import (
	"strings"
	"testing"
)

func TestPrintable(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"plain text, naïve — 日本語 🙂", "plain text, naïve — 日本語 🙂"},
		{"tab\tand\r\nlines\n", "tab\tand\r\nlines\n"},
		{"a\x1b[2J\x1b[31mb\x1b[0m", `a\x1b[2J\x1b[31mb\x1b[0m`},
		{"bell\x07 null\x00 del\x7f", `bell\x07 null\x00 del\x7f`},
		{"c1 \u009b31m next\u0085", `c1 \u009b31m next\u0085`},
		{"raw \x9b31m", `raw \x9b31m`},
		{"latin-1 caf\xe9", "latin-1 caf\xe9"},
		{"\x1b", `\x1b`},
	} {
		if got := Printable(c.in); got != c.want {
			t.Errorf("Printable(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Nothing Printable returns has a control character left in it.
func TestPrintableLeavesNoControls(t *testing.T) {
	var all strings.Builder
	for r := rune(0); r < 0x120; r++ {
		all.WriteRune(r)
	}
	for b := 0x80; b < 0x100; b++ {
		all.WriteByte(byte(b))
		all.WriteByte('x')
	}
	for _, r := range Printable(all.String()) {
		if isControl(r) {
			t.Fatalf("kept %U", r)
		}
	}
	out := Printable(all.String())
	for i := 0; i < len(out); i++ {
		if out[i] >= 0x80 && out[i] < 0xA0 && (i == 0 || out[i-1] < 0xC2) {
			t.Fatalf("kept the byte %#x", out[i])
		}
	}
}

func BenchmarkPrintablePlain(b *testing.B) {
	s := strings.Repeat("Use 'the' instead of 'teh' in naïve text. ", 4)
	for b.Loop() {
		Printable(s)
	}
}
