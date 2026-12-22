package regex

import (
	"fmt"
	"math/rand"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Whichever engine answers, what is found is the same: the pattern is run
// over enough blocks to be timed, settled, and asked again.
func TestLinearAgrees(t *testing.T) {
	subjects := []string{
		"We support apples, pears, and oranges or lemons in every region.",
		"Nothing to see here, just a plain sentence of ordinary words.",
		"Mixed: see https://example.com/a/b, then run `make test` and wait.",
		"short",
		"A line with a café in it, so it is not plain ASCII, and or not.",
		strings.Repeat("word, another word, ", 2) + "and done",
		"A line that ends in a newline, and with the word end\n",
		"Tabs\tand\fform feeds {braces} [x] a{,3} 100% of the time.\r\n",
	}
	for _, expr := range []string{
		"(?:[\\w-_` ]+, ?){2,}[\\w-_`]+ (and |or )",
		`\b(\w+)\b`,
		`[^\s]+`,
		`[a-z] +[.?!,:] +`,
		`(?<=\s)and`, // a lookbehind: the standard library has no form of it
		`x*`,         // can match nothing: never found by the standard library
		`end$`,
		`^A line`,
		`(?m)^\w+$`,
		`[[:alpha:]]+ [[:^alpha:]]`,
		`(?i)KELVIN|TABS\s`,
		`a{,3}`,
		`\s+\S`,
		`\d+%`,
		`.+`,
		`(?s).+`,
		`\bword\b,?`,
		`[x\]]`,
		`(?P<w>\w+), (?P<v>\w+)`,
	} {
		plain, err := Compile(expr)
		if err != nil {
			t.Fatal(err)
		}
		plain.linear = nil // the backtracking engine alone

		re, err := Compile(expr)
		if err != nil {
			t.Fatal(err)
		}
		for round := 0; round < 3*linearSamples; round++ {
			s := subjects[round%len(subjects)]
			if got, want := re.FindAllStringIndex(s, -1), plain.FindAllStringIndex(s, -1); !reflect.DeepEqual(got, want) {
				t.Fatalf("%q on %q, round %d: FindAllStringIndex = %v, want %v", expr, s, round, got, want)
			}
			if got, want := re.FindAllStringSubmatchIndex(s, -1), plain.FindAllStringSubmatchIndex(s, -1); !reflect.DeepEqual(got, want) {
				t.Fatalf("%q on %q, round %d: FindAllStringSubmatchIndex = %v, want %v", expr, s, round, got, want)
			}
			if got, want := re.MatchStringStd(s), plain.MatchStringStd(s); got != want {
				t.Fatalf("%q on %q, round %d: MatchStringStd = %v, want %v", expr, s, round, got, want)
			}
		}
	}
}

func TestMinLength(t *testing.T) {
	for expr, want := range map[string]bool{
		`\w+`: true, `ab|c`: true, `a{2,3}b?`: true, `(?:x|yz)+`: true,
		`x*`: false, `a?`: false, `\b`: false, `^$`: false, `(?:a|)`: false,
	} {
		re, err := Compile(expr)
		if err != nil {
			t.Fatal(err)
		}
		re.linear.get()
		if got := re.linear.nonEmpty; got != want {
			t.Errorf("%q: always matches something = %v, want %v", expr, got, want)
		}
	}
}

// The standard library is only asked where it answers as the backtracking
// engine does. This asks both directly, with no trial in between.
func TestEnginesAgree(t *testing.T) {
	subjects := []string{
		"A line that ends in a newline, and with the word end\n",
		"Tabs\tand\fform feeds {braces} [x] a{,3} 100% of the time.\r\n",
		"two lines here\nand the second line end",
		"one word, another word, a third word, and done",
		"KELVIN and kelvin, TABS and tabs s S k K",
	}
	for _, expr := range []string{
		`end$`, `^A line`, `(?m)^\w+$`, `(?m)end$`, `[[:alpha:]]+ [[:^alpha:]]`,
		`(?i)KELVIN|TABS\s`, `(?i)[k-s]+`, `a{,3}`, `\s+\S`, `\d+%`, `.+`, `(?s).+`,
		`\bword\b,?`, `[x\]]`, `(?P<w>\w+), (?P<v>\w+)`, `\w+?,`, `(a|an|and) `,
		`[\w-_]+`, `\W+`, `\D\B`, `[^\n]+\z`, `\Aword`, `(?U)\w+`, `(?i:tabs)\t`,
		`\x41 line`, `[\d-x]+`, `\pL+`, `[[:word:]]+`, `e\b`, `\$|\^|%`,
	} {
		re, err := Compile(expr)
		if err != nil {
			continue // not a pattern a rule can hold
		}
		std := re.linear.get()
		if std == nil {
			continue
		}
		for _, s := range subjects {
			if !plainASCII(s) {
				t.Fatalf("%q is not a subject the engines share", s)
			}
			slow, merr := re.MatchString(s)
			if merr != nil {
				t.Fatal(merr)
			}
			if quick := std.MatchString(s); quick != slow {
				t.Errorf("%q on %q: standard library says %v, backtracking %v", expr, s, quick, slow)
			}
			if !re.linear.nonEmpty || re.linear.all.mode.Load() == linearOff {
				continue
			}
			plain, _ := Compile(expr)
			plain.linear = nil
			want := plain.FindAllStringIndex(s, -1)
			if got := std.FindAllStringIndex(s, -1); !reflect.DeepEqual(got, want) {
				t.Errorf("%q on %q: standard library finds %v, backtracking %v", expr, s, got, want)
			}
		}
	}
}

// A "no match" drops alerts when it is wrong, so what a pattern is asked
// first has to be right on every list of words a rule may hold.
func TestLinearMissesNoWord(t *testing.T) {
	check := func(expr, s string) {
		t.Helper()
		re, err := Compile(expr)
		if err != nil {
			t.Fatal(err)
		}
		slow, err := re.MatchString(s)
		if err != nil {
			t.Fatal(err)
		}
		re.linear.ask.mode.Store(linearOn)
		if got := re.MatchStringStd(s); got != slow {
			t.Errorf("%q on %q: asked first, it says %v; backtracking says %v", expr, s, got, slow)
		}
	}
	check(`(?m)\b(?:OK button|okay|ok)\b`, `the node's status from "disabled" to "okay". Example of this`)
	check(`(?m)\b(?:set|in)\b`, `a long enough line (" set`)

	words := []string{"ok", "okay", "OK button", "in", "in order", "in order to", "log", "login", "log in", "e.g", "A", "AB", "ab c", "set up", "setup", "set", "x-y", "foo", "food", "to", "top"}
	between := []string{"the", "\"", "\" ", ". ", ", ", " ", "\n", "zz", "'s ", "(", ")", "9", "_"}
	templates := []string{`(?m)\b(?:%s)\b`, `(?i)(?m)\b(?:%s)\b`, `(?m)(?:%s)`}
	rnd := rand.New(rand.NewSource(1)) //nolint:gosec // a fixed seed, so a failure repeats
	for i := range 6000 {
		var terms []string
		for range 2 + rnd.Intn(4) {
			terms = append(terms, regexp.QuoteMeta(words[rnd.Intn(len(words))]))
		}
		var text strings.Builder
		for text.Len() < linearMin+rnd.Intn(20) {
			if rnd.Intn(6) == 0 {
				text.WriteString(words[rnd.Intn(len(words))])
			} else {
				text.WriteString(between[rnd.Intn(len(between))])
			}
		}
		check(fmt.Sprintf(templates[i%len(templates)], strings.Join(terms, "|")), text.String())
	}
}
