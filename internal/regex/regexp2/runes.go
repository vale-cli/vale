package regexp2

import (
	"sync/atomic"
	"unsafe"
)

// Vale: a page is asked of by every rule in turn, and each asking spelled
// the page out as runes again. The last few long texts are kept with their
// runes, known again by where they sit in memory: a text that is held
// can't be freed, so the same place and length is the same text.

// heldRunes is a text and its runes. Nothing writes to the runes.
type heldRunes struct {
	s string
	r []rune
}

// runesFloor is the length under which a text is spelled out each time.
const runesFloor = 512

var runesHeld [16]atomic.Pointer[heldRunes]

// Runes returns s as runes, which the caller must not write to: they may
// be the ones an earlier call was given.
func Runes(s string) []rune {
	if len(s) < runesFloor {
		return []rune(s)
	}
	p := unsafe.StringData(s)
	slot := &runesHeld[(uintptr(unsafe.Pointer(p))>>9^uintptr(len(s)))%uintptr(len(runesHeld))]
	if h := slot.Load(); h != nil && len(h.s) == len(s) && unsafe.StringData(h.s) == p {
		return h.r
	}
	r := []rune(s)
	slot.Store(&heldRunes{s: s, r: r})
	return r
}

// OneLine reports whether no match of the pattern can hold a newline, as
// far as the pattern's own shape says: false is no answer.
func (re *Regexp) OneLine() bool {
	return re.code.OneLine
}
