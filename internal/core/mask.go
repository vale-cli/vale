package core

import (
	"regexp"
	"strings"
	"unsafe"
)

// maskSpan is the part of ctx maskMatch masks for a match found at hit: the
// match there, or its first occurrence when hit is not where it was found.
func maskSpan(ctx, match string, hit int) (int, int, bool) {
	end := hit + len(match)
	if hit >= 0 && hit <= len(ctx) && strings.Contains(match, "\n") &&
		(end > len(ctx) || ctx[hit:end] != match) {
		// A wrapped match reads past the source's indentation or quote
		// markers, so the text at hit is longer than the match.
		pat := regexp.MustCompile(`^` + quoteTolerantPattern(match))
		if fs := pat.FindStringIndex(ctx[hit:]); fs != nil {
			end = hit + fs[1]
			match = ctx[hit:end]
		}
	}
	if hit < 0 || end > len(ctx) || ctx[hit:end] != match {
		idx := strings.Index(ctx, match)
		if idx < 0 {
			return 0, 0, false
		}
		return idx, idx + len(match), true
	}
	return hit, end, true
}

// maskMatch masks the match at hit in ctx, rune for rune, or its first
// occurrence when hit is not where it was found.
func maskMatch(ctx, match string, hit int) string {
	from, to, ok := maskSpan(ctx, match, hit)
	if !ok {
		return ctx
	}
	return ctx[:from] + strings.Map(func(r rune) rune {
		if r != '\n' {
			return '#'
		}
		return r
	}, ctx[from:to]) + ctx[to:]
}

// same reports whether a and b are one string: the same bytes in memory.
func same(a, b string) bool {
	return len(a) == len(b) && unsafe.StringData(a) == unsafe.StringData(b)
}

// A liveMask is a match masked in the live context: where it starts, and
// the bytes the mask is written over.
type liveMask struct {
	from  int
	saved string
}

// SetLiveContext tells the file that a context over these bytes may be
// written to.
//
// A check's alerts in a block each mask their match in the context, so that
// the next is not found where the last was, and the masks last for the
// block. Made as strings, each mask was a new copy of the page: with a
// thousand alerts on a page of a megabyte, a gigabyte copied. A markup
// page's context is already the walker's own bytes, which it masks as it
// reads; a check's masks are written over those while one of its alerts is
// placed, and taken off again after, so that no other check sees them.
func (f *File) SetLiveContext(ctx []byte) {
	f.liveCtx = ctx
}

// live reports whether ctx is the live context.
func (f *File) live(ctx string) bool {
	return len(f.liveCtx) > 0 && len(ctx) == len(f.liveCtx) &&
		unsafe.StringData(ctx) == unsafe.SliceData(f.liveCtx)
}

// maskLive masks from:to of the live context for check, until the block
// ends. Only a span of single bytes can be: a mask is a byte for a rune.
func (f *File) maskLive(check string, from, to int) bool {
	for i := from; i < to; i++ {
		if f.liveCtx[i] >= 0x80 {
			return false
		}
	}
	if f.liveMasks == nil {
		f.liveMasks = map[string][]liveMask{}
	}
	m := liveMask{from, string(f.liveCtx[from:to])}
	f.liveMasks[check] = append(f.liveMasks[check], m)
	f.writeMask(m)
	return true
}

func (f *File) writeMask(m liveMask) {
	for i := range len(m.saved) {
		if m.saved[i] != '\n' {
			f.liveCtx[m.from+i] = '#'
		}
	}
}

// showMasks writes check's masks into the live context, and hideMasks takes
// them off, last first: a later mask may lie over an earlier one.
func (f *File) showMasks(check string) {
	for _, m := range f.liveMasks[check] {
		f.writeMask(m)
	}
}

func (f *File) hideMasks(check string) {
	masks := f.liveMasks[check]
	for i := len(masks) - 1; i >= 0; i-- {
		copy(f.liveCtx[masks[i].from:], masks[i].saved)
	}
}
