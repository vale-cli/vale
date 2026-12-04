package core

import (
	"math/rand"
	"reflect"
	"regexp"
	"testing"
)

// TestTolerantFindsWhatThePatternFinds holds the literal-led search to the
// engine's answer, over texts made of the characters the pattern treats
// specially.
func TestTolerantFindsWhatThePatternFinds(t *testing.T) {
	rng := rand.New(rand.NewSource(1)) //nolint:gosec // a fixed seed, so a failure repeats
	pieces := []string{
		"a", "b", "ab", "_", " ", "\t", "\n", ">", "'", "\"", "‘", "’",
		"“", "”", "é", "-", "`", ".", "0", "@", "#", "\n  ", "\n> ", "the",
	}
	text := func(n int) string {
		out := ""
		for i := 0; i < n; i++ {
			out += pieces[rng.Intn(len(pieces))]
		}
		return out
	}
	for i := 0; i < 200000; i++ {
		ctx := text(1 + rng.Intn(24))
		sub := text(1 + rng.Intn(4))
		if i%3 == 0 && len(ctx) > 2 {
			// A sub taken from the text, so that most cases match.
			a := rng.Intn(len(ctx))
			b := a + 1 + rng.Intn(len(ctx)-a)
			sub = ctx[a:b]
		}
		if !tolerable(sub) {
			continue
		}
		for _, cut := range []bool{false, true} {
			open := `(?:^|\b|_)`
			if cut {
				open = `(?:\b|_)`
			}
			pat := regexp.MustCompile(open + quoteTolerantPattern(sub) + `(?:_|\b|$)`)
			want := pat.FindAllStringIndex(ctx, -1)
			got := newTolerant(ctx, sub, cut).all()
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("ctx %q sub %q cut %v: got %v, the pattern finds %v", ctx, sub, cut, got, want)
			}
		}
	}
}
