package check

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	rx "github.com/vale-cli/vale/v3/internal/regex"
)

// A tokenSplit runs a rule's tokens as patterns of their own.
//
// A rule's pattern is one alternation of every token, and the engine tries
// each branch at each position of a block. Almost none can match: a token
// needs its literal in the text, and a block holds a few of a rule's
// hundreds. Running only those, and taking their matches in the order the
// alternation would have found them, gives the same result for a fraction of
// the work.
//
// The order is the alternation's own: the leftmost start wins, and at one
// start the earlier token does. That holds only while nothing but the token
// differs between its pattern and the joined one, which is what splittable
// checks.
type tokenSplit struct {
	template string        // the rule's pattern, with %s where a token goes
	tokens   []string      // each token, as joined
	filters  *rx.FilterSet // what each token requires; nothing means it always runs

	once     []sync.Once
	compiled []*rx.Regexp

	// hints is where each token's match can start, for the ones that say,
	// and held the token's pattern as it matches at one place alone.
	hints []*startHint
	held  []*rx.Regexp
}

// splitFloor is the fewest tokens worth splitting: below it the alternation
// is cheap, and a pattern per token is not -- unless a token is anchored. A
// `^` inside an alternation no longer anchors the pattern, so the engine tries
// that token at every position; one Microsoft rule ran eight times slower for
// it.
const splitFloor = 4

// splitCeiling is the most tokens a block may wake before the alternation is
// the better way to run them. Measured over five styles, the gain levels off
// between 24 and 48.
const splitCeiling = 32

// reUnsplittable matches what ties a token to the pattern around it: a group
// it captures, which the joined pattern numbers; a reference to one; and a
// bare inline flag, which reaches into the tokens after it.
var reUnsplittable = regexp.MustCompile(`\\[1-9]|\\k[<'{]|\(\?[a-zA-Z-]+\)|\(\?P?<[A-Za-z_]|\(\?'|\((?:[^?]|$)`)

// anchored reports whether a token opens with a start anchor.
func anchored(token string) bool {
	return strings.HasPrefix(token, "^") || strings.HasPrefix(token, `\A`)
}

// newTokenSplit returns the split form of a rule's tokens, or nil when the
// tokens have to stay one pattern.
func newTokenSplit(template string, tokens []string) *tokenSplit {
	hints := make([]*startHint, len(tokens))
	hinted := false
	for i, tok := range tokens {
		hints[i] = hintFor(template, tok)
		hinted = hinted || hints[i] != nil && !hints[i].plain
	}
	if !hinted && (len(tokens) < 2 || (len(tokens) < splitFloor && !slices.ContainsFunc(tokens, anchored))) {
		return nil
	}

	filters := make([][][]string, len(tokens))
	for i, tok := range tokens {
		if reUnsplittable.MatchString(stripEscapes(tok)) {
			return nil
		}
		filters[i] = rx.Requirements(fmt.Sprintf(template, tok))
	}

	return &tokenSplit{
		template: template,
		tokens:   tokens,
		filters:  rx.NewFilterSet(filters),
		once:     make([]sync.Once, len(tokens)),
		compiled: make([]*rx.Regexp, len(tokens)),
		hints:    hints,
		held:     make([]*rx.Regexp, len(tokens)),
	}
}

