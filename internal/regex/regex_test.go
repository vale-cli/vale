package regex

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vale-cli/vale/v3/internal/regex/regexp2"
)

// A group that did not take part is -1, -1; an empty match at the start of
// the string is 0, 0. Both have index 0 and length 0 in regexp2, so the
// capture list is what tells them apart.
func TestFindAllStringSubmatchIndexEmptyMatch(t *testing.T) {
	cases := []struct {
		name, expr, s string
		want          [][]int
	}{
		{"empty at start", `\A(?!x)`, "ab", [][]int{{0, 0}}},
		{"empty everywhere", `(?!zzz)`, "ab", [][]int{{0, 0}, {1, 1}, {2, 2}}},
		{"empty at end", `\z`, "ab", [][]int{{2, 2}}},
		{"empty group at start", `(\A)b?`, "b", [][]int{{0, 1, 0, 0}}},
		{"absent group", `(a)|(b)`, "b", [][]int{{0, 1, -1, -1, 0, 1}}},
		{"absent group after a match", `(x)?b`, "b", [][]int{{0, 1, -1, -1}}},
		{"multibyte", `(?<=é)`, "éa", [][]int{{1, 1}}},
		{"no match", `zzz`, "ab", nil},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := MustCompile(c.expr).FindAllStringSubmatchIndex(c.s, -1)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("%q on %q = %v, want %v", c.expr, c.s, got, c.want)
			}
		})
	}
}

// A pattern's prefilter is worked out when it is first asked, not when the
// pattern is compiled: a rule that splits its tokens never asks the joined
// pattern, and reading it again cost a quarter of a large style's load.
func TestPrefilterIsDerivedOnFirstUse(t *testing.T) {
	re := MustCompile(`\bfoo(?:bar|baz)\b`)
	if re.tests.set != nil {
		t.Fatal("the prefilter was derived at compile time")
	}
	if re.MightMatch("nothing here") {
		t.Error("a subject without the literal passed")
	}
	if !re.MightMatch("a foobar here") {
		t.Error("a subject with the literal was ruled out")
	}
	if re.tests.set == nil {
		t.Error("the prefilter was not kept after its first use")
	}
	if !(&Regexp{}).MightMatch("anything") {
		t.Error("an unset pattern ruled a subject out")
	}
}

// A vocabulary's pattern joins every term into one alternation; past the
// default stack limit, Compile fails the match and CompileList does not.
func TestCompileListLongAlternation(t *testing.T) {
	terms := make([]string, 0, 20001)
	for i := range 20000 {
		terms = append(terms, fmt.Sprintf("term%d", i))
	}
	terms = append(terms, "Ceph")
	expr := `\b(?:` + strings.Join(terms, "|") + `)\b`

	if re, err := Compile(expr); err != nil {
		t.Fatal(err)
	} else if _, err = re.MatchString("Ceph"); !errors.Is(err, regexp2.ErrBacktrackingStackLimit) {
		t.Fatalf("Compile matched without the stack limit (%v); the test no longer reaches it", err)
	}

	re, err := CompileList(expr, len(terms))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Ceph", "a term19999 b"} {
		if ok, merr := re.MatchString(s); merr != nil || !ok {
			t.Errorf("MatchString(%q) = %v, %v; want true, nil", s, ok, merr)
		}
	}
	if ok, _ := re.MatchString("Cephx"); ok {
		t.Error(`MatchString("Cephx") = true; want false`)
	}
}

// A pattern that backtracks without end gives up at its limit, as an error
// the caller can tell from any other. The lookahead keeps the linear engine
// from ruling the subject out first.
func TestMatchRunsOutOfTime(t *testing.T) {
	re := MustCompile(`(?!q)(\w+\s?)+$`)
	if re.MatchTimeout != MatchLimit {
		t.Fatalf("a compiled pattern's limit is %v, want %v", re.MatchTimeout, MatchLimit)
	}

	defer func() {
		failed, ok := recover().(*MatchError)
		if !ok || !failed.TimedOut() {
			t.Fatalf("got %v, want a match out of time", failed)
		}
		if strings.Contains(failed.Error(), "word") {
			t.Fatalf("the error quotes its input: %v", failed)
		}
	}()
	re.Within(20*time.Millisecond).FindAllStringIndex(strings.Repeat("word ", 40)+"!", -1)
	t.Fatal("the match finished")
}

// stopped reports whether search ended as a match out of time does.
func stopped(search func()) (timedOut bool) { //nolint:nonamedreturns // set by the recover
	defer func() {
		if failed, ok := recover().(*MatchError); ok {
			timedOut = failed.TimedOut()
		}
	}()
	search()
	return false
}

// Many searches that each finish in time are stopped together.
func TestWalkRunsOutOfTime(t *testing.T) {
	re := MustCompile(`c|(?=a)(a+)+$`).Within(100 * time.Millisecond)
	text := strings.Repeat("c "+strings.Repeat("a", 17)+"! b ", 400)
	if !stopped(func() { re.FindAllString(text, -1) }) {
		t.Fatal("a walk of slow searches was not stopped")
	}
}

// A pattern too large to ask in linear time has no linear form, and one
// that is large for its subject is asked within the limit.
func TestLinearRunsOutOfTime(t *testing.T) {
	huge := MustCompile(strings.Repeat(`(?:a?){1000}`, 300) + "b")
	if huge.linear.get() != nil {
		t.Error("a pattern of 300,000 states has a linear form")
	}

	large := MustCompile(strings.Repeat(`(?:a?){1000}`, 20) + "b").Within(20 * time.Millisecond)
	text := strings.Repeat("a", 20000)
	start := time.Now()
	if !stopped(func() { large.FindAllStringIndex(text, -1) }) {
		t.Fatal("a large pattern on a long subject was not stopped")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("stopped after %v", took)
	}
}

// A pattern nested past any use is refused; reading it took seconds.
func TestCompileRefusesDeepNesting(t *testing.T) {
	deep := strings.Repeat("(?=a", 20000) + strings.Repeat(")", 20000)
	start := time.Now()
	if _, err := Compile(deep); err == nil {
		t.Error("a pattern 20,000 groups deep compiled")
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("refused after %v", took)
	}
	for _, expr := range []string{
		strings.Repeat("(a)", 5000),
		"[" + strings.Repeat("(", 5000) + "]",
		strings.Repeat(`\(`, 5000),
	} {
		if _, err := Compile(expr); err != nil {
			t.Errorf("%.12s: %v", expr, err)
		}
	}
}

// A search too large to give up on cheaply is not begun.
func TestAsideBeginsNoSearchItCannotAfford(t *testing.T) {
	ran := false
	_, err := Aside(linearStates, linearMost, time.Second, func() bool { ran = true; return true })
	failed := (*MatchError)(nil)
	if ran || !errors.As(err, &failed) || !failed.TimedOut() {
		t.Errorf("ran = %v, err = %v", ran, err)
	}
	if got, serr := Aside(10, 10, time.Second, func() bool { return true }); !got || serr != nil {
		t.Errorf("a small search: %v, %v", got, serr)
	}
}
