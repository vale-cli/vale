package nlp

import (
	"sort"
	"sync"
)

// inlineIndex is a block's inline elements in the order they begin, so
// the ones around a place are found without reading them all: a table of
// a thousand rows holds thousands, and each match in it asked every one.
type inlineIndex struct {
	mu sync.Mutex
	// of is the elements the index was made from.
	of []Inline
	// order is their indexes by where each begins, and maxEnd the furthest
	// end among those up to each.
	order  []int32
	maxEnd []int
}

// inlineIndexMin is the fewest elements worth an index.
const inlineIndexMin = 16

// InlineAround calls yield with each inline element of the block that
// begins at or before at and ends after it, until yield returns false.
func (b Block) InlineAround(at int, yield func(Inline) bool) {
	if b.spans == nil || len(b.Inline) < inlineIndexMin {
		for _, in := range b.Inline {
			if in.Begin <= at && in.End > at && !yield(in) {
				return
			}
		}
		return
	}
	ix := b.spans
	ix.mu.Lock()
	if len(ix.of) != len(b.Inline) || &ix.of[0] != &b.Inline[0] {
		ix.of = b.Inline
		ix.order = make([]int32, len(b.Inline))
		for i := range ix.order {
			ix.order[i] = int32(i)
		}
		sort.SliceStable(ix.order, func(i, j int) bool {
			return b.Inline[ix.order[i]].Begin < b.Inline[ix.order[j]].Begin
		})
		ix.maxEnd = make([]int, len(ix.order))
		furthest := 0
		for k, i := range ix.order {
			furthest = max(furthest, b.Inline[i].End)
			ix.maxEnd[k] = furthest
		}
	}
	order, maxEnd := ix.order, ix.maxEnd
	ix.mu.Unlock()

	// The last that begins at or before at, and back from it while any
	// before could still reach at.
	k := sort.Search(len(order), func(k int) bool { return b.Inline[order[k]].Begin > at }) - 1
	for ; k >= 0 && maxEnd[k] > at; k-- {
		if in := b.Inline[order[k]]; in.End > at && !yield(in) {
			return
		}
	}
}
