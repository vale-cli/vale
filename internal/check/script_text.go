package check

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"unicode"

	"github.com/vale-cli/tengo/v2"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// valeMask is `vale.mask(text, ranges...)`: text with each range written
// over in spaces, its line endings kept, so what is found in the result is
// where it is in text. A range is [begin, end] or {begin, end}, an
// argument is one or a list of them, and an undefined one is passed over.
func valeMask(args ...tengo.Object) (tengo.Object, error) {
	if len(args) < 1 {
		return nil, tengo.ErrWrongNumArguments
	}
	s, ok := args[0].(*tengo.String)
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	var ranges [][2]int
	for _, arg := range args[1:] {
		if arg == tengo.UndefinedValue {
			continue
		}
		list, isList := tengo.ToInterface(arg).([]interface{})
		if one, isOne := maskRange(tengo.ToInterface(arg)); isOne {
			ranges = append(ranges, one)
			continue
		}
		if !isList {
			return nil, errors.New("mask: a range is [begin, end] or {begin, end}")
		}
		for _, item := range list {
			one, isOne := maskRange(item)
			if !isOne {
				return nil, errors.New("mask: a range is [begin, end] or {begin, end}")
			}
			ranges = append(ranges, one)
		}
	}
	if len(ranges) == 0 {
		return s, nil
	}

	out := []byte(s.Value)
	for _, r := range ranges {
		for i := max(r[0], 0); i < r[1] && i < len(out); i++ {
			if out[i] != '\n' && out[i] != '\r' {
				out[i] = ' '
			}
		}
	}
	return &tengo.String{Value: string(out)}, nil
}

// maskRange reads one range.
func maskRange(v interface{}) ([2]int, bool) {
	var begin, end interface{}
	switch r := v.(type) {
	case []interface{}:
		if len(r) != 2 {
			return [2]int{}, false
		}
		begin, end = r[0], r[1]
	case map[string]interface{}:
		begin, end = r["begin"], r["end"]
	}
	b, bok := begin.(int64)
	e, eok := end.(int64)
	return [2]int{int(b), int(e)}, bok && eok
}

// placedText is a piece of a text as a script reads it.
func placedText(s string, begin, end int) tengo.Object {
	return &tengo.ImmutableMap{Value: map[string]tengo.Object{
		"text":  &tengo.String{Value: s[begin:end]},
		"begin": &tengo.Int{Value: int64(begin)},
		"end":   &tengo.Int{Value: int64(end)},
	}}
}

// valeSentences is `vale.sentences(text[, lang])`: the sentences Vale
// reads text as, each as {text, begin, end}. The language is English
// unless one is named.
func valeSentences(args ...tengo.Object) (tengo.Object, error) {
	if len(args) < 1 || len(args) > 2 {
		return nil, tengo.ErrWrongNumArguments
	}
	s, ok := args[0].(*tengo.String)
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	lang := "en"
	if len(args) == 2 {
		if lang, ok = tengo.ToString(args[1]); !ok {
			return nil, tengo.ErrInvalidArgumentType{Name: "second", Expected: "string", Found: args[1].TypeName()}
		}
	}
	sents, err := segmented(lang, s.Value)
	if err != nil {
		return nil, err
	}

	out := make([]tengo.Object, 0, len(sents))
	at := 0
	for _, sent := range sents {
		sent = strings.TrimSpace(sent)
		found := strings.Index(s.Value[at:], sent)
		if sent == "" || found < 0 {
			continue
		}
		begin := at + found
		at = begin + len(sent)
		out = append(out, placedText(s.Value, begin, at))
	}
	return &tengo.ImmutableArray{Value: out}, nil
}

// segmented is text's sentences, or why lang has none.
func segmented(lang, text string) ([]string, error) {
	var sents []string
	var err error
	func() {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("sentences: no sentences for the language '%s'", lang)
			}
		}()
		sents = nlp.Segment(lang, text)
	}()
	return sents, err
}

// valeWords is `vale.words(text)`: the words Vale reads text as, each as
// {text, begin, end}, with no punctuation among them.
func valeWords(args ...tengo.Object) (tengo.Object, error) {
	if len(args) != 1 {
		return nil, tengo.ErrWrongNumArguments
	}
	s, ok := args[0].(*tengo.String)
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	words, offsets := nlp.WordTokenizer.TokenizeWithOffsets(s.Value)
	out := make([]tengo.Object, 0, len(words))
	at := 0
	for i, w := range words {
		begin, end := offsets[i], offsets[i]+len(w)
		if begin < 0 {
			// A word the tokenizer rewrote, such as one with a curly
			// quote: it is what is written before the next.
			until := len(s.Value)
			for _, next := range offsets[i+1:] {
				if next >= 0 {
					until = next
					break
				}
			}
			begin, end = rewrittenWord(s.Value, at, until)
		}
		if begin >= at && end > begin && end <= len(s.Value) {
			out = append(out, placedText(s.Value, begin, end))
			at = end
		}
	}
	return &tengo.ImmutableArray{Value: out}, nil
}

// rewrittenWord is the first run of text from at, before until, with no
// space in it and no punctuation at its ends.
func rewrittenWord(s string, at, until int) (int, int) {
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	begin := at + max(strings.IndexFunc(s[at:until], inWord), 0)
	end := until
	if space := strings.IndexFunc(s[begin:until], unicode.IsSpace); space >= 0 {
		end = begin + space
	}
	return begin, begin + len(strings.TrimRightFunc(s[begin:end], func(r rune) bool { return !inWord(r) }))
}

