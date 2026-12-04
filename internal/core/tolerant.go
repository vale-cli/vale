package core

import (
	"strings"
	"unicode/utf8"
)

// tolerant finds what the location pattern finds,
//
//	(?:^|\b|_) + quoteTolerantPattern(sub) + (?:_|\b|$)
//
// without the engine. The pattern has no literal for the engine to look
// for, since it opens on a choice of boundaries, so the engine tried every
// byte of the document, and a match that is not there costs the whole
// document: with a few thousand alerts on a long page that was most of the
// run. Here the text sub opens with is looked for as a literal and the rest
// is tried only where it is.
//
// cut says ctx is the tail of a longer text whose head is masked, so its
// start is not the start of the text: `^` does not hold there.
type tolerant struct {
	ctx  string
	sub  string
	head string // sub up to its first quote or line break
	any  string // the characters sub may open with, when head is empty
	cut  bool
}

// tolerable reports whether tolerant reads sub as the pattern does. The
// engine reads a broken byte as U+FFFD, so a sub holding one is left to it.
func tolerable(sub string) bool {
	return sub != "" && utf8.ValidString(sub) && !strings.ContainsRune(sub, utf8.RuneError)
}

func newTolerant(ctx, sub string, cut bool) *tolerant {
	t := &tolerant{ctx: ctx, sub: sub, cut: cut}
	if i := strings.IndexAny(sub, "'\"\n"); i < 0 {
		t.head = sub
	} else {
		t.head = sub[:i]
	}
	if t.head == "" {
		switch sub[0] {
		case '\'':
			t.any = "'‘’"
		case '"':
			t.any = "\"“”"
		default:
			t.any = "\n"
		}
	}
	return t
}

// wordByte is the engine's `\w`, which is ASCII's.
func wordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// boundary is the engine's `\b` at i.
func (t *tolerant) boundary(i int) bool {
	before := i > 0 && wordByte(t.ctx[i-1])
	after := i < len(t.ctx) && wordByte(t.ctx[i])
	return before != after
}

// body matches sub's bytes from si on at i and then the pattern's close,
// and returns where the match ends, or -1. A line break's run of
// indentation and quote markers is taken as long as it can be and given
// back a character at a time, as the engine would.
func (t *tolerant) body(i, si int) int {
	ctx, sub := t.ctx, t.sub
	for si < len(sub) {
		r, n := utf8.DecodeRuneInString(sub[si:])
		si += n
		switch r {
		case '\'', '"':
			if i >= len(ctx) {
				return -1
			}
			got, w := utf8.DecodeRuneInString(ctx[i:])
			if got == utf8.RuneError && w == 1 {
				return -1
			}
			ok := got == r
			if r == '\'' {
				ok = ok || got == '‘' || got == '’'
			} else {
				ok = ok || got == '“' || got == '”'
			}
			if !ok {
				return -1
			}
			i += w
		case '\n':
			if i >= len(ctx) || ctx[i] != '\n' {
				return -1
			}
			i++
			run := i
			for run < len(ctx) && (ctx[run] == ' ' || ctx[run] == '\t' || ctx[run] == '>') {
				run++
			}
			for ; run > i; run-- {
				if end := t.body(run, si); end >= 0 {
					return end
				}
			}
		default:
			if !strings.HasPrefix(ctx[i:], sub[si-n:si]) {
				return -1
			}
			i += n
		}
	}
	// (?:_|\b|$)
	switch {
	case i < len(ctx) && ctx[i] == '_':
		return i + 1
	case t.boundary(i), i == len(ctx):
		return i
	}
	return -1
}

// next is the pattern's first match that starts at or after from, or nil.
func (t *tolerant) next(from int) []int {
	ctx := t.ctx
	for q := from; q <= len(ctx); {
		// The next place sub's own text could begin.
		var j int
		if t.head != "" {
			j = strings.Index(ctx[q:], t.head)
		} else {
			j = strings.IndexAny(ctx[q:], t.any)
		}
		if j < 0 {
			return nil
		}
		q += j

		// A match that takes the `_` before it starts one sooner, so it is
		// tried first.
		if q > from && ctx[q-1] == '_' {
			if end := t.body(q, 0); end >= 0 {
				return []int{q - 1, end}
			}
		}
		if q == 0 && !t.cut || t.boundary(q) {
			if end := t.body(q, 0); end >= 0 {
				return []int{q, end}
			}
		}
		_, w := utf8.DecodeRuneInString(ctx[q:])
		q += w
	}
	return nil
}

// all is every match, as FindAllStringIndex(ctx, -1) gives them.
func (t *tolerant) all() [][]int {
	var out [][]int
	for from := 0; ; {
		fs := t.next(from)
		if fs == nil {
			return out
		}
		out = append(out, fs)
		from = fs[1]
	}
}
