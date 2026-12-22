package regex

import (
	"encoding/binary"
	"fmt"
	"regexp/syntax"
	"slices"
	"sync"
	"sync/atomic"
)

// A dfa answers whether an ASCII text holds a match, one table lookup per
// byte. Its states are built as texts reach them, from the program the
// standard library compiles, and it stops for good when they cost
// too much.
type dfa struct {
	prog  *syntax.Prog
	class [128]uint8 // a byte's column
	bytes []rune     // a byte of each column
	start *dfaState

	mu     sync.Mutex // held to add a state
	states map[string]*dfaState
	cells  int
	work   int
	full   atomic.Bool
}

// A dfaState is where a search can be between two bytes.
type dfaState struct {
	pending []uint32 // the instructions to go on from, in order
	last    rune     // stands for the byte before: -1, '\n', 'a', or ' '
	next    []atomic.Pointer[dfaState]
}

const (
	// dfaCells caps one pattern's table, dfaInsts the program it is built
	// from, and dfaWork the instructions read to build it.
	dfaCells = 1 << 14
	dfaInsts = 1 << 13
	dfaWork  = 1 << 21
)

// dfaMatched is the state of a search that has found a match.
var dfaMatched = &dfaState{}

// newDFA returns a dfa for a parsed pattern, or nil when it is too large.
func newDFA(tree *syntax.Regexp) *dfa {
	prog, err := syntax.Compile(tree.Simplify())
	if err != nil || len(prog.Inst) > dfaInsts {
		return nil
	}
	d := &dfa{prog: prog, states: map[string]*dfaState{}}
	d.classify()
	d.start = d.state(nil, -1)
	return d
}

// classify gives a column to each set of bytes the program can't tell apart.
func (d *dfa) classify() {
	count := 1
	split := func(in func(rune) bool) {
		moved := map[uint8]uint8{}
		var kept [128]bool
		for c := range d.class {
			if !in(rune(c)) {
				kept[d.class[c]] = true
			}
		}
		for c := range d.class {
			old := d.class[c]
			if !in(rune(c)) || !kept[old] {
				continue
			}
			if _, ok := moved[old]; !ok {
				moved[old] = uint8(count) //nolint:gosec // at most 128
				count++
			}
			d.class[c] = moved[old]
		}
	}

	split(func(r rune) bool { return r == '\n' })
	split(syntax.IsWordChar)
	seen := map[string]bool{}
	for i := range d.prog.Inst {
		inst := &d.prog.Inst[i]
		if !takesRune(inst) {
			continue
		}
		key := fmt.Sprint(inst.Op, inst.Arg, inst.Rune)
		if !seen[key] {
			seen[key] = true
			split(func(r rune) bool { return takes(inst, r) })
		}
	}

	d.bytes = make([]rune, count)
	for c := range d.class {
		d.bytes[d.class[c]] = rune(c)
	}
}

func takesRune(inst *syntax.Inst) bool {
	switch inst.Op { //nolint:exhaustive // the rest take no text
	case syntax.InstRune, syntax.InstRune1, syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
		return true
	default:
		return false
	}
}

func takes(inst *syntax.Inst, r rune) bool {
	switch inst.Op { //nolint:exhaustive // the rest take no text
	case syntax.InstRuneAny:
		return true
	case syntax.InstRuneAnyNotNL:
		return r != '\n'
	default:
		return inst.MatchRune(r)
	}
}

// match reports whether s, which must be ASCII, holds a match. The second
// result is false when the table is full and there is no answer.
func (d *dfa) match(s string) (bool, bool) {
	if d.full.Load() {
		return false, false
	}
	at := d.start
	for i := 0; i < len(s); i++ {
		column := d.class[s[i]&0x7f]
		to := at.next[column].Load()
		if to == nil {
			if to = d.step(at, int(column)); to == nil {
				return false, false
			}
		}
		if to == dfaMatched {
			return true, true
		}
		at = to
	}
	end := len(d.bytes)
	to := at.next[end].Load()
	if to == nil {
		if to = d.step(at, end); to == nil {
			return false, false
		}
	}
	return to == dfaMatched, true
}

// step builds the state that a column leads to; the column past the last is
// the end of the text. It returns nil when the table is full.
func (d *dfa) step(from *dfaState, column int) *dfaState {
	d.mu.Lock()
	defer d.mu.Unlock()
	if to := from.next[column].Load(); to != nil {
		return to
	}
	if d.work > dfaWork {
		d.stop()
		return nil
	}

	r := rune(-1)
	if column < len(d.bytes) {
		r = d.bytes[column]
	}
	holds := syntax.EmptyOpContext(from.last, r)

	// A match can begin anywhere, so the program's start is always pending.
	stack := append(slices.Clone(from.pending), uint32(d.prog.Start)) //nolint:gosec // an index
	seen := make([]bool, len(d.prog.Inst))
	var pending []uint32
	for len(stack) > 0 {
		pc := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[pc] {
			continue
		}
		seen[pc] = true
		d.work++

		switch inst := &d.prog.Inst[pc]; inst.Op {
		case syntax.InstMatch:
			from.next[column].Store(dfaMatched)
			return dfaMatched
		case syntax.InstAlt, syntax.InstAltMatch:
			stack = append(stack, inst.Out, inst.Arg)
		case syntax.InstCapture, syntax.InstNop:
			stack = append(stack, inst.Out)
		case syntax.InstEmptyWidth:
			if syntax.EmptyOp(inst.Arg)&^holds == 0 { //nolint:gosec // a set of flags
				stack = append(stack, inst.Out)
			}
		case syntax.InstFail:
		case syntax.InstRune, syntax.InstRune1, syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
			if r >= 0 && takes(inst, r) {
				pending = append(pending, inst.Out)
			}
		}
	}

	last := ' '
	switch {
	case r == '\n':
		last = '\n'
	case syntax.IsWordChar(r):
		last = 'a'
	}
	slices.Sort(pending)
	to := d.state(slices.Compact(pending), last)
	if to != nil {
		from.next[column].Store(to)
	}
	return to
}

// state returns the state for a position, adding it when it is new.
func (d *dfa) state(pending []uint32, last rune) *dfaState {
	key := binary.AppendVarint(nil, int64(last))
	for _, pc := range pending {
		key = binary.LittleEndian.AppendUint32(key, pc)
	}
	if known, ok := d.states[string(key)]; ok {
		return known
	}
	width := len(d.bytes) + 1
	if d.cells += width; d.cells > dfaCells {
		d.stop()
		return nil
	}
	added := &dfaState{pending: pending, last: last, next: make([]atomic.Pointer[dfaState], width)}
	d.states[string(key)] = added
	return added
}

// stop ends the table: whatever is asked next is asked elsewhere.
func (d *dfa) stop() {
	d.full.Store(true)
	d.states = nil
}
