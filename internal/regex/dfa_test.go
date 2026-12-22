package regex

import (
	"math/rand"
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"
	"testing"
)

func tableFor(t *testing.T, expr string) *dfa {
	t.Helper()
	tree, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		t.Fatal(err)
	}
	d := newDFA(tree)
	if d == nil {
		t.Fatalf("%q: no table", expr)
	}
	return d
}

// randomExpr writes a pattern from the parts rules are made of.
func randomExpr(rnd *rand.Rand, depth int) string {
	atoms := []string{
		"a", "b", "ab", "and ", "A", " ", ",", "-", "\\.", "\\n", ".", "\\w", "\\W", "\\s", "\\S", "\\d",
		"[ab]", "[^a]", "[a-c]", "[A-Z]", "[^\\n]", "[\\w-]", "[.?!,]", "(?i:ab)", "(?s:.)",
		"\\b", "\\B", "^", "$", "\\A", "\\z", "(?m:^)", "(?m:$)",
	}
	if depth == 0 {
		return atoms[rnd.Intn(len(atoms))]
	}
	sub := func() string { return randomExpr(rnd, depth-1) }
	switch rnd.Intn(6) {
	case 0:
		return "(" + sub() + "|" + sub() + ")"
	case 1:
		return "(?:" + sub() + ")" + []string{"*", "+", "?", "{2}", "{2,}", "{1,3}", "*?", "+?"}[rnd.Intn(8)]
	case 2, 3, 4:
		return sub() + sub()
	default:
		return atoms[rnd.Intn(len(atoms))]
	}
}

// The table answers as the standard library does, on patterns and texts
// alike made up at random.
func TestTableAgrees(t *testing.T) {
	const letters = "aabbcAB  ,.-\n9_!\t"
	rnd := rand.New(rand.NewSource(1)) //nolint:gosec // a fixed seed, so a failure repeats
	answers := map[bool]int{}
	for range 8000 {
		expr := []string{"", "(?i)", "(?m)", "(?i)(?m)"}[rnd.Intn(4)] + randomExpr(rnd, 1+rnd.Intn(4))
		std, err := regexp.Compile(expr)
		if err != nil {
			continue
		}
		table := tableFor(t, expr)
		for range 25 {
			var text strings.Builder
			for range rnd.Intn(16) {
				text.WriteByte(letters[rnd.Intn(len(letters))])
			}
			s := text.String()
			got, ok := table.match(s)
			if !ok {
				t.Fatalf("%q ran out of room", expr)
			}
			want := std.MatchString(s)
			if got != want {
				t.Fatalf("%q on %q: the table says %v, the standard library %v", expr, s, got, want)
			}
			answers[want]++
		}
	}
	if answers[true] < 20000 || answers[false] < 20000 {
		t.Errorf("the texts were too much alike: %v", answers)
	}
}

// A table that outgrows its room stops, and the answers stay right.
func TestTableStops(t *testing.T) {
	expr := `(?:a|b)*a(?:a|b){14}c`
	re := MustCompile(expr)
	re.linear.get()
	std := regexp.MustCompile(expr)

	rnd := rand.New(rand.NewSource(1)) //nolint:gosec // a fixed seed, so a failure repeats
	for range 60 {
		var text strings.Builder
		for range 2000 {
			text.WriteByte("ab"[rnd.Intn(2)])
		}
		if rnd.Intn(2) == 0 {
			text.WriteByte('c')
		}
		if got, want := re.linear.matches(text.String()), std.MatchString(text.String()); got != want {
			t.Fatalf("matches = %v, want %v", got, want)
		}
	}
	if _, ok := re.linear.table.match("ab"); ok {
		t.Error("the table never stopped")
	}
}

func TestTableShared(t *testing.T) {
	expr := `(?i)\b(?:in order to|log in|set up)\b|[a-z] {2,}[a-z]`
	table, std := tableFor(t, expr), regexp.MustCompile(expr)
	var group sync.WaitGroup
	for seed := range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			rnd := rand.New(rand.NewSource(int64(seed))) //nolint:gosec // a fixed seed, so a failure repeats
			words := []string{"in", "order", "to", "log", "set", "up", "a", "", "Login", "\n"}
			for range 2000 {
				var text []string
				for range rnd.Intn(8) {
					text = append(text, words[rnd.Intn(len(words))])
				}
				s := strings.Join(text, " ")
				if got, ok := table.match(s); ok && got != std.MatchString(s) {
					t.Errorf("%q: the table says %v", s, got)
				}
			}
		}()
	}
	group.Wait()
}
