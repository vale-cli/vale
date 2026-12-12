package check

import (
	"errors"
	"fmt"
	"strings"

	"github.com/vale-cli/tengo/v2"
)

// A pattern is what `vale.finder` looks for in a list of tokens, each a map
// of whatever its script put there. It is a list headed by its kind:
//
//	["seq", [p, ...]]      each in turn
//	["first", [p, ...]]    the first that matches
//	["longest", [p, ...]]  the one that takes the most, the later of equals
//	["all", [p, ...]]      all of them here, taking what the longest takes
//	["opt", p]             p, or nothing
//	["many", p, n]         p over and over, n times at the least
//	["within", [p, ...]]   the first, then each of the rest inside the last
//	["not", p]             one token, where p does not match
//	["any"]                one token
//	["start", p]           nothing, at the first place p matches in the span
//	["end", p]             nothing, at or after the last place p matches
//
// and one token is asked for by a field of its:
//
//	["is", field, value]     it is value
//	["like", field, text]    in lowercase, it is text
//	["in", field, [v, ...]]  it is one of these
//	["among", field, [...]]  in lowercase, it is one of these
//	["has", field, bits]     it has every one of bits
//	["some", field, bits]    it has one of bits
//	["set", field]           the token has it
//	["test", f]              f(token) says so
//	["test_at", f]           f(tokens, index) says so
type pattern struct {
	kind   patKind
	kids   []*pattern
	field  string
	text   string
	isText bool
	num    int64
	value  tengo.Object
	list   []tengo.Object
	set    map[string]struct{}
	// id tells a pattern that asks the script from the others that do.
	id int
}

type patKind = uint8

const (
	patSeq patKind = iota
	patFirst
	patLongest
	patAll
	patOpt
	patMany
	patWithin
	patNot
	patAny
	patStart
	patEnd
	patIs
	patLike
	patIn
	patAmong
	patHas
	patSome
	patSet
	patTest
	patTestAt
)

var patKinds = map[string]patKind{
	"seq": patSeq, "first": patFirst, "longest": patLongest, "all": patAll,
	"opt": patOpt, "many": patMany, "within": patWithin, "not": patNot,
	"any": patAny, "start": patStart, "end": patEnd, "is": patIs,
	"like": patLike, "in": patIn, "among": patAmong, "has": patHas,
	"some": patSome, "set": patSet, "test": patTest, "test_at": patTestAt,
}

// maxPatternDepth is how far a pattern may nest.
const maxPatternDepth = 200

var errPattern = errors.New("finder: a pattern is a list headed by its kind")

func items(o tengo.Object) ([]tengo.Object, bool) {
	switch a := o.(type) {
	case *tengo.Array:
		return a.Value, true
	case *tengo.ImmutableArray:
		return a.Value, true
	}
	return nil, false
}

func fields(o tengo.Object) (map[string]tengo.Object, bool) {
	switch m := o.(type) {
	case *tengo.Map:
		return m.Value, true
	case *tengo.ImmutableMap:
		return m.Value, true
	}
	return nil, false
}

// newPattern reads a pattern from what a script wrote.
func newPattern(o tengo.Object, ids *int, depth int) (*pattern, error) {
	a, ok := items(o)
	if !ok || len(a) == 0 || depth > maxPatternDepth {
		return nil, errPattern
	}
	name, _ := a[0].(*tengo.String)
	if name == nil {
		return nil, errPattern
	}
	kind, known := patKinds[name.Value]
	if !known {
		return nil, fmt.Errorf("finder: no pattern is a '%s'", name.Value)
	}
	p := &pattern{kind: kind}
	bad := fmt.Errorf("finder: '%s' is not written that way", name.Value)

	switch kind {
	case patSeq, patFirst, patLongest, patAll, patWithin:
		if len(a) != 2 {
			return nil, bad
		}
		kids, isList := items(a[1])
		if !isList || (kind == patWithin && len(kids) == 0) {
			return nil, bad
		}
		for _, k := range kids {
			kid, err := newPattern(k, ids, depth+1)
			if err != nil {
				return nil, err
			}
			p.kids = append(p.kids, kid)
		}
	case patOpt, patNot, patStart, patEnd, patMany:
		if (kind == patMany && len(a) != 3) || (kind != patMany && len(a) != 2) {
			return nil, bad
		}
		kid, err := newPattern(a[1], ids, depth+1)
		if err != nil {
			return nil, err
		}
		p.kids = []*pattern{kid}
		if kind == patMany {
			n, isInt := a[2].(*tengo.Int)
			if !isInt {
				return nil, bad
			}
			p.num = n.Value
		}
	case patAny:
	case patTest, patTestAt:
		if len(a) != 2 || !a[1].CanCall() {
			return nil, bad
		}
		p.value, p.id = a[1], *ids
		*ids++
	default:
		if len(a) < 2 {
			return nil, bad
		}
		field, isText := a[1].(*tengo.String)
		if !isText || (kind == patSet) != (len(a) == 2) || len(a) > 3 {
			return nil, bad
		}
		p.field = field.Value
		if kind == patSet {
			break
		}
		switch v := a[2].(type) {
		case *tengo.String:
			p.text, p.isText = v.Value, true
		case *tengo.Int:
			p.num = v.Value
		}
		p.value = a[2]
		switch kind {
		case patLike:
			if !p.isText {
				return nil, bad
			}
		case patHas, patSome:
			if _, isInt := a[2].(*tengo.Int); !isInt {
				return nil, bad
			}
		case patIn, patAmong:
			list, isList := items(a[2])
			if !isList {
				return nil, bad
			}
			p.list = list
		}
	}
	return p, nil
}

