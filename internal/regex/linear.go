package regex

import (
	"regexp"
	"regexp/syntax"
	"sync"
	"sync/atomic"
	"time"
)

// A pattern the standard library compiles is first asked there, in linear
// time, whether a subject matches at all. The backtracking engine runs only
// on a subject that does. The two are asked only where they agree: a
// subject of plain ASCII (see plainASCII).
//
// The question is put to a table (see dfa.go) while the pattern's fits. Its
// answers are checked against the backtracking engine: each one while a
// pattern is timed, and one "no match" in every linearCheck after.

// lazyLinear is a pattern compiled for the standard library on first use;
// re is nil when it has no such form.
type lazyLinear struct {
	once sync.Once
	expr string
	re   *regexp.Regexp

	// table answers whether a subject matches at all; nil when the pattern
	// is too large for one.
	table *dfa

	// size is about how many states the pattern compiles to.
	size int

	// nonEmpty is whether the pattern always matches something.
	nonEmpty bool

	// asked counts the subjects ruled out, for the ones that are checked.
	asked atomic.Uint64

	// ask is whether to ask first if a subject matches at all, and all
	// whether to have every match found by the standard library.
	ask, all trial
}

// A trial is one question timed both ways until it is settled.
type trial struct {
	mode    atomic.Int32 // linearTrying, then linearOn or linearOff
	samples atomic.Int32
	quick   atomic.Int64 // nanoseconds the standard library took
	alone   atomic.Int64 // nanoseconds the backtracking engine took
}

const (
	linearTrying int32 = iota
	linearOn
	linearOff
)

const (
	// linearSamples is how many subjects a pattern is timed on, and
	// linearGain how many times quicker the standard library must be.
	linearSamples = 48
	linearGain    = 2

	// A trial is given up after linearEarly subjects when the standard
	// library has taken linearHopeless times as long.
	linearEarly    = 3
	linearHopeless = 4

	// linearMin is the length under which asking twice costs more than the
	// backtracking engine does alone.
	linearMin = 24

	// linearCheck is how often a "no match" is checked: one in this many.
	linearCheck = 64
)

// tried records one subject timed both ways, and settles the question once
// there are enough: on, if the standard library was gain times quicker.
func (t *trial) tried(quick, alone time.Duration, gain int64) {
	q, a := t.quick.Add(int64(quick)), t.alone.Add(int64(alone))
	n := t.samples.Add(1)
	if n >= linearEarly && q > a*linearHopeless {
		t.mode.CompareAndSwap(linearTrying, linearOff)
		return
	}
	if n >= linearSamples {
		decided := linearOff
		if t.quick.Load()*gain < t.alone.Load() {
			decided = linearOn
		}
		t.mode.CompareAndSwap(linearTrying, decided)
	}
}

// compared is tried for a question whose two answers can be told apart:
// ones that differ close it.
func (t *trial) compared(quick, alone time.Duration, agreed bool) {
	if !agreed {
		t.mode.Store(linearOff)
		return
	}
	t.tried(quick, alone, 1)
}

func sameBounds(a, b [][]int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i][0] != b[i][0] || a[i][1] != b[i][1] {
			return false
		}
	}
	return true
}

// reUngreedy finds the U flag, which only the standard library reads as
// swapping greedy and lazy.
var reUngreedy = regexp.MustCompile(`\(\?[a-zA-Z]*U`)

func (l *lazyLinear) get() *regexp.Regexp {
	l.once.Do(func() {
		tree, perr := syntax.Parse(l.expr, syntax.Perl)
		if perr != nil || states(tree) > linearStates {
			l.ask.mode.Store(linearOff)
			l.all.mode.Store(linearOff)
			return
		}
		re, err := regexp.Compile(l.expr)
		if err != nil {
			l.ask.mode.Store(linearOff)
			l.all.mode.Store(linearOff)
			return
		}
		l.re = re
		l.table = newDFA(tree)
		l.nonEmpty = minLength(tree) > 0
		l.size = states(tree)
		if reUngreedy.MatchString(l.expr) {
			l.all.mode.Store(linearOff)
		}
	})
	return l.re
}

