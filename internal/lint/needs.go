package lint

import (
	"regexp"
	"regexp/syntax"
	"strings"
)

// needs is what a text must hold for a pattern to match it: one literal of
// each list. Searching for those is far cheaper than running the pattern, and
// most blocks hold none of a format's markers.
type needs [][]string

// needsOf reads pattern for the literals every match of it holds.
func needsOf(pattern string) needs {
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil
	}
	return clausesOf(re)
}

func clausesOf(re *syntax.Regexp) needs {
	switch re.Op { //nolint:exhaustive // nothing else holds a literal
	case syntax.OpLiteral:
		if re.Flags&syntax.FoldCase == 0 {
			return needs{{string(re.Rune)}}
		}
	case syntax.OpCapture, syntax.OpPlus:
		return clausesOf(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min > 0 {
			return clausesOf(re.Sub[0])
		}
	case syntax.OpConcat:
		var all needs
		for _, sub := range re.Sub {
			all = append(all, clausesOf(sub)...)
		}
		return all
	case syntax.OpAlternate:
		// One branch or another: a literal from each.
		var either []string
		for _, sub := range re.Sub {
			clauses := clausesOf(sub)
			if len(clauses) == 0 {
				return nil
			}
			either = append(either, longest(clauses)...)
		}
		return needs{either}
	}
	return nil
}

// longest is the clause whose shortest literal is the longest, the least
// likely to be in a text by chance.
func longest(clauses needs) []string {
	best, size := clauses[0], 0
	for _, clause := range clauses {
		short := len(clause[0])
		for _, lit := range clause {
			short = min(short, len(lit))
		}
		if short > size {
			best, size = clause, short
		}
	}
	return best
}

// in reports whether text holds what is needed.
func (n needs) in(text string) bool {
	for _, clause := range n {
		found := false
		for _, lit := range clause {
			if found = strings.Contains(text, lit); found {
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// sifted is a pattern run only on a text that holds what it needs.
type sifted struct {
	*regexp.Regexp

	needs needs
}

func sift(pattern string) sifted {
	return sifted{Regexp: regexp.MustCompile(pattern), needs: needsOf(pattern)}
}

func (p sifted) FindStringSubmatchIndex(s string) []int {
	if !p.needs.in(s) {
		return nil
	}
	return p.Regexp.FindStringSubmatchIndex(s)
}

func (p sifted) FindAllStringSubmatchIndex(s string, n int) [][]int {
	if !p.needs.in(s) {
		return nil
	}
	return p.Regexp.FindAllStringSubmatchIndex(s, n)
}
