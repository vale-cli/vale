package syntax

import (
	"slices"
	"testing"
	"unicode"
)

// A class that already spans its case partners gains nothing from folding,
// and a class that does not still gains them all.
func TestCaseEquivalencesKeepMembership(t *testing.T) {
	spanning := &CharSet{ranges: []SingleRange{{First: 0, Last: 0x10FFFF}}}
	spanning.addCaseEquivalences()
	if len(spanning.ranges) != 1 {
		t.Errorf("a class spanning Unicode grew to %d ranges", len(spanning.ranges))
	}

	partial := &CharSet{ranges: []SingleRange{{First: 'a', Last: 'z'}, {First: 'à', Last: 'ÿ'}}}
	partial.addCaseEquivalences()
	for _, r := range []rune{'A', 'Z', 'À', 'Ÿ', 'K', 'ſ'} { // Kelvin sign and long s fold to k and s
		if !partial.CharIn(r) {
			t.Errorf("%q is missing after folding", r)
		}
	}
}

// The fold table is built from Unicode's case table rather than by scanning
// every rune; a scan finds the same runes and the same orbits.
func TestFoldTableMatchesScan(t *testing.T) {
	got := folds()
	i := 0
	for ch := rune(0); ch <= unicode.MaxRune; ch++ {
		if unicode.SimpleFold(ch) == ch {
			continue
		}
		if i >= len(got.runes) || got.runes[i] != ch {
			t.Fatalf("rune %U folds but is missing from the table at %d", ch, i)
		}
		if want := tryFindCaseEquivalences(ch); !slices.Equal(got.orbits[i], want) {
			t.Fatalf("%U: orbit %U, want %U", ch, got.orbits[i], want)
		}
		i++
	}
	if i != len(got.runes) {
		t.Errorf("the table holds %d runes, a scan finds %d", len(got.runes), i)
	}
}

// A case-insensitive ASCII letter gets the set the general path builds, and
// one of its own: the tree is reduced in place.
func TestCaseSetMatchesGeneralPath(t *testing.T) {
	for ch := rune(0); ch < 0x250; ch++ {
		want := &CharSet{}
		want.addChar(ch)
		want.addCaseEquivalences()

		got := caseSet(ch)
		if !slices.Equal(got.ranges, want.ranges) {
			t.Errorf("%U: ranges %v, want %v", ch, got.ranges, want.ranges)
		}
		got.addChar('!')
		if again := caseSet(ch); !slices.Equal(again.ranges, want.ranges) {
			t.Fatalf("%U: editing one set changed the next: %v", ch, again.ranges)
		}
	}
}
