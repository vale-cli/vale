package syntax

import (
	"testing"
	"unicode/utf8"
)

// foldTableRanges is the path addCaseEquivalences takes for anything that is
// not wholly ASCII, kept here so the ASCII shortcut is checked against the
// table rather than against an assumption about which letters fold where.
func foldTableRanges(first, last rune) []SingleRange {
	c := &CharSet{ranges: []SingleRange{{First: first, Last: last}}}

	for _, orbit := range foldableIn(first, last) {
		for _, eq := range orbit {
			c.ranges = append(c.ranges, SingleRange{First: eq, Last: eq})
		}
	}
	c.canonicalize()

	return c.ranges
}

func TestASCIICaseEquivalencesMatchTheFoldTable(t *testing.T) {
	equal := func(a, b []SingleRange) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	for lo := rune(0); lo < utf8.RuneSelf; lo++ {
		for hi := lo; hi < utf8.RuneSelf; hi++ {
			got := &CharSet{ranges: []SingleRange{{First: lo, Last: hi}}}
			got.addCaseEquivalences()

			if want := foldTableRanges(lo, hi); !equal(got.ranges, want) {
				t.Fatalf("range %q-%q: got %v, fold table says %v", lo, hi, got.ranges, want)
			}
		}
	}
}

func BenchmarkAddCaseEquivalencesLiteral(b *testing.B) {
	// A literal compiles to one single-rune set per character, which is what a
	// style made of literal phrases spends its startup on.
	const word = "principally"

	b.ReportAllocs()
	for b.Loop() {
		for _, ch := range word {
			c := &CharSet{ranges: []SingleRange{{First: ch, Last: ch}}}
			c.addCaseEquivalences()
		}
	}
}
