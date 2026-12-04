package check

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A startHint says where in a block a token's match can start, from a
// literal the token cannot match without.
//
// A token with no literal to start from is tried at every character: an
// address is a run of letters before an `@`, and every word is a run of
// letters. Looked for from the `@` back, it is tried only where one is
// written. The places a hint gives hold every place a match can start, so
// asking the token at each of them, in order, finds what a search of the
// whole block does.
type startHint struct {
	// lit is the literal. With no class, a match starts where it does.
	lit string
	// class is the characters a match holds, one or more, before lit: it
	// then starts in the run of them that ends there.
	class *[256]bool
	// wide is the characters of the class beyond ASCII.
	wide []rune
	// none is a class that may be of no characters: a match can start
	// where the literal does too.
	none bool
	// eol is a run of the class that a line's end follows, with no
	// literal: a match starts in the run of them a line ends with.
	eol bool
	// after is what is written before any match: `(?<=\n)` opens the
	// token.
	after string
	// ends is a literal the text's end follows, `\z`: a match starts
	// where the text ends with it.
	ends bool
	// lines is a token that opens with `^`: a match starts where a line
	// does. first is one that opens with `\A`, or with `^` where that is
	// the start of the text alone.
	lines, first bool
	// plain is a token that opens with its literal as written, which the
	// engine finds as quickly itself.
	plain bool
}

// reManyLines finds the flag that has `^` match at each line's start.
var reManyLines = regexp.MustCompile(`\(\?[a-ln-z]*m`)

// reStartsPlainly is a rule's pattern, before its token, when a match of
// the pattern starts where the token's does and reads letters as written.
var reStartsPlainly = regexp.MustCompile(`^(?:\(\?[mns-]+\)|\(\?:|\\b)*$`)

// hintFor is the hint for a token in a template, or nil when it has none.
func hintFor(template, token string) *startHint {
	before, _, ok := strings.Cut(template, "%s")
	if !ok || !reStartsPlainly.MatchString(before) {
		return nil
	}
	if alternates(token) {
		return nil
	}

	switch {
	case strings.HasPrefix(token, `\A`):
		return &startHint{first: true}
	case strings.HasPrefix(token, "^"):
		many := reManyLines.MatchString(before)
		return &startHint{lines: many, first: !many}
	}

	// The lookarounds a token opens with match nothing, up to a lookahead
	// that says what a match starts with.
	i := 0
	for aheadLiteral(token, i) == "" {
		next := skipLook(token, i)
		if next == i {
			break
		}
		i = next
	}
	h := &startHint{plain: i == 0}
	if strings.HasPrefix(token, "(?<=") {
		// What a match follows, when that is written out.
		if end := groupEnd(token, 0); end > 0 && !quantified(token, end) {
			if lit, stop := literal(token[:end-1], len("(?<=")); stop == end-1 {
				h.after = lit
			}
		}
	}
	if i < len(token) && (token[i] == '[' || strings.HasPrefix(token[i:], "(?>[")) {
		// A run of a class, then the literal.
		atomic := token[i] == '('
		if atomic {
			i += 3
		}
		class, wide, end := plainClass(token, i)
		if class == nil || end >= len(token) || (token[end] != '+' && token[end] != '*') {
			return nil
		}
		h.none = token[end] == '*'
		i = end + 1
		if atomic {
			if i >= len(token) || token[i] != ')' {
				return nil
			}
			i++
		}
		h.class, h.wide = class, wide
		h.plain = false
		if !h.none && i < len(token) && token[i] == '$' && !quantified(token, i+1) && reManyLines.MatchString(before) {
			h.eol = true
			return h
		}
	}

	var lit strings.Builder
	ahead := false
	for i < len(token) {
		if part := aheadLiteral(token, i); part != "" {
			// What is looked ahead to is there, and what follows the
			// lookahead is read over it: the literal ends with it.
			lit.WriteString(part)
			h.plain, ahead = false, true
			break
		}
		if next := skipLook(token, i); next != i {
			i = next
			h.plain = false
			continue
		}
		part, next := literal(token, i)
		if next == i {
			break
		}
		lit.WriteString(part)
		i = next
	}
	if h.lit = lit.String(); h.lit == "" {
		return nil
	}
	if h.class == nil && strings.HasPrefix(token[i:], `\z`) && !quantified(token, i+2) {
		h.ends, h.plain = true, false
		return h
	}
	if h.class == nil && len(h.lit) < 2 && !ahead {
		// One character is what the engine looks for itself, where it is
		// not inside a lookahead.
		return nil
	}
	return h
}