// valeStats is `vale.stats(numbers)`: how many there are, and their sum,
// mean, standard deviation, least and greatest.
func valeStats(args ...tengo.Object) (tengo.Object, error) {
	if len(args) != 1 {
		return nil, tengo.ErrWrongNumArguments
	}
	list, ok := tengo.ToInterface(args[0]).([]interface{})
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "array", Found: args[0].TypeName()}
	}
	var sum, low, high float64
	nums := make([]float64, len(list))
	for i, v := range list {
		switch n := v.(type) {
		case int64:
			nums[i] = float64(n)
		case float64:
			nums[i] = n
		default:
			return nil, errors.New("stats: a list of numbers")
		}
		if i == 0 || nums[i] < low {
			low = nums[i]
		}
		if i == 0 || nums[i] > high {
			high = nums[i]
		}
		sum += nums[i]
	}
	var mean, sd float64
	if len(nums) > 0 {
		mean = sum / float64(len(nums))
		for _, n := range nums {
			sd += (n - mean) * (n - mean)
		}
		sd = math.Sqrt(sd / float64(len(nums)))
	}
	return &tengo.ImmutableMap{Value: map[string]tengo.Object{
		"n":    &tengo.Int{Value: int64(len(nums))},
		"sum":  &tengo.Float{Value: sum},
		"mean": &tengo.Float{Value: mean},
		"sd":   &tengo.Float{Value: sd},
		"min":  &tengo.Float{Value: low},
		"max":  &tengo.Float{Value: high},
	}}, nil
}

// valeTagged is `vale.tagged(text[, lang])`: text's tokens as a `sequence`
// rule reads them, each as {text, tag, begin, end}. The language is
// English unless one is named.
func valeTagged(args ...tengo.Object) (tengo.Object, error) {
	if len(args) < 1 || len(args) > 2 {
		return nil, tengo.ErrWrongNumArguments
	}
	s, ok := args[0].(*tengo.String)
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	lang := "en"
	if len(args) == 2 {
		if lang, ok = tengo.ToString(args[1]); !ok {
			return nil, tengo.ErrInvalidArgumentType{Name: "second", Expected: "string", Found: args[1].TypeName()}
		}
	}
	toks, err := nlp.TextToTokens(s.Value, &nlp.Info{Lang: lang})
	if err != nil {
		return nil, fmt.Errorf("tagged: %w", err)
	}
	out := make([]tengo.Object, 0, len(toks))
	for _, tok := range toks {
		end := tok.Start + len(tok.Text)
		if tok.Start < 0 || end > len(s.Value) {
			continue
		}
		out = append(out, &tengo.ImmutableMap{Value: map[string]tengo.Object{
			"text":  &tengo.String{Value: tok.Text},
			"tag":   &tengo.String{Value: tok.Tag},
			"begin": &tengo.Int{Value: int64(tok.Start)},
			"end":   &tengo.Int{Value: int64(end)},
		}})
	}
	return &tengo.ImmutableArray{Value: out}, nil
}

// casings is each way of writing `vale.cased` has been asked about.
var casings sync.Map

// valeCased is `vale.cased(text, match[, options])`: whether text is
// written as a `capitalization` rule with that `match` would have it,
// and how the rule would write it, as {ok, want}. options are the rule's
// own keys: `style`, `exceptions`, `indicators`, `prefix`, `threshold`.
func valeCased(args ...tengo.Object) (tengo.Object, error) {
	if len(args) < 2 || len(args) > 3 {
		return nil, tengo.ErrWrongNumArguments
	}
	s, ok := args[0].(*tengo.String)
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "first", Expected: "string", Found: args[0].TypeName()}
	}
	match, ok := args[1].(*tengo.String)
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "second", Expected: "string", Found: args[1].TypeName()}
	}
	rule := baseCheck{"extends": "capitalization", "message": "%s", "match": match.Value, "vocab": false}
	key := match.Value
	if len(args) == 3 {
		options, isMap := tengo.ToInterface(args[2]).(map[string]interface{})
		if !isMap {
			return nil, tengo.ErrInvalidArgumentType{Name: "third", Expected: "map", Found: args[2].TypeName()}
		}
		for name, value := range options {
			switch name {
			case "style", "exceptions", "indicators", "prefix", "threshold":
				rule[name] = value
			default:
				return nil, fmt.Errorf("cased: no option '%s'", name)
			}
		}
		key += args[2].String()
	}

	made, found := casings.Load(key)
	if !found {
		c, err := NewCapitalization(&core.Config{}, rule, "")
		if err != nil {
			return nil, fmt.Errorf("cased: %w", err)
		}
		made, _ = casings.LoadOrStore(key, c)
	}
	c, _ := made.(Capitalization)
	want, right := c.Check(s.Value, c.exceptRe)
	if strings.HasPrefix(match.Value, "$") {
		// What the text should be; a pattern has no such form.
		return &tengo.ImmutableMap{Value: map[string]tengo.Object{"ok": boolObject(right), "want": &tengo.String{Value: want}}}, nil
	}
	return &tengo.ImmutableMap{Value: map[string]tengo.Object{"ok": boolObject(right), "want": tengo.UndefinedValue}}, nil
}
