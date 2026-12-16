package check

import (
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/vale-cli/tengo/v2"

	rx "github.com/vale-cli/vale/v3/internal/regex"
)

// scriptRegex is what `vale.regex(p)` returns: a pattern with `find` and
// `match`, in the syntax an `existence` rule's tokens have.
type scriptRegex struct {
	tengo.ObjectImpl
	re      *rx.Regexp
	methods map[string]tengo.Object
}

func (r *scriptRegex) TypeName() string   { return "regex" }
func (r *scriptRegex) String() string     { return r.re.String() }
func (r *scriptRegex) Copy() tengo.Object { return r }

// IndexGet implements tengo.Object.
func (r *scriptRegex) IndexGet(index tengo.Object) (tengo.Object, error) {
	name, _ := tengo.ToString(index)
	if fn, ok := r.methods[name]; ok {
		return fn, nil
	}
	return tengo.UndefinedValue, nil
}

// valeRegex is `vale.regex(p)`.
func valeRegex(args ...tengo.Object) (tengo.Object, error) {
	if len(args) != 1 {
		return nil, tengo.ErrWrongNumArguments
	}
	expr, ok := args[0].(*tengo.String)
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	re, err := rx.Cached(expr.Value)
	if err != nil {
		return nil, fmt.Errorf("regex: %w", err)
	}
	r := &scriptRegex{re: re}
	r.methods = map[string]tengo.Object{
		"find":  &tengo.UserFunction{Name: "find", Value: r.find},
		"match": &tengo.UserFunction{Name: "match", Value: r.match},
	}
	return r, nil
}

// find is `re.find(s[, n])`: up to n matches, or all of them, each a list
// of its groups as `text.re_find` gives them. A group that took no part
// is undefined.
func (r *scriptRegex) find(args ...tengo.Object) (tengo.Object, error) {
	if len(args) < 1 || len(args) > 2 {
		return nil, tengo.ErrWrongNumArguments
	}
	s, ok := args[0].(*tengo.String)
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	n := -1
	if len(args) == 2 {
		if n, ok = tengo.ToInt(args[1]); !ok {
			return nil, tengo.ErrInvalidArgumentType{Name: "second", Expected: "int", Found: args[1].TypeName()}
		}
	}
	return matching(func() tengo.Object {
		found := bounded(r.re, s).FindAllStringSubmatchIndex(s.Value, n)
		at := byteOffsets(s.Value)
		matches := make([]tengo.Object, 0, len(found))
		for _, loc := range found {
			groups := make([]tengo.Object, 0, len(loc)/2)
			for i := 0; i+1 < len(loc); i += 2 {
				if loc[i] < 0 {
					groups = append(groups, tengo.UndefinedValue)
					continue
				}
				begin, end := at(loc[i]), at(loc[i+1])
				groups = append(groups, &tengo.ImmutableMap{Value: map[string]tengo.Object{
					"text":  &tengo.String{Value: s.Value[begin:end]},
					"begin": &tengo.Int{Value: int64(begin)},
					"end":   &tengo.Int{Value: int64(end)},
				}})
			}
			matches = append(matches, &tengo.ImmutableArray{Value: groups})
		}
		return &tengo.ImmutableArray{Value: matches}
	})
}

// match is `re.match(s)`: whether the pattern is anywhere in s.
func (r *scriptRegex) match(args ...tengo.Object) (tengo.Object, error) {
	if len(args) != 1 {
		return nil, tengo.ErrWrongNumArguments
	}
	s, ok := args[0].(*tengo.String)
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	return matching(func() tengo.Object {
		if bounded(r.re, s).FindAllStringIndex(s.Value, 1) != nil {
			return tengo.TrueValue
		}
		return tengo.FalseValue
	})
}

// bounded holds a search of a run's own text to the time the run has left.
func bounded(re *rx.Regexp, s *tengo.String) *rx.Regexp {
	if d, ok := deadlines.Load(s); ok {
		if at, isTime := d.(time.Time); isTime {
			return re.Within(max(time.Until(at), time.Millisecond))
		}
	}
	return re
}

// matching runs a search, and turns one that gave up, such as one out of
// time, into the script's error.
func matching(search func() tengo.Object) (tengo.Object, error) {
	var out tengo.Object
	var err error
	func() {
		defer func() {
			if p := recover(); p != nil {
				failed, ok := p.(*rx.MatchError)
				if !ok {
					panic(p)
				}
				err = fmt.Errorf("regex: %w", failed)
			}
		}()
		out = search()
	}()
	return out, err
}

// byteOffsets returns the byte a rune of s starts at. The engine counts in
// runes, and a script's `begin` and `end` are bytes.
func byteOffsets(s string) func(int) int {
	if len(s) == utf8.RuneCountInString(s) {
		return func(i int) int { return i }
	}
	starts := make([]int, 0, len(s)+1)
	for i := range s {
		starts = append(starts, i)
	}
	starts = append(starts, len(s))
	return func(i int) int { return starts[i] }
}
