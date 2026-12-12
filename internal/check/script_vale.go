package check

import (
	"fmt"
	"regexp"
	"sort"
	"sync"
	"unicode"

	"github.com/vale-cli/tengo/v2"
)

// valeModule is what a script gets from `import("vale")`: helpers written
// here, so a rule calls one where it would have carried its own.
//
//   - width(s): how many columns s takes in a fixed-width font.
//   - pairs(text, open, close[, skip]): what opens and never closes, and
//     what closes something else or nothing.
//   - kept(name, text) and keep(name, text, value): what a rule worked out
//     about a text, for the rules that read it next.
//   - needs(name, text, keys): the rule has nothing to find in a text whose
//     kept value has none of keys, and is not run on one.
//   - finder(tokens, pattern, lo, hi[, places[, each]]): where a pattern
//     matches in a list of tokens, and pattern(p), which reads one once.
//   - regex(p): a pattern in the syntax every other rule has, lookarounds
//     and backreferences included.
//   - mask(text, ranges...): text with each range written over in spaces.
//   - sentences(text[, lang]) and words(text): the sentences and the words
//     Vale reads a text as, each where it is.
//   - tagged(text[, lang]): text's words, each with its part of speech.
//   - cased(text, match[, options]): whether text is written as a
//     `capitalization` rule would have it, and how it would be.
//   - stats(numbers): their count, sum, mean and standard deviation.
var valeModule = map[string]tengo.Object{
	"width":     &tengo.UserFunction{Name: "width", Value: valeWidth},
	"pairs":     &tengo.UserFunction{Name: "pairs", Value: valePairs},
	"kept":      &tengo.UserFunction{Name: "kept", Value: valeKept},
	"keep":      &tengo.UserFunction{Name: "keep", Value: valeKeep},
	"needs":     &tengo.UserFunction{Name: "needs", Value: valeNeeds},
	"finder":    &tengo.UserFunction{Name: "finder", Value: valeFinder},
	"pattern":   &tengo.UserFunction{Name: "pattern", Value: valePattern},
	"regex":     &tengo.UserFunction{Name: "regex", Value: valeRegex},
	"mask":      &tengo.UserFunction{Name: "mask", Value: valeMask},
	"sentences": &tengo.UserFunction{Name: "sentences", Value: valeSentences},
	"words":     &tengo.UserFunction{Name: "words", Value: valeWords},
	"stats":     &tengo.UserFunction{Name: "stats", Value: valeStats},
	"tagged":    &tengo.UserFunction{Name: "tagged", Value: valeTagged},
	"cased":     &tengo.UserFunction{Name: "cased", Value: valeCased},
}

func valeWidth(args ...tengo.Object) (tengo.Object, error) {
	if len(args) != 1 {
		return nil, tengo.ErrWrongNumArguments
	}
	s, ok := tengo.ToString(args[0])
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	return &tengo.Int{Value: int64(textWidth(s))}, nil
}

// textWidth is how many columns s takes: a wide character two, and one
// that is drawn on the character before it none.
func textWidth(s string) int {
	n, joined := 0, false
	for _, c := range s {
		switch {
		case c == 0x200D:
			// What a joiner joins is drawn with what came before it.
			joined = true
			continue
		case unicode.In(c, unicode.Mn, unicode.Me, unicode.Cf), c >= 0x1F3FB && c <= 0x1F3FF:
		case !joined:
			n += shownWidth(c)
		}
		joined = false
	}
	return n
}

// pairPatterns is each pattern `pairs` has been given.
var pairPatterns sync.Map

func pairPattern(arg tengo.Object, name string) (*regexp.Regexp, error) {
	s, ok := arg.(*tengo.String)
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: name, Expected: "string", Found: arg.TypeName()}
	}
	if re, found := pairPatterns.Load(s.Value); found {
		return re.(*regexp.Regexp), nil //nolint:errcheck // only patterns are stored
	}
	re, err := regexp.Compile(s.Value)
	if err != nil {
		return nil, fmt.Errorf("pairs: %w", err)
	}
	pairPatterns.Store(s.Value, re)
	return re, nil
}

// pairMark is one opener or closer: where it is, and the name it gives.
type pairMark struct {
	begin, end int
	name       string
	opens      bool
}