// smallList is the longest list read through, one by one, for a value.
const smallList = 8

// holds reports whether text is in the pattern's list.
func (p *pattern) holds(text string) bool {
	if len(p.list) <= smallList {
		for _, v := range p.list {
			if s, ok := v.(*tengo.String); ok && s.Value == text {
				return true
			}
		}
		return false
	}
	if p.set == nil {
		p.set = make(map[string]struct{}, len(p.list))
		for _, v := range p.list {
			if s, ok := v.(*tengo.String); ok {
				p.set[s.Value] = struct{}{}
			}
		}
	}
	_, ok := p.set[text]
	return ok
}

// asked is a test a script was asked: the pattern, and the token.
type asked struct{ id, at int }

// finder is a search under way: `vale.finder` makes one, and each call to
// it goes on until the search is over or a test is the script's to make.
type finder struct {
	tengo.ObjectImpl
	// tokens is the script's list, read a token at a time: a rule may
	// look in a small part of a long one.
	tokens []tengo.Object
	root   *pattern
	// err is a token that was no map.
	err error
	// lo and hi are the span each token is in, or one span for them all.
	lo, hi   []int
	low, top int
	// places is where to look, or nil for everywhere; each is whether
	// every match is wanted, the empty and the overlapping too.
	places []int
	each   bool

	answers map[asked]bool
	// pending is the test the script is making, and of is its pattern.
	pending *asked
	of      *pattern

	next, unit, last int
	out              []tengo.Object
	done             bool
}

func (f *finder) TypeName() string { return "finder" }
func (f *finder) String() string   { return "<finder>" }
func (f *finder) CanCall() bool    { return true }

// span is the stretch of tokens the one at i is read in.
func (f *finder) span(i int) (int, int) {
	lo, hi := f.low, f.top
	if f.lo != nil {
		lo = f.lo[i]
	}
	if f.hi != nil {
		hi = f.hi[i]
	}
	if lo < 0 {
		lo = 0
	}
	if hi > len(f.tokens) {
		hi = len(f.tokens)
	}
	return lo, hi
}

// Call goes on with the search: with the answer to the test it asked for,
// when it asked. It returns the matches, each [start, end, lo, hi], or the
// next test: {test, at, tokens}, where tokens says the test is given the
// tokens and the index and not the token.
func (f *finder) Call(args ...tengo.Object) (tengo.Object, error) {
	if f.pending != nil {
		if len(args) != 1 {
			return nil, tengo.ErrWrongNumArguments
		}
		f.answers[*f.pending] = !args[0].IsFalsy()
		f.pending = nil
	} else if len(args) != 0 {
		return nil, tengo.ErrWrongNumArguments
	}

	count := len(f.tokens)
	if f.places != nil {
		count = len(f.places)
	}
	for !f.done && f.next < count {
		i := f.next
		if f.places != nil {
			i = f.places[i]
		}
		// The place after the last token is one too, in a single span.
		if i < 0 || i > len(f.tokens) || (i == len(f.tokens) && (f.lo != nil || f.hi != nil)) {
			f.next++
			continue
		}
		lo, hi := f.span(i)
		if !f.each && lo != f.unit {
			f.unit, f.last = lo, lo
		}
		s, e, ok := f.match(f.root, lo, hi, i)
		if f.err != nil {
			return nil, f.err
		}
		if f.pending != nil {
			return &tengo.ImmutableMap{Value: map[string]tengo.Object{
				"test":   f.of.value,
				"at":     &tengo.Int{Value: int64(f.pending.at)},
				"tokens": boolObject(f.of.kind == patTestAt),
			}}, nil
		}
		f.next++
		if !ok || (!f.each && s < f.last) {
			continue
		}
		f.last = e
		if e == s && !f.each {
			continue
		}
		f.out = append(f.out, &tengo.Array{Value: []tengo.Object{
			&tengo.Int{Value: int64(s)}, &tengo.Int{Value: int64(e)},
			&tengo.Int{Value: int64(lo)}, &tengo.Int{Value: int64(hi)},
		}})
	}
	f.done = true
	return &tengo.Array{Value: f.out}, nil
}