// starts is each place in text a match can start, as byte offsets in
// order.
func (h *startHint) starts(text string) []int {
	if h.first {
		return []int{0}
	}
	var at []int
	if h.lines {
		at = append(at, 0)
		for from := 0; from < len(text); {
			i := strings.IndexByte(text[from:], '\n')
			if i < 0 {
				break
			}
			from += i + 1
			at = append(at, from)
		}
		return at
	}
	// run adds each place in the run of the class that ends at i, and i
	// too when the class may be of none, past the last place added.
	last := -1
	run := func(i int) {
		r := i
		for r > last+1 {
			if c := text[r-1]; c < utf8.RuneSelf {
				if !h.class[c] {
					break
				}
				r--
				continue
			}
			c, size := utf8.DecodeLastRuneInString(text[:r])
			if r-size <= last || !slices.Contains(h.wide, c) {
				break
			}
			r -= size
		}
		for r < i || (r == i && h.none && r > last) {
			if h.after == "" || strings.HasSuffix(text[:r], h.after) {
				at = append(at, r)
			}
			last = r
			if r == i {
				break
			}
			if text[r] < utf8.RuneSelf {
				r++
			} else {
				_, size := utf8.DecodeRuneInString(text[r:])
				r += size
			}
		}
	}
	if h.ends {
		if i := len(text) - len(h.lit); strings.HasSuffix(text, h.lit) && (h.after == "" || strings.HasSuffix(text[:i], h.after)) {
			at = append(at, i)
		}
		return at
	}
	if h.eol {
		for from := 0; from <= len(text); {
			end := len(text)
			if i := strings.IndexByte(text[from:], '\n'); i >= 0 {
				end = from + i
			}
			run(end)
			from = end + 1
		}
		return at
	}
	for from := 0; from < len(text); {
		i := strings.Index(text[from:], h.lit)
		if i < 0 {
			break
		}
		i += from
		from = i + 1
		if h.class == nil {
			if h.after == "" || strings.HasSuffix(text[:i], h.after) {
				at = append(at, i)
			}
			continue
		}
		run(i)
	}
	return at
}

// literal reads the characters written out in token from i, each sure to
// be there, and says where they end.
func literal(token string, i int) (string, int) {
	var lit strings.Builder
	for i < len(token) {
		c, width := token[i], 1
		switch {
		case c == '\\' && i+1 < len(token) && (isPunct(token[i+1]) || token[i+1] == '_'):
			c, width = token[i+1], 2
		case c == '\\' && i+1 < len(token) && (token[i+1] == 'n' || token[i+1] == 't'):
			c, width = escaped(token[i+1]), 2
		case isHintWord(c) || strings.IndexByte(`:/@#%&=,;!~<>"' -`, c) >= 0:
		default:
			width = 0
		}
		if width == 0 || quantified(token, i+width) {
			break
		}
		lit.WriteByte(c)
		i += width
	}
	return lit.String(), i
}

// escaped is the character `\n` or `\t` stands for.
func escaped(c byte) byte {
	if c == 'n' {
		return '\n'
	}
	return '\t'
}

// skipLook is the place in token after the one lookaround at i, which
// matches nothing, or i.
func skipLook(token string, i int) int {
	rest := token[i:]
	if !(strings.HasPrefix(rest, "(?<!") || strings.HasPrefix(rest, "(?<=") ||
		strings.HasPrefix(rest, "(?!") || strings.HasPrefix(rest, "(?=")) {
		return i
	}
	end := groupEnd(token, i)
	if end < 0 || quantified(token, end) {
		return i
	}
	return end
}