func valePairs(args ...tengo.Object) (tengo.Object, error) {
	if len(args) < 3 || len(args) > 4 {
		return nil, tengo.ErrWrongNumArguments
	}
	text, ok := tengo.ToString(args[0])
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	opener, err := pairPattern(args[1], "second")
	if err != nil {
		return nil, err
	}
	closer, err := pairPattern(args[2], "third")
	if err != nil {
		return nil, err
	}
	var skip [][2]int
	if len(args) == 4 {
		if skip, err = pairRanges(args[3]); err != nil {
			return nil, err
		}
	}

	out := []tengo.Object{}
	for _, m := range unpaired(text, opener, closer, skip) {
		out = append(out, &tengo.ImmutableMap{Value: map[string]tengo.Object{
			"begin": &tengo.Int{Value: int64(m.begin)},
			"end":   &tengo.Int{Value: int64(m.end)},
			"name":  &tengo.String{Value: m.name},
			"want":  &tengo.String{Value: m.want},
			"open":  boolObject(m.opens),
		}})
	}
	return &tengo.Array{Value: out}, nil
}

func boolObject(b bool) tengo.Object {
	if b {
		return tengo.TrueValue
	}
	return tengo.FalseValue
}

// pairRanges reads the ranges to pass over: each `[begin, end]`, as
// `fences` gives them, or `{begin, end}`, as a span is.
func pairRanges(arg tengo.Object) ([][2]int, error) {
	list, ok := tengo.ToInterface(arg).([]interface{})
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "fourth", Expected: "array", Found: arg.TypeName()}
	}
	var out [][2]int
	for _, item := range list {
		var begin, end interface{}
		switch v := item.(type) {
		case []interface{}:
			if len(v) == 2 {
				begin, end = v[0], v[1]
			}
		case map[string]interface{}:
			begin, end = v["begin"], v["end"]
		}
		b, bok := begin.(int64)
		e, eok := end.(int64)
		if !bok || !eok {
			return nil, fmt.Errorf("pairs: a range to pass over is [begin, end] or {begin, end}")
		}
		out = append(out, [2]int{int(b), int(e)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out, nil
}

// unpairedMark is a mark that didn't pair: an opener nothing closes, or a
// closer with want, the name that was open there, or with nothing open.
type unpairedMark struct {
	pairMark
	want string
}

// unpaired walks text once and returns what didn't pair, in order. A
// pattern's first group is the name a mark gives; with no group, every
// mark has the same.
func unpaired(text string, opener, closer *regexp.Regexp, skip [][2]int) []unpairedMark {
	var marks []pairMark
	add := func(re *regexp.Regexp, opens bool) {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			at := sort.Search(len(skip), func(i int) bool { return skip[i][1] > m[0] })
			if at < len(skip) && skip[at][0] <= m[0] {
				continue
			}
			name := ""
			if len(m) >= 4 && m[2] >= 0 {
				name = text[m[2]:m[3]]
			}
			marks = append(marks, pairMark{begin: m[0], end: m[1], name: name, opens: opens})
		}
	}
	add(opener, true)
	add(closer, false)
	// A mark both patterns match, as a fence is, closes when one is open.
	sort.SliceStable(marks, func(i, j int) bool { return marks[i].begin < marks[j].begin })

	var out []unpairedMark
	var stack []pairMark
	last := -1
	for _, m := range marks {
		if m.begin < last {
			continue // inside the mark before it
		}
		if m.opens && !(len(stack) > 0 && closer.MatchString(text[m.begin:m.end]) && stack[len(stack)-1].name == m.name) {
			stack = append(stack, m)
			last = m.end
			continue
		}
		if m.opens {
			m.opens = false
		}
		last = m.end

		at := -1
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i].name == m.name {
				at = i
				break
			}
		}
		switch {
		case at >= 0:
			// What was opened inside it and not closed was left open.
			for _, left := range stack[at+1:] {
				out = append(out, unpairedMark{pairMark: left})
			}
			stack = stack[:at]
		case len(stack) > 0:
			out = append(out, unpairedMark{pairMark: m, want: stack[len(stack)-1].name})
			stack = stack[:len(stack)-1]
		default:
			out = append(out, unpairedMark{pairMark: m})
		}
	}
	for _, left := range stack {
		out = append(out, unpairedMark{pairMark: left})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].begin < out[j].begin })
	return out
}
