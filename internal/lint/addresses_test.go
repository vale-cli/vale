package lint

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// An address is found by hand where the pattern finds it.
func TestAddressesInIsThePattern(t *testing.T) {
	words := []string{
		"https://example.com", "http://a", "http://", "https://-a", "xhttps://a.b/c",
		"https://a.b/c(d)e", "https://a.b/c(d", "https://a.b/c(d(e)f)", "https://a.b/c)d",
		"(https://a.b/c)", "<https://a.b/c>", "https://a.b/c<d", "https://a.b/()()",
		"https://a.b/(<)", "https://a.b/é(ü)x", "www.example.com", "www.-x", "www.", "awww.b.c",
		"www.a<b", "www.a(b)c", "me@example.com", "me@example", "me@example.", "me@.com",
		"a.b+c_d-e@x-y.z.w", "@x.y", "me@@x.y", "me@x.y@z.w", "me@x..y", "me@x.y..z",
		"mailto:me@x.y", "http://me@x.y", "https:/me@x.y", "hme@x.y", "wme@x.y", "www.me@x.y",
		"h@x.yhttps://a", "a@b.chttp://d.e", "http://a.bwww.c.d", "www.a.b,www.c.d",
		"é@x.y", "me@x.y.é", "a@b.c/d@e.f", "h", "w", "@", "", "http://a\xffb", "\xff@a.b",
	}
	const letters = "hwtps:/.@<>()-_+aZ09é,\xff"
	rnd := rand.New(rand.NewSource(1)) //nolint:gosec // a fixed seed, so a failure repeats
	for range 200000 {
		var b strings.Builder
		for range 1 + rnd.Intn(24) {
			switch rnd.Intn(12) {
			case 0:
				b.WriteString("http://")
			case 1:
				b.WriteString("https://")
			case 2:
				b.WriteString("www.")
			default:
				b.WriteByte(letters[rnd.Intn(len(letters))])
			}
		}
		words = append(words, b.String())
	}
	for _, word := range words {
		var want [][2]int
		for _, m := range reBareURL.FindAllStringIndex(word, -1) {
			want = append(want, [2]int{m[0], m[1]})
		}
		if got := addressesIn(word, 0, nil); !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: got %v, the pattern finds %v", word, got, want)
		}
	}
}