// aheadLiteral is the characters a lookahead at i opens with, each sure
// to be at the place the lookahead is asked.
func aheadLiteral(token string, i int) string {
	if !strings.HasPrefix(token[i:], "(?=") {
		return ""
	}
	end := groupEnd(token, i)
	if end < 0 || quantified(token, end) || alternates(token[i+3:end-1]) {
		return ""
	}
	lit, _ := literal(token[:end-1], i+3)
	return lit
}

// groupEnd is the place after the group that opens at i, or -1.
func groupEnd(token string, i int) int {
	depth, class := 0, false
	for ; i < len(token); i++ {
		switch c := token[i]; {
		case c == '\\':
			i++
		case class:
			class = c != ']'
		case c == '[':
			class = true
			if i+1 < len(token) && token[i+1] == '^' {
				i++
			}
			if i+1 < len(token) && token[i+1] == ']' {
				i++
			}
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// alternates reports whether a token is a choice between patterns, which
// have no one start.
func alternates(token string) bool {
	depth, class := 0, false
	for i := 0; i < len(token); i++ {
		switch c := token[i]; {
		case c == '\\':
			i++
		case class:
			class = c != ']'
		case c == '[':
			class = true
			if i+1 < len(token) && token[i+1] == '^' {
				i++
			}
			if i+1 < len(token) && token[i+1] == ']' {
				i++
			}
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == '|' && depth == 0:
			return true
		}
	}
	return false
}

// blankClass is the class of space that is not a newline, as written.
const blankClass = `[^\S\n]`

// plainClass reads the class that opens at i when it lists ASCII
// characters and ranges of them and nothing else, and says where it ends.
func plainClass(token string, i int) (*[256]bool, []rune, int) {
	if i >= len(token) || token[i] != '[' {
		return nil, nil, 0
	}
	if strings.HasPrefix(token[i:], blankClass) {
		// Space within a line: what `\s` is, less the newline.
		var set [256]bool
		for _, c := range " \t\f\r" {
			set[c] = true
		}
		return &set, nil, i + len(blankClass)
	}
	i++
	if i < len(token) && token[i] == '^' {
		return nil, nil, 0
	}
	var (
		set  [256]bool
		wide []rune
	)
	some := false
	for i < len(token) && token[i] != ']' {
		c := token[i]
		switch {
		case c == '\\' && i+1 < len(token) && isPunct(token[i+1]):
			c = token[i+1]
			i++
		case c == '\\' && i+1 < len(token) && (token[i+1] == 'n' || token[i+1] == 't'):
			c = escaped(token[i+1])
			i++
		case c == '\\' && i+5 < len(token) && token[i+1] == 'u':
			// One character beyond ASCII, by its number.
			n, err := strconv.ParseUint(token[i+2:i+6], 16, 32)
			if err != nil || n < utf8.RuneSelf || (i+6 < len(token) && token[i+6] == '-') {
				return nil, nil, 0
			}
			wide = append(wide, rune(n)) //nolint:gosec // four hex digits
			i += 6
			some = true
			continue
		case c == '\\' || c == '[' || c >= 0x80:
			return nil, nil, 0
		}
		if i+2 < len(token) && token[i+1] == '-' && token[i+2] != ']' {
			hi := token[i+2]
			if hi == '\\' || hi >= 0x80 || hi < c {
				return nil, nil, 0
			}
			for b := int(c); b <= int(hi); b++ {
				set[b] = true
			}
			i += 3
		} else {
			set[c] = true
			i++
		}
		some = true
	}
	if !some || i >= len(token) {
		return nil, nil, 0
	}
	return &set, wide, i + 1
}

// quantified reports whether what ends at i is repeated or optional, and
// so not sure to be there.
func quantified(token string, i int) bool {
	return i < len(token) && strings.IndexByte("?*+{", token[i]) >= 0
}

func isHintWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// isPunct is an ASCII character a backslash makes a literal of, and not a
// class or an anchor.
func isPunct(c byte) bool {
	return c < 0x80 && !isHintWord(c) && c > ' '
}
