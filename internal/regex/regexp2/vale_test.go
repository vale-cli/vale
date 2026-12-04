package regexp2

import (
	"reflect"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/regex/regexp2/syntax"
)

// A pattern that opens with `^` finds what it did when it was tried at
// every character, and is known to open with one through a choice.
func TestLeadsWithBol(t *testing.T) {
	cases := []struct {
		expr, text string
		leads      bool
		want       [][]int
	}{
		{`(?m)^[ \t]*\*(?= )`, "* a\n  * b\nc * d\n* e", true, [][]int{{0, 1}, {4, 7}, {16, 17}}},
		{`(?m)(?:(?<a>^-)|(?<b>^\+))`, "- a\nb - c\n+ d\n\n-", true, [][]int{{0, 1}, {10, 11}, {15, 16}}},
		{`(?m)^`, "a\nb\n", true, [][]int{{0, 0}, {2, 2}, {4, 4}}},
		{`(?m)(?=x)^x+`, "xx\nax\nx", true, [][]int{{0, 2}, {6, 7}}},
		{`(?m)^a|b`, "ab\nba", false, [][]int{{0, 1}, {1, 2}, {3, 4}}},
		{`(?m)(?:^a)*c`, "ac\nbc", false, [][]int{{0, 2}, {4, 5}}},
		{`^a`, "a\na", false, [][]int{{0, 1}}},
		{`(?m)^é+$`, "é\naé\néé", true, [][]int{{0, 1}, {5, 7}}},
	}
	for _, c := range cases {
		re := MustCompile(c.expr, RE2)
		if re.code.LeadsWithBol != c.leads {
			t.Errorf("%q: opens with a line's start: %v, want %v", c.expr, re.code.LeadsWithBol, c.leads)
		}
		var got [][]int
		m, err := re.FindStringMatch(c.text)
		for m != nil && err == nil {
			got = append(got, []int{m.RuneIndex, m.RuneIndex + m.RuneLength})
			m, err = re.FindNextMatch(m)
		}
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q in %q: got %v, want %v", c.expr, c.text, got, c.want)
		}
	}
}

// A pattern each branch of which opens with the start of the text is
// tried there alone, and finds what it did.
func TestBeginningThroughChoice(t *testing.T) {
	cases := []struct {
		expr, text string
		anchored   bool
		want       bool
	}{
		{`^a|^b`, "b", true, true},
		{`^a|^b`, "cb", true, false},
		{`(?:^ {0,3}\[x\]:|^(\*)b\1$)`, "*b*", true, true},
		{`(?:^ {0,3}\[x\]:|^(\*)b\1$)`, "a *b*", true, false},
		{`^a|b`, "cb", false, true},
		{`\Aa|\Ab`, "ab", true, true},
	}
	for _, c := range cases {
		re := MustCompile(c.expr, RE2)
		if got := re.code.Anchors&syntax.AnchorBeginning != 0; got != c.anchored {
			t.Errorf("%q: opens with the start of the text: %v, want %v", c.expr, got, c.anchored)
		}
		got, err := re.MatchString(c.text)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%q in %q: got %v, want %v", c.expr, c.text, got, c.want)
		}
	}
}

// A long text's runes are the same slice the second time, and a text of
// the same length somewhere else is spelled out on its own.
func TestRunesAreKept(t *testing.T) {
	a := strings.Repeat("née ", 400)
	b := strings.Repeat("nee ", 500)
	ra := Runes(a)
	if again := Runes(a); &again[0] != &ra[0] {
		t.Error("a kept text gave other runes")
	}
	if string(ra) != a || string(Runes(b)) != b || string(Runes(a)) != a {
		t.Fatal("the runes are not the text's")
	}
	c := strings.Clone(a)
	if string(Runes(c)) != c {
		t.Error("a copy gave runes that are not its own")
	}
	if short := Runes("abc"); string(short) != "abc" {
		t.Error("a short text was misread")
	}
}

// A pattern is known to match within a line only when nothing in it that
// takes a character takes a newline.
func TestOneLine(t *testing.T) {
	for expr, want := range map[string]bool{
		`https?://\w(?:[^\s<>()]|\([^\s<>()]*\))*(?<!<[A-Za-z][^<>\n]*>[^<\n]*)`: true,
		`(?m)^#+[ \t]+.*$`: true,
		`(?>[a-z]+)@\w+`:   true,
		`a(?=\n)b`:         true,
		`www\.\w[^<>]*`:    false,
		`a\s+b`:            false,
		`(?s)a.b`:          false,
		`a\nb`:             false,
		`a|b\n`:            false,
		`(a)\1`:            false,
		`[\s\S]*?x`:        false,
		`(?:[^\n]|\\\n)+`:  false,
	} {
		if got := MustCompile(expr, RE2).OneLine(); got != want {
			t.Errorf("%s: got %v, want %v", expr, got, want)
		}
	}
}
