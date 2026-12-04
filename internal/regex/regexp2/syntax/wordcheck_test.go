package syntax

import (
	"testing"
	"unicode"
)

// oldIsWordChar is the implementation this replaced, kept to prove the new one
// answers identically for every rune.
func oldIsWordChar(r rune) bool {
	return unicode.In(r,
		unicode.Categories["L"], unicode.Categories["Mn"],
		unicode.Categories["Nd"], unicode.Categories["Pc"]) || r == '‍' || r == '‌'
}

func TestIsWordCharMatchesOld(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if got, want := IsWordChar(r), oldIsWordChar(r); got != want {
			t.Fatalf("IsWordChar(%U) = %v, want %v", r, got, want)
		}
	}
}

func BenchmarkIsWordChar(b *testing.B) {
	for i := 0; i < b.N; i++ {
		for _, r := range "The quick brown fox jumps over the lazy dog, 42 times." {
			if IsWordChar(r) {
				continue
			}
		}
	}
}