// match is p at tokens[cur], reading tokens[lo:hi] and no more: what it
// took, [s, e). A caller stops when a test is left pending.
func (f *finder) match(p *pattern, lo, hi, cur int) (s, e int, ok bool) { //nolint:gocyclo,nonamedreturns // one case a kind
	switch p.kind {
	case patSeq:
		at := cur
		for _, k := range p.kids {
			ks, ke, found := f.match(k, lo, hi, at)
			if !found || f.pending != nil {
				return 0, 0, false
			}
			if ke > ks {
				at = ke
			}
		}
		return cur, at, true
	case patFirst, patLongest:
		for _, k := range p.kids {
			ks, ke, found := f.match(k, lo, hi, cur)
			if f.pending != nil {
				return 0, 0, false
			}
			if !found {
				continue
			}
			if p.kind == patFirst {
				return ks, ke, true
			}
			if !ok || ke-ks >= e-s {
				s, e, ok = ks, ke, true
			}
		}
		return s, e, ok
	case patAll:
		for _, k := range p.kids {
			ks, ke, found := f.match(k, lo, hi, cur)
			if !found || f.pending != nil {
				return 0, 0, false
			}
			if !ok || ke-ks > e-s {
				s, e, ok = ks, ke, true
			}
		}
		return s, e, ok
	case patOpt:
		ks, ke, found := f.match(p.kids[0], lo, hi, cur)
		if f.pending != nil {
			return 0, 0, false
		}
		if !found {
			return cur, cur, true
		}
		return ks, ke, true
	case patMany:
		at := cur
		for count := int64(0); ; count++ {
			ks, ke, found := f.match(p.kids[0], lo, hi, at)
			if f.pending != nil {
				return 0, 0, false
			}
			if !found {
				return cur, at, count >= p.num
			}
			if ke == ks {
				return cur, at, true
			}
			at = ke
		}
	case patWithin:
		s, e, ok = f.match(p.kids[0], lo, hi, cur)
		for _, k := range p.kids[1:] {
			if !ok || f.pending != nil {
				return 0, 0, false
			}
			found := false
			var ks, ke int
			for i := s; i < e && !found; i++ {
				ks, ke, found = f.match(k, s, e, i)
				if f.pending != nil {
					return 0, 0, false
				}
			}
			s, e, ok = ks, ke, found
		}
		return s, e, ok && f.pending == nil
	case patStart:
		for i := lo; i < hi; i++ {
			_, _, found := f.match(p.kids[0], lo, hi, i)
			if f.pending != nil {
				return 0, 0, false
			}
			if found {
				return cur, cur, i == cur
			}
		}
		return 0, 0, false
	case patEnd:
		for i := hi - 1; i >= lo; i-- {
			_, _, found := f.match(p.kids[0], lo, hi, i)
			if f.pending != nil {
				return 0, 0, false
			}
			if found {
				return cur, cur, cur >= i
			}
		}
		return 0, 0, false
	}

	if cur >= hi || cur < 0 {
		return 0, 0, false
	}
	if p.kind == patNot {
		_, _, found := f.match(p.kids[0], lo, hi, cur)
		return cur, cur + 1, !found && f.pending == nil
	}
	return cur, cur + 1, f.token(p, cur)
}