// matches reports whether s, which must be ASCII, holds a match.
func (l *lazyLinear) matches(s string) bool {
	if l.table != nil {
		if matched, ok := l.table.match(s); ok {
			return matched
		}
	}
	return l.re.MatchString(s)
}

// eligible reports whether s is a subject the two engines agree on, long
// enough for the question to be worth asking twice.
func (re *Regexp) eligible(s string) bool {
	return re != nil && re.linear != nil && re.linear.ask.mode.Load() != linearOff &&
		len(s) >= linearMin && plainASCII(s)
}

// ruledOut reports that s holds no match, when that can be said cheaply.
// When the second result is true, the answer was "no match" but the pattern is to be run all
// the same, and what it finds reported to checked.
func (re *Regexp) ruledOut(s string) (bool, bool) {
	if !re.eligible(s) || re.linear.ask.mode.Load() != linearOn {
		return false, false
	}
	re.linear.get()
	if re.linear.re == nil || re.linear.tooMuch(s) || timed(re, s, func() bool { return re.linear.matches(s) }) {
		return false, false
	}
	if re.linear.asked.Add(1)%linearCheck == 0 {
		return false, true
	}
	return true, false
}

// checked is told what the pattern found in a subject said to hold no
// match. One that did ends asking first for this pattern.
func (re *Regexp) checked(found bool) {
	if found {
		re.linear.ask.mode.Store(linearOff)
	}
}

// FirstRunes is the pattern's first match in text, whose runes the caller
// has a way to: asked first as a search of the string is, and of the runes
// only when that does not rule the text out.
func (re *Regexp) FirstRunes(text string, spell func() []rune) (*Match, error) {
	skip, verify := re.ruledOut(text)
	if skip {
		return nil, nil //nolint:nilnil // no match, as FindRunesMatchStartingAt reports it
	}
	first, said, timing := re.trying(text)
	runes := spell()
	var start time.Time
	if timing {
		start = time.Now()
	}
	m, err := re.FindRunesMatchStartingAt(runes, 0)
	if timing && err == nil {
		re.tried(first, time.Since(start), said == (m != nil))
	}
	if verify && err == nil {
		re.checked(m != nil)
	}
	return m, err
}

// trying reports whether the pattern is still being timed on s, how long
// asking first took, and what the answer was.
func (re *Regexp) trying(s string) (time.Duration, bool, bool) {
	if !re.eligible(s) || re.linear.ask.mode.Load() != linearTrying {
		return 0, false, false
	}
	re.linear.get()
	if re.linear.re == nil || re.linear.tooMuch(s) {
		return 0, false, false
	}
	if re.linear.table != nil {
		// The states s needs are built once, so they are not in its time.
		re.linear.table.match(s)
	}
	start := time.Now()
	matched := timed(re, s, func() bool { return re.linear.matches(s) })
	return time.Since(start), matched, true
}

// tried records one subject timed both ways for the first question. Two
// answers that differ close it.
func (re *Regexp) tried(first, alone time.Duration, agreed bool) {
	if !agreed {
		re.linear.ask.mode.Store(linearOff)
		return
	}
	re.linear.ask.tried(first, alone, linearGain)
}

// sameMatches returns the standard library's form of the pattern when it
// finds the same whole matches in s as the backtracking engine, or nil,
// and whether the two are still being timed against each other.
//
// That holds for a pattern that cannot match nothing: the engines differ
// on where to look next after an empty match.
func (re *Regexp) sameMatches(s string) (*regexp.Regexp, bool) {
	if re == nil || re.linear == nil || re.linear.all.mode.Load() == linearOff || !plainASCII(s) {
		return nil, false
	}
	std := re.linear.get()
	if std == nil || !re.linear.nonEmpty {
		re.linear.all.mode.Store(linearOff)
		return nil, false
	}
	if re.linear.tooMuch(s) {
		return nil, false
	}
	if re.linear.all.mode.Load() == linearTrying {
		if len(s) < linearMin {
			return nil, false
		}
		return std, true
	}
	return std, false
}

