package check

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/nlp"
	rx "github.com/vale-cli/vale/v3/internal/regex"
)

// Tokens run apart find what their alternation finds, in its order.
func TestTokenSplitMatchesAlternation(t *testing.T) {
	cases := []struct {
		name     string
		template string
		tokens   []string
		text     string
	}{
		{
			"plain words",
			ignoreCase + wordTemplate,
			[]string{"very", "really", "just", "quite", "basically"},
			"It is very, very good. Really just quite good, basically. Justice is not just.",
		},
		{
			"the earlier token wins a shared start",
			ignoreCase + wordTemplate,
			[]string{"in order", "in order to", "in", "order to go", "to"},
			"In order to go in, order to go. In order.",
		},
		{
			"a match ends where a later one would have begun",
			nonwordTemplate,
			[]string{"abc", "bcd", "cde", "de"},
			"abcde abcd bcde cde",
		},
		{
			"wildcards that run long",
			wordTemplate,
			[]string{
				`[Ii]t'?s not just [^;,]+[;,] it'?s [^.!?]+`,
				`\w+ing [^,.!?]+, \w+ing [^,.!?]+, and \w+ing [^.!?]+`,
				`not only [^,]+, but`,
				`(?:is|are) (?:clean|simple)`,
			},
			"It's not just a tool; it's a shift. Reading books, writing notes, and sharing them. Not only fast, but simple. The API is clean.",
		},
		{
			"lookarounds",
			ignoreCase + wordTemplate,
			[]string{`(?<!un)clear`, `simple(?! enough)`, `easy(?= to)`, `obvious`},
			"Unclear, clear, simple enough, simple, easy to do, easy, obvious.",
		},
		{
			"an empty match",
			nonwordTemplate,
			[]string{`x*`, `ab`, `b+`, `zz`},
			"abxb",
		},
		{
			"an anchored token among few",
			nonwordTemplate,
			[]string{`, (?:\w+ ){0,2}\w+ (?:and|or) \w+`, `^\w+, \w+ (?:and|or) \w+`},
			"Cats, dogs or birds. We have cats, dogs and birds.",
		},
		{
			"a literal to start from, two tokens",
			"(?m)(?:%s)",
			[]string{`h(?<![A-Za-z]h)ttps?://\w[^\s<>]*(?<![.,])`, `(?<![A-Za-z0-9._+/<:-])(?>[A-Za-z0-9._+-]+)@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`},
			"See http://a.b/c, ahttp://no and (https://d.e). Mail a.b@c.de, x@y, @z.io, q+r@s.tu.\nhttp://f.g café h@i.jk",
		},
		{
			"a literal to start from, one token",
			"(?m)(?:%s)",
			[]string{`w(?<=(?:^|[\s*_~(])w)ww\.\w[^\s<>]*`},
			"www.a.b and xwww.c.d and (www.e.f)\nwww.g.h wwww.i.j",
		},
		{
			"a line to start from",
			"(?m)(?:%s)",
			[]string{`^[ \t>]*(?:[-*+]|\d+[.)])[ \t]{2,}\S`},
			"-  a\n- b\n  *   c\ntext -  d\n1.  e\n",
		},
		{
			"the start of the text alone",
			"(?m)(?:%s)",
			[]string{`\A#[^\n]*`, `b(?<=\nb)c+`},
			"# one\n# two\nbcc abc\nbc",
		},
		{
			"a run that a line ends with",
			"(?m)(?:%s)",
			[]string{`(?=[ \t\u00A0]+$)(?<![ \t\u00A0])(?!  $)[ \t\u00A0]+$`},
			"a \nb  \nc   \n \n\t\nd\u00a0 \ne \u00a0\u00a0\n  f\ng é \n\nh ",
		},
		{
			"a run that a line ends with, among others",
			"(?m)(?:%s)",
			[]string{`[ \t]+$`, `x(?<=\nx)y`, `[a-c]+$`},
			"a \nxy  \nxy\nabc\n zabc \n\n  \nq a", //nolint:dupword // sample text
		},
		{
			"a line of nothing",
			"(?m)(?:%s)",
			[]string{`(?<=\n)(?<!\S[ \t]*\n)[ \t]*\n`},
			"a\n\n\nb\n \n\t \n\nc \n  d\n\n\n\n é\n \n",
		},
		{
			"what the text ends with",
			"(?m)(?:%s)",
			[]string{`(?<=\n)\n\z(?<!\A---\n[\s\S]*)`, `b\z`},
			"a\n\nb\n\n",
		},
		{
			"what the text ends with, and does not",
			"(?m)(?:%s)",
			[]string{`ab\z`, `c(?<=ac)\z`},
			"ab ac ab\nab ac", //nolint:dupword // sample text
		},
		{
			"space before what is looked ahead to, and from it",
			"(?m)(?:%s)",
			[]string{"(?<=\\S)[^\\S\\n]+(?=\\_)(?<=a\\s+)", "(?=\\_[^\\S\\n]+\\S)\\_", "(?<!x)(?=ab)a"},
			"a _b_ c\t _d\n _e a\r_ _ f a_b\n_ g  __ ab xab a\u00a0_",
		},
		{
			"what a match follows",
			"(?m)(?:%s)",
			[]string{`(?<=\n)[ \t]*-`, `(?<=: )ab+`},
			"-\n -\n\t - -\na -\n: ab : abb :ab\n: ab",
		},
		{
			"a class that holds its literal",
			"(?m)(?:%s)",
			[]string{`[a-z.]+\.x`, `[0-9]+(?=,)`},
			"a.b.x c.x .x x.x.x 12, 3 45,",
		},
		{
			"beyond ASCII",
			ignoreCase + wordTemplate,
			[]string{"naïve", "café", "über", "résumé"},
			"A naïve café — über naïve, with a résumé.",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			split := newTokenSplit(c.template, c.tokens)
			if split == nil {
				t.Fatal("the tokens were not split")
			}
			joined := rx.MustCompile(fmt.Sprintf(c.template, strings.Join(c.tokens, "|")))

			var want [][]int
			for _, m := range joined.FindAllStringSubmatchIndex(c.text, -1) {
				want = append(want, m[:2])
			}
			if len(want) == 0 {
				t.Fatal("the alternation matches nothing, so this proves nothing")
			}

			// Every token awake, and only those the text could match.
			all := make([]int, len(c.tokens))
			for i := range all {
				all[i] = i
			}
			for _, active := range [][]int{all, split.active(strings.ToLower(c.text))} {
				got, by, ok := split.find(c.text, active, nil)
				if !ok {
					t.Fatal("a token has no pattern of its own")
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("tokens %v:\n got  %v\n want %v", active, got, want)
				}
				if len(by) != len(got) {
					t.Errorf("%d matches but %d tokens named", len(got), len(by))
				}
			}
		})
	}
}