// token reports whether the token at cur is what p asks for.
func (f *finder) token(p *pattern, cur int) bool {
	switch p.kind {
	case patAny:
		return true
	case patTest, patTestAt:
		key := asked{p.id, cur}
		answer, known := f.answers[key]
		if !known {
			f.pending, f.of = &key, p
		}
		return answer
	}

	token, isMap := fields(f.tokens[cur])
	if !isMap {
		f.err = tengo.ErrInvalidArgumentType{Name: "first", Expected: "array of maps", Found: f.tokens[cur].TypeName()}
		return false
	}
	v, has := token[p.field]
	if !has || v == tengo.UndefinedValue {
		return false
	}
	if p.kind == patSet {
		return true
	}
	if n, isInt := v.(*tengo.Int); isInt {
		switch p.kind {
		case patHas:
			return n.Value&p.num == p.num
		case patSome:
			return n.Value&p.num != 0
		case patIs:
			return !p.isText && p.value.Equals(v)
		}
		return false
	}
	text, isText := v.(*tengo.String)
	if !isText {
		return p.kind == patIs && p.value.Equals(v)
	}
	switch p.kind {
	case patIs:
		return p.isText && text.Value == p.text
	case patLike:
		return lowered(text.Value) == p.text
	case patIn:
		return p.holds(text.Value)
	case patAmong:
		return p.holds(lowered(text.Value))
	}
	return false
}

// lowered is s in lowercase, which most text is already.
func lowered(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 0x80 || (c >= 'A' && c <= 'Z') {
			return strings.ToLower(s)
		}
	}
	return s
}

// ints reads a list of whole numbers.
func ints(o tengo.Object) ([]int, bool) {
	a, ok := items(o)
	if !ok {
		return nil, false
	}
	out := make([]int, len(a))
	for i, v := range a {
		n, isInt := v.(*tengo.Int)
		if !isInt {
			return nil, false
		}
		out[i] = int(n.Value)
	}
	return out, true
}

// readPattern is a pattern read already, for the searches after the first.
type readPattern struct {
	tengo.ObjectImpl
	root  *pattern
	tests int
}

func (p *readPattern) TypeName() string { return "pattern" }
func (p *readPattern) String() string   { return "<pattern>" }

// valePattern is `vale.pattern(p)`: p as `vale.finder` takes it, read once
// for a rule that looks for it in every block.
func valePattern(args ...tengo.Object) (tengo.Object, error) {
	if len(args) != 1 {
		return nil, tengo.ErrWrongNumArguments
	}
	read := &readPattern{}
	root, err := newPattern(args[0], &read.tests, 0)
	if err != nil {
		return nil, err
	}
	read.root = root
	return read, nil
}

// valeFinder is `vale.finder(tokens, pattern, lo, hi[, places[, each]])`:
// a search of tokens for pattern, to call until it returns its matches.
//
// lo and hi are the span a match is read in: two numbers, or a list of
// each, a token's span being lo[i] to hi[i]. places is the tokens to look
// from, in order, and every one in a span when it is undefined. A match that starts
// inside the one before it in its span is dropped, and so is one of no
// tokens, unless each is true.
func valeFinder(args ...tengo.Object) (tengo.Object, error) {
	if len(args) < 4 || len(args) > 6 {
		return nil, tengo.ErrWrongNumArguments
	}
	list, ok := items(args[0])
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "array", Found: args[0].TypeName()}
	}
	f := &finder{tokens: list, unit: -1}
	read, isRead := args[1].(*readPattern)
	if !isRead {
		made, err := valePattern(args[1])
		if err != nil {
			return nil, err
		}
		read, _ = made.(*readPattern)
	}
	f.root = read.root
	if read.tests > 0 {
		f.answers = map[asked]bool{}
	}

	for i, into := range []struct {
		each *[]int
		one  *int
	}{{&f.lo, &f.low}, {&f.hi, &f.top}} {
		arg := args[2+i]
		if n, isInt := arg.(*tengo.Int); isInt {
			*into.one = int(n.Value)
			continue
		}
		each, isList := ints(arg)
		if !isList || len(each) != len(list) {
			return nil, errors.New("finder: a span is a number, or a list of one for each token")
		}
		*into.each = each
	}
	if len(args) > 4 && args[4] != tengo.UndefinedValue {
		if f.places, ok = ints(args[4]); !ok {
			return nil, tengo.ErrInvalidArgumentType{Name: "fifth", Expected: "array of ints", Found: args[4].TypeName()}
		}
		if f.places == nil {
			f.places = []int{}
		}
	}
	f.each = len(args) > 5 && !args[5].IsFalsy()
	if f.places == nil && f.lo == nil && f.hi == nil {
		// One span: its tokens are the places.
		lo, hi := f.span(0)
		f.places = make([]int, 0, max(hi-lo, 0))
		for i := lo; i < hi; i++ {
			f.places = append(f.places, i)
		}
	}
	return f, nil
}