// stripEscapes drops escaped characters and character classes, so a literal
// parenthesis is not read as a group.
func stripEscapes(expr string) string {
	var b strings.Builder
	class := false
	for i := 0; i < len(expr); i++ {
		switch c := expr[i]; {
		case c == '\\' && i+1 < len(expr):
			// A back-reference is the one escape that matters here.
			if !class && (expr[i+1] == 'k' || (expr[i+1] >= '1' && expr[i+1] <= '9')) {
				b.WriteString(expr[i : i+2])
			}
			i++
		case class:
			class = c != ']'
		case c == '[':
			class = true
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// active lists the tokens that could match text, by its lower-cased form.
func (s *tokenSplit) active(lowered string) []int {
	return s.filters.Active(lowered)
}

// pattern returns token i's own pattern, compiled the first time it wakes.
func (s *tokenSplit) pattern(i int) *rx.Regexp {
	s.once[i].Do(func() {
		// The joined pattern compiled, and this is one branch of it.
		s.compiled[i], _ = rx.Compile(fmt.Sprintf(s.template, s.tokens[i]))
		if s.hints[i] != nil {
			// `\G` is where the search starts: the token there or nowhere.
			s.held[i], _ = rx.Compile(fmt.Sprintf(s.template, `\G(?:`+s.tokens[i]+`)`))
		}
	})
	return s.compiled[i]
}

// find returns the rune bounds of every match the tokens in active make in
// text, in the order their alternation finds them, and which token made each.
// ok is false when a token has no pattern of its own and the alternation has
// to run instead.
//
// dead, when it is given, says of a byte of text that a match starting
// there will be thrown away. Tokens that say where they start, and match
// within a line, are then not asked on a line whose every start is dead:
// what they would find there is all thrown away, and reaches no other line.
func (s *tokenSplit) find(text string, active []int, dead func(int) bool) ([][]int, []int, bool) {
	res := make([]*rx.Regexp, len(active))
	for j, i := range active {
		if res[j] = s.pattern(i); res[j] == nil {
			return nil, nil, false
		}
	}

	var (
		found [][]int
		by    []int
	)
	// The text's runes are spelled out when a token is first asked: most
	// blocks rule every token out before one is.
	var spelled []rune
	runes := func() []rune {
		if spelled == nil {
			spelled = rx.Runes(text)
		}
		return spelled
	}
	next := make([]*rx.Match, len(active))
	// starts is, for a token that says where its match can start, each
	// place left to ask it at, as a rune's index.
	starts := make([][]int, len(active))
	seek := func(j, from int) {
		if held := s.held[active[j]]; held != nil {
			next[j] = nil
			for len(starts[j]) > 0 && next[j] == nil {
				at := starts[j][0]
				starts[j] = starts[j][1:]
				if at < from {
					continue
				}
				m, err := held.FindRunesMatchStartingAt(runes(), at)
				if err != nil {
					panic(&rx.MatchError{Err: err})
				}
				next[j] = m
			}
			return
		}
		m, err := res[j].FindRunesMatchStartingAt(runes(), from)
		if err != nil {
			panic(&rx.MatchError{Err: err})
		}
		next[j] = m
	}
	bound := dead != nil
	for j, i := range active {
		if s.held[i] != nil {
			starts[j] = s.hints[i].starts(text)
			bound = bound && s.held[i].OneLine()
		} else {
			bound = false
		}
	}
	if bound {
		liveLines(text, starts, dead)
	}
	for j, i := range active {
		if s.held[i] != nil {
			if len(starts[j]) > 0 {
				starts[j] = runeIndexes(text, len(runes()), starts[j])
				seek(j, 0)
			}
			continue
		}
		// The first search is of the whole text, so it may be ruled out
		// for less than it costs to make.
		m, err := res[j].FirstRunes(text, runes)
		if err != nil {
			panic(&rx.MatchError{Err: err})
		}
		next[j] = m
	}

	for {
		best := -1
		for j, m := range next {
			if m != nil && (best < 0 || m.RuneIndex < next[best].RuneIndex) {
				best = j
			}
		}
		if best < 0 {
			return found, by, true
		}

		m := next[best]
		end := m.RuneIndex + m.RuneLength
		found = append(found, []int{m.RuneIndex, end})
		by = append(by, active[best])

		// The engine resumes where a match ended, a rune on if it was empty.
		if m.RuneLength == 0 {
			if end == len(runes()) {
				return found, by, true
			}
			end++
		}
		for j, m := range next {
			if m != nil && m.RuneIndex < end {
				seek(j, end)
			}
		}
	}
}

// runeIndexes turns byte offsets into text, in order, into the indexes of
// the runes there. n is how many runes text has.
func runeIndexes(text string, n int, offsets []int) []int {
	if n == len(text) || len(offsets) == 0 {
		return offsets
	}
	at, runes := 0, 0
	for k, off := range offsets {
		runes += utf8.RuneCountInString(text[at:off])
		at = off
		offsets[k] = runes
	}
	return offsets
}

// liveLines takes out of starts, each a token's byte offsets into text in
// order, those on a line where dead holds of every token's.
func liveLines(text string, starts [][]int, dead func(int) bool) {
	at := make([]int, len(starts))   // the next of each token's to read
	kept := make([]int, len(starts)) // how many of each token's are kept
	for {
		// The line of the earliest start left, up to its newline.
		first := -1
		for j, offs := range starts {
			if at[j] < len(offs) && (first < 0 || offs[at[j]] < first) {
				first = offs[at[j]]
			}
		}
		if first < 0 {
			break
		}
		end := len(text)
		if nl := strings.IndexByte(text[first:], '\n'); nl >= 0 {
			end = first + nl
		}
		live := false
		upTo := make([]int, len(starts))
		for j, offs := range starts {
			k := at[j]
			for k < len(offs) && offs[k] <= end {
				live = live || !dead(offs[k])
				k++
			}
			upTo[j] = k
		}
		for j, offs := range starts {
			if live {
				kept[j] += copy(offs[kept[j]:], offs[at[j]:upTo[j]])
			}
			at[j] = upTo[j]
		}
	}
	for j := range starts {
		starts[j] = starts[j][:kept[j]]
	}
}