// A token tied to the pattern around it keeps the rule in one piece.
func TestTokenSplitRefuses(t *testing.T) {
	rest := []string{"alpha", "beta", "gamma"}
	cases := map[string]string{
		"a capture group":     `(very) good`,
		"a named group":       `(?<w>very) good`,
		"a back-reference":    `(?:very) \1`,
		"a bare inline flag":  `(?i)very`,
		"a group after class": `[(]x[)] (y)`,
	}
	for name, token := range cases {
		if newTokenSplit(wordTemplate, append([]string{token}, rest...)) != nil {
			t.Errorf("%s: %q was split", name, token)
		}
	}

	fine := []string{`\(very\)`, `[()]+`, `(?:very|quite) good`, `(?i:very)`, `good(?= enough)`}
	if newTokenSplit(wordTemplate, fine) == nil {
		t.Errorf("%q was not split", fine)
	}
	if newTokenSplit(wordTemplate, rest) != nil {
		t.Error("three tokens were split, under the floor")
	}
	// An anchored token is split at any count, since the alternation would
	// try it at every position.
	if newTokenSplit(nonwordTemplate, []string{`^alpha`, `beta`}) == nil {
		t.Error("an anchored token was not split")
	}
	// So is one alone: it is asked where a line starts, and nowhere else.
	if newTokenSplit(nonwordTemplate, []string{`^alpha`}) == nil {
		t.Error("an anchored token alone was not split")
	}
	if newTokenSplit(nonwordTemplate, []string{`alpha`}) != nil {
		t.Error("a single plain token was split")
	}
}

// Told where a match is thrown away, the split finds every match that is
// kept, on a line with one or without.
func TestTokenSplitPassesOverDeadLines(t *testing.T) {
	tokens := []string{
		`h(?<![A-Za-z]h)ttps?://\w[^\s<>]*(?<![.,])`,
		`w(?<=(?:^|\s)w)ww\.\w[^\s<>]*`,
		`(?>[A-Za-z0-9._+-]+)@[a-z]+\.[a-z]+`,
	}
	split := newTokenSplit(`(?m)(?:%s)`, tokens)
	if split == nil {
		t.Fatal("the tokens were not split")
	}
	words := []string{"see", "http://a.b/c", "https://d.e.", "www.f.g", "me@h.i", "(http://j.k)", "xhttp://l.m", "é", "http://n.o/www.p.q", "a@b.c/http://r.s"}
	rnd := rand.New(rand.NewSource(7)) //nolint:gosec // a fixed seed, so a failure repeats
	all := []int{0, 1, 2}
	passed := 0
	for range 3000 {
		var b strings.Builder
		for range 1 + rnd.Intn(30) {
			b.WriteString(words[rnd.Intn(len(words))])
			b.WriteString([]string{" ", " ", "\n", "\n\n"}[rnd.Intn(4)])
		}
		text := b.String()
		// A third of the text's stretches are dead.
		var spans [][2]int
		for at := 0; at < len(text); {
			n := 1 + rnd.Intn(40)
			if rnd.Intn(3) == 0 {
				spans = append(spans, [2]int{at, at + n})
			}
			at += n
		}
		dead := func(at int) bool {
			for _, s := range spans {
				if at >= s[0] && at < s[1] {
					return true
				}
			}
			return false
		}
		keep := func(found [][]int) [][]int {
			var kept [][]int
			for _, m := range found {
				if lo, _, _ := nlp.RuneSpanToBytes(text, m[0], m[1]); !dead(lo) {
					kept = append(kept, m)
				}
			}
			return kept
		}
		whole, _, _ := split.find(text, all, nil)
		got, _, ok := split.find(text, all, dead)
		if !ok {
			t.Fatal("a token has no pattern of its own")
		}
		if len(got) < len(whole) {
			passed++
		}
		if want := keep(whole); !reflect.DeepEqual(keep(got), want) {
			t.Fatalf("%q, dead %v:\n got  %v\n want %v", text, spans, keep(got), want)
		}
	}
	if passed == 0 {
		t.Error("no line was passed over, so this proves nothing")
	}
}
