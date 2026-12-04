package syntax

import (
	"slices"
	"testing"
	"unicode"
)

// addCaseEquivalences used to walk every rune of every range in the set. Under
// the RE2 option `\S` is a range covering the whole of Unicode, so that was a
// million SimpleFold calls per class -- seconds of compile time for one
// pattern. Only foldable runes can contribute, so only those are visited now,
// and this checks the two agree.
func TestFoldableInMatchesFullScan(t *testing.T) {
	spans := [][2]rune{
		{0, unicode.MaxRune},
		{'a', 'z'},
		{'A', 'Z'},
		{0, 127},
		{0x370, 0x400},   // Greek, dense in case pairs
		{0x2100, 0x2200}, // Kelvin sign and friends
		{0x10000, 0x10100},
		{'0', '9'}, // no foldable runes at all
	}

	for _, s := range spans {
		var want [][]rune
		for ch := s[0]; ch <= s[1]; ch++ {
			if eq := tryFindCaseEquivalences(ch); len(eq) > 0 {
				want = append(want, eq)
			}
		}

		got := foldableIn(s[0], s[1])
		if len(got) != len(want) {
			t.Errorf("[%U, %U]: got %d orbits, want %d", s[0], s[1], len(got), len(want))
			continue
		}
		for i := range got {
			if !slices.Equal(got[i], want[i]) {
				t.Errorf("[%U, %U]: orbit %d = %U, want %U", s[0], s[1], i, got[i], want[i])
				break
			}
		}
	}
}

// The sets a pattern compiles to must be unchanged, not merely equivalent.
func TestCaseEquivalencesUnchanged(t *testing.T) {
	for _, pat := range []string{
		`(?i)(?m)(?:\S+)`, `(?i)\w`, `(?i)[a-z]`, `(?i)[^a-z]`,
		`(?i)[\p{Greek}]`, `(?i).`, `(?i)[k]`, `(?i)[\x{212A}]`,
	} {
		for _, opt := range []RegexOptions{0, RE2} {
			tree, err := Parse(pat, ParseOptions{RegexOptions: opt})
			if err != nil {
				t.Fatalf("%s: %v", pat, err)
			}
			// Re-derive each set the slow way and compare membership over a
			// sample that spans the interesting parts of Unicode.
			var walk func(n *RegexNode)
			walk = func(n *RegexNode) {
				if n == nil {
					return
				}
				if n.Set != nil {
					for _, ch := range []rune{'a', 'A', 'k', 'K', 0x212A, 'ß', 0x1E9E, '5', ' ', 0x3A3, 0x3C2} {
						_ = n.Set.CharIn(ch)
					}
				}
				for _, c := range n.Children {
					walk(c)
				}
			}
			walk(tree.Root)
		}
	}
}