const (
	// linearStates is the largest pattern asked in linear time: the time
	// is linear in the subject, and in the pattern too.
	linearStates = 1 << 18

	// linearWork is the pattern's states times the subject's length past
	// which the asking is timed, and linearMost past which there is none:
	// a search given up on runs to its end all the same.
	linearWork = 1 << 27
	linearMost = linearWork << 8
)

// tooMuch reports whether asking about s is more work than is ever begun.
func (l *lazyLinear) tooMuch(s string) bool {
	return l.size*len(s) > linearMost
}

// timed runs a search that cannot be stopped, and gives up waiting for one
// that outlasts the pattern's limit.
func timed[T any](re *Regexp, s string, search func() T) T {
	found, err := Aside(re.linear.size, len(s), re.MatchTimeout, search)
	if err != nil {
		panic(err)
	}
	return found
}

// Aside runs a search of n bytes by a standard-library pattern of so many
// states, and gives up waiting after limit with a MatchError out of time.
// Only a large pattern on a long subject can take that long, so only that
// is run on a goroutine of its own, and the largest are not begun.
func Aside[T any](states, n int, limit time.Duration, search func() T) (T, error) {
	if states*n < linearWork || limit <= 0 {
		return search(), nil
	}
	if states*n > linearMost {
		var none T
		return none, outOfTime(limit)
	}
	done := make(chan T, 1)
	go func() { done <- search() }()
	wait := time.NewTimer(limit)
	defer wait.Stop()
	select {
	case found := <-done:
		return found, nil
	case <-wait.C:
		var none T
		return none, outOfTime(limit)
	}
}

// States is about how many states the standard library compiles expr to,
// or MaxStates+1 for one that is larger.
func States(expr string) int {
	tree, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return 0
	}
	return states(tree)
}

// MaxStates is the largest pattern the standard library is given.
const MaxStates = linearStates

// states is about how many states a pattern compiles to, a counted
// repetition written out.
func states(re *syntax.Regexp) int {
	n := 1
	if re.Op == syntax.OpLiteral {
		n = len(re.Rune)
	}
	if re.Op == syntax.OpRepeat {
		times := max(re.Min, re.Max, 1)
		if re.Max < 0 {
			times = re.Min + 1
		}
		return min(times*states(re.Sub[0]), linearStates+1)
	}
	for _, sub := range re.Sub {
		n = min(n+states(sub), linearStates+1)
	}
	return n
}

// minLength is the fewest characters a pattern can match.
func minLength(re *syntax.Regexp) int {
	switch re.Op {
	case syntax.OpLiteral:
		return len(re.Rune)
	case syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return 1
	case syntax.OpCapture, syntax.OpPlus:
		return minLength(re.Sub[0])
	case syntax.OpRepeat:
		return re.Min * minLength(re.Sub[0])
	case syntax.OpConcat:
		n := 0
		for _, sub := range re.Sub {
			n += minLength(sub)
		}
		return n
	case syntax.OpAlternate:
		n := -1
		for _, sub := range re.Sub {
			if m := minLength(sub); n < 0 || m < n {
				n = m
			}
		}
		return max(n, 0)
	case syntax.OpNoMatch, syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine,
		syntax.OpBeginText, syntax.OpEndText, syntax.OpWordBoundary,
		syntax.OpNoWordBoundary, syntax.OpStar, syntax.OpQuest:
		return 0
	default:
		return 0
	}
}

// plainASCII reports whether s is ASCII with no vertical tab, the one
// character the two engines class differently as space.
func plainASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 0x80 || c == '\v' {
			return false
		}
	}
	return true
}
