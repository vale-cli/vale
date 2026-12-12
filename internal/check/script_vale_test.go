package check

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vale-cli/tengo/v2"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

func TestTextWidth(t *testing.T) {
	for s, want := range map[string]int{
		"":           0,
		"plain":      5,
		"日本語":        6,
		"cafe\u0301": 4, // a combining accent
		"👍🏽":         2, // an emoji with a modifier
		"👨\u200d👩":   2, // joined
		"a\u200bb":   2, // a zero-width space
	} {
		if got := textWidth(s); got != want {
			t.Errorf("textWidth(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestUnpaired(t *testing.T) {
	begin, end := regexp.MustCompile(`\\begin\{(\w+)\}`), regexp.MustCompile(`\\end\{(\w+)\}`)
	type mark struct {
		at         string
		want       string
		leftOpened bool
	}
	for _, tc := range []struct {
		desc string
		text string
		skip [][2]int
		want []mark
	}{
		{"nested pairs", `\begin{a}\begin{b}\end{b}\end{a}`, nil, nil},
		{"closed by another", `\begin{table} x \end{figure}`, nil, []mark{{`\end{figure}`, "table", false}}},
		{"left open", `\begin{a} x`, nil, []mark{{`\begin{a}`, "", true}}},
		{"closed and never opened", `x \end{a}`, nil, []mark{{`\end{a}`, "", false}}},
		{
			"crossed: the inner one is left open, and its closer closes nothing",
			`\begin{a}\begin{b}\end{a}\end{b}`, nil,
			[]mark{{`\begin{b}`, "", true}, {`\end{b}`, "", false}},
		},
		{"passed over", `\begin{a} \end{b} \end{a}`, [][2]int{{10, 17}}, nil},
	} {
		got := unpaired(tc.text, begin, end, tc.skip)
		if len(got) != len(tc.want) {
			t.Errorf("%s: %d unpaired, want %d: %+v", tc.desc, len(got), len(tc.want), got)
			continue
		}
		for i, m := range got {
			w := tc.want[i]
			if at := tc.text[m.begin:m.end]; at != w.at || m.want != w.want || m.opens != w.leftOpened {
				t.Errorf("%s: got %q want=%q open=%v; want %+v", tc.desc, at, m.want, m.opens, w)
			}
		}
	}

	// With no group, every mark has the same name; and a mark that both
	// opens and closes, as a delimiter line does, closes the one open.
	line := regexp.MustCompile(`(?m)^====$`)
	if got := unpaired("====\ntext\n====\n", line, line, nil); len(got) != 0 {
		t.Errorf("a delimited block: %+v", got)
	}
	if got := unpaired("====\ntext\n====\n\n====\nmore\n", line, line, nil); len(got) != 1 || got[0].begin != 16 || !got[0].opens {
		t.Errorf("a block never closed: %+v", got)
	}
}

// A script reaches both through `import("vale")`.
func TestValeModule(t *testing.T) {
	s := Script{compiled: compileScript(t, `
vale := import("vale")
matches := []
for m in vale.pairs(scope, "\\\\begin\\{(\\w+)\\}", "\\\\end\\{(\\w+)\\}", fences) {
  if m.want != "" && vale.width(m.name) == 6 {
    matches = append(matches, {begin: m.begin, end: m.end})
  }
}
`)}
	text := "\\begin{table}\n\\end{figure}\n\n```\n\\end{figure}\n```\n"
	alerts, err := s.Run(nlp.Block{Text: text}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || alerts[0].Match != `\end{figure}` || alerts[0].Span[0] != 14 {
		t.Errorf("alerts = %+v", alerts)
	}
}

// A match's `args` fill the rule's message, which stays the rule's.
func TestScriptMessageArgs(t *testing.T) {
	s := Script{compiled: compileScript(t, `
matches := [
  {begin: 0, end: 1, args: ["table", "figure"]},
  {begin: 2, end: 3},
  {begin: 4, end: 5, args: [2]}
]
`)}
	s.Message = "'%s' is closed by '%s'"

	alerts, err := s.Run(nlp.Block{Text: "a b c"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A match with none gets the rule's own, filled with the match.
	want := []string{"'table' is closed by 'figure'", "'b' is closed by ''", "'2' is closed by ''"}
	if len(alerts) != len(want) {
		t.Fatalf("alerts = %+v", alerts)
	}
	for i, a := range alerts {
		if a.Message != want[i] {
			t.Errorf("message %d = %q, want %q", i, a.Message, want[i])
		}
	}
}

// What one rule keeps for a text the next is given, and cannot change.
func TestValeKeepIsSharedBetweenRules(t *testing.T) {
	cfg, root := styleTree(t, nil)
	first, err := importing(cfg, filepath.Join(root, "House", "A.yml"), `
vale := import("vale")
words := vale.kept("words", scope)
if is_undefined(words) { words = vale.keep("words", scope, {by: "A", list: [{begin: 0, end: 3}]}) }
matches := words.by == "A" ? words.list : []
`)
	if err != nil {
		t.Fatal(err)
	}
	second, err := importing(cfg, filepath.Join(root, "House", "B.yml"), `
vale := import("vale")
words := vale.kept("words", scope)
if is_undefined(words) { words = vale.keep("words", scope, {by: "B", list: []}) }
matches := words.by == "A" ? words.list : []
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := matched(t, first, "one kept text"); strings.Join(got, ",") != "one" {
		t.Errorf("the first rule matched %v", got)
	}
	if got := matched(t, second, "one kept text"); strings.Join(got, ",") != "one" {
		t.Errorf("the second rule matched %v: it was not given what the first kept", got)
	}
	if got := matched(t, second, "another text"); len(got) != 0 {
		t.Errorf("the second rule matched %v on a text nothing was kept for", got)
	}

	for name, script := range map[string]string{
		"a write":    `words := vale.keep("w", scope, {list: [1]})` + "\nwords.list[0] = 2",
		"a function": `vale.keep("f", scope, {f: func() { return 1 }})`,
	} {
		s, serr := importing(cfg, filepath.Join(root, "House", "C.yml"), "vale := import(\"vale\")\n"+script+"\nmatches := []\n")
		if serr != nil {
			t.Fatal(serr)
		}
		if _, rerr := s.Run(nlp.Block{Text: "text of its own, for " + name}, nil, nil); rerr == nil {
			t.Errorf("%s was allowed", name)
		}
	}
}

// What is kept is the newest, up to a size.
func TestKeptValuesForgetsTheOldest(t *testing.T) {
	k := keptValues{limit: 2}
	one := &tengo.Int{Value: 1}
	k.put(keptKey{"n", "a"}, one, 1)
	if got := k.put(keptKey{"n", "a"}, &tengo.Int{Value: 2}, 1); got != one {
		t.Error("a second value replaced the first")
	}
	k.put(keptKey{"n", "b"}, one, 1)
	k.put(keptKey{"n", "c"}, one, 1)
	if _, ok := k.get(keptKey{"n", "a"}, nil); ok {
		t.Error("the oldest value was not forgotten")
	}
	if _, ok := k.get(keptKey{"n", "c"}, nil); !ok {
		t.Error("the newest value was forgotten")
	}
	k.put(keptKey{"n", "large"}, one, 5)
	if _, ok := k.get(keptKey{"n", "large"}, nil); !ok || len(k.order) != 1 {
		t.Error("a value over the size was not kept alone")
	}
}

// A text too large for the limit keeps everything kept for it: what makes
// room is what was kept for other texts.
func TestKeptValuesKeepTheirOwnText(t *testing.T) {
	k := keptValues{limit: 4}
	one := &tengo.Int{Value: 1}
	k.put(keptKey{"n", "other"}, one, 1)
	k.put(keptKey{"paras", "large"}, one, 5)
	k.put(keptKey{"words", "large"}, one, 1)
	if _, ok := k.get(keptKey{"paras", "large"}, nil); !ok {
		t.Error("a value was forgotten for another kept for the same text")
	}
	if _, ok := k.get(keptKey{"n", "other"}, nil); ok {
		t.Error("a value for another text was not forgotten")
	}
	if len(k.order) != 2 || k.size != 6 {
		t.Errorf("kept %d values of size %d", len(k.order), k.size)
	}
}

// A run that asks after a value another is working out waits for it, and
// is let go when that run keeps nothing.
func TestKeptValuesWaitForTheOneBeingMade(t *testing.T) {
	var k keptValues
	k.limit = 2
	key := keptKey{"n", "text"}
	first, second := &tengo.String{Value: "text"}, &tengo.String{Value: "text"}
	if _, ok := k.get(key, first); ok {
		t.Fatal("a value was kept before any was")
	}

	got := make(chan tengo.Object)
	go func() {
		v, _ := k.get(key, second)
		got <- v
	}()
	value := &tengo.Int{Value: 1}
	k.put(key, value, 1)
	if v := <-got; v != value {
		t.Errorf("the run that waited was given %v", v)
	}

	other := keptKey{"n", "other"}
	k.get(other, first)
	go func() {
		_, ok := k.get(other, second)
		got <- boolObject(ok)
	}()
	k.abandon(first)
	if v := <-got; v != tengo.FalseValue {
		t.Error("a value was kept by a run that kept none")
	}
}

// A run waits for a value until its own deadline, not for a fixed time:
// one slower to make than that was made again by every rule.
func TestKeptValuesWaitUntilTheDeadline(t *testing.T) {
	saved := keepWait
	keepWait = 10 * time.Millisecond
	t.Cleanup(func() { keepWait = saved })

	var k keptValues
	k.limit = 2
	key := keptKey{"n", "slow"}
	maker, waiter := &tengo.String{Value: "slow"}, &tengo.String{Value: "slow"}
	k.get(key, maker)

	deadlines.Store(waiter, time.Now().Add(5*time.Second))
	t.Cleanup(func() { deadlines.Delete(waiter) })
	got := make(chan tengo.Object)
	go func() {
		v, _ := k.get(key, waiter)
		got <- v
	}()
	time.Sleep(5 * keepWait)
	value := &tengo.Int{Value: 1}
	k.put(key, value, 1)
	if v := <-got; v != value {
		t.Errorf("the run gave up before its deadline and got %v", v)
	}

	// With no deadline of its own, a run waits the fixed time.
	other := keptKey{"n", "never"}
	k.get(other, maker)
	if _, ok := k.get(other, &tengo.String{Value: "slow"}); ok {
		t.Error("a value was kept that no run made")
	}
}

// What is kept for a block is let go once the block is done, and what is
// kept for other texts stays.
func TestKeptValuesForgetABlock(t *testing.T) {
	k := keptValues{limit: 10}
	one := &tengo.Int{Value: 1}
	k.put(keptKey{"paras", "done"}, one, 3)
	k.put(keptKey{"words", "done"}, one, 1)
	k.put(keptKey{"paras", "next"}, one, 2)
	k.forget("done")
	if _, ok := k.peek(keptKey{"paras", "done"}); ok {
		t.Error("a finished block's value was kept")
	}
	if _, ok := k.peek(keptKey{"paras", "next"}); !ok {
		t.Error("another block's value was let go")
	}
	if len(k.order) != 1 || k.size != 2 {
		t.Errorf("kept %d values of size %d", len(k.order), k.size)
	}
}

// A value kept already is returned as it is, with no copy made of the one
// a rule was about to keep.
func TestValeKeepCopiesNothingWhenKept(t *testing.T) {
	text := &tengo.String{Value: "a text kept once"}
	name := &tengo.String{Value: "copies"}
	list := make([]tengo.Object, 1000)
	for i := range list {
		list[i] = &tengo.Map{Value: map[string]tengo.Object{"i": &tengo.Int{Value: int64(i)}}}
	}
	value := &tengo.Array{Value: list}
	first, err := valeKeep(name, text, value)
	if err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(10, func() {
		again, kerr := valeKeep(name, text, value)
		if kerr != nil || again != first {
			t.Fatal("a second keep was not given the first value")
		}
	})
	if allocs > 2 {
		t.Errorf("a second keep made %.0f allocations: it copied the value", allocs)
	}
}

// A rule that says what a text must hold is not run on one without it.
func TestValeNeedsSkipsATextWithNoneOfTheKeys(t *testing.T) {
	cfg, root := styleTree(t, nil)
	rule, err := importing(cfg, filepath.Join(root, "House", "N.yml"), `
text := import("text")
vale := import("vale")
if is_undefined(vale.kept("seen", scope)) {
  seen := {}
  for w in text.fields(scope) { seen[w] = true }
  vale.keep("seen", scope, seen)
}
vale.needs("seen", scope, ["cat", "dog"])
matches := [{begin: 0, end: 3}]
`)
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is kept for a text until a rule has read it.
	if got := matched(t, rule, "cat one", "fox two"); strings.Join(got, ",") != "cat,fox" {
		t.Errorf("the first runs matched %v", got)
	}
	if got := matched(t, rule, "fox two", "cat one", "a dog three"); strings.Join(got, ",") != "cat,a d" {
		t.Errorf("matched %v: the rule runs where a key is, and there only", got)
	}

	silent, err := importing(cfg, filepath.Join(root, "House", "S.yml"), "matches := [{begin: 0, end: 3}]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := matched(t, silent, "fox two", "fox two"); len(got) != 2 {
		t.Errorf("a rule that says nothing matched %v", got)
	}

	for name, call := range map[string]string{
		"a key that is no string": `vale.needs("seen", scope, [1])`,
		"keys that are no list":   `vale.needs("seen", scope, "cat")`,
	} {
		s, serr := importing(cfg, filepath.Join(root, "House", "E.yml"), "vale := import(\"vale\")\n"+call+"\nmatches := []\n")
		if serr != nil {
			t.Fatal(serr)
		}
		if _, rerr := s.Run(nlp.Block{Text: "text for " + name}, nil, nil); rerr == nil {
			t.Errorf("%s was allowed", name)
		}
	}
}

// finder is where a pattern matches in a list of tokens.
func TestValeFinder(t *testing.T) {
	cfg, root := styleTree(t, nil)
	const made = `
text := import("text")
vale := import("vale")
toks := []
at := 0
for w in text.split(scope, " ") {
  toks = append(toks, {t: w, b: at, e: at + len(w), n: len(w), f: text.contains(w, "!") ? 3 : 1})
  at += len(w) + 1
}
out := func(rows) {
  all := []
  for r in rows { all = append(all, {begin: toks[r[0]].b, end: toks[r[1]-1].e}) }
  return all
}
`
	for name, c := range map[string]struct{ find, text, want string }{
		"a sequence, in any case": {
			`vale.finder(toks, ["seq", [["like", "t", "the"], ["among", "t", ["cat", "dog"]]]], 0, len(toks))()`,
			"The cat saw the Dog", "The cat,the Dog",
		},
		"the longest, and no match inside another": {
			`vale.finder(toks, ["longest", [["is", "t", "a"], ["many", ["is", "t", "a"], 2]]], 0, len(toks))()`,
			"a a a b a", "a a a,a", //nolint:dupword // the tokens
		},
		"the first that matches": {
			`vale.finder(toks, ["first", [["is", "t", "a"], ["many", ["is", "t", "a"], 2]]], 0, len(toks))()`,
			"a a b", "a,a", //nolint:dupword // the tokens
		},
		"bits, a number, and what is not": {
			`vale.finder(toks, ["seq", [["all", [["has", "f", 3], ["some", "f", 2]]], ["not", ["is", "n", 3]], ["opt", ["in", "t", ["now"]]]]], 0, len(toks))()`,
			"go! we now go! and stop! here", "go! we now,stop! here",
		},
		"a span for each token": {
			`vale.finder(toks, ["seq", [["is", "t", "a"], ["is", "t", "b"]]], [0, 0, 2, 2], [2, 2, 4, 4])()`,
			"a b a b", "a b,a b",
		},
		"the start and the end of a span": {
			`vale.finder(toks, ["first", [["seq", [["start", ["any"]], ["is", "t", "x"]]], ["seq", [["is", "t", "x"], ["end", ["any"]]]]]], 0, len(toks))()`,
			"x x y x", "x,x", //nolint:dupword // the tokens
		},
		"the places given, and only those": {
			`vale.finder(toks, ["is", "t", "a"], 0, len(toks), [1, 3])()`,
			"a a b a", "a,a", //nolint:dupword // the tokens
		},
		"one inside another": {
			`vale.finder(toks, ["within", [["many", ["not", ["is", "t", "."]], 1], ["is", "t", "b"]]], 0, len(toks))()`,
			"a b c . b", "b,b",
		},
		"a test the script makes": {
			`find := vale.finder(toks, vale.pattern(["seq", [["test", func(t) { return len(t.t) == 2 }], ["test_at", func(all, i) { return all[i].t == "x" }]]]), 0, len(toks))
r := find()
for !is_array(r) { r = find(r.tokens ? r.test(toks, r.at) : r.test(toks[r.at])) }`,
			"ab x abc x cd x", "ab x,cd x",
		},
	} {
		src := made + "r := " + c.find + "\nmatches := out(r)\n"
		if strings.HasPrefix(c.find, "find :=") {
			src = made + c.find + "\nmatches := out(r)\n"
		}
		s, err := importing(cfg, filepath.Join(root, "House", "F.yml"), src)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := strings.Join(matched(t, s, c.text), ","); got != c.want {
			t.Errorf("%s: matched %q, not %q", name, got, c.want)
		}
	}

	for name, call := range map[string]string{
		"an unknown kind":     `vale.finder([], ["word", "a"], 0, 0)`,
		"a kind miswritten":   `vale.finder([], ["is", "t"], 0, 0)`,
		"a list of no maps":   `vale.finder(["a"], ["set", "t"], 0, 1)()`,
		"spans that miss one": `vale.finder([{}, {}], ["any"], [0], [1])`,
	} {
		s, err := importing(cfg, filepath.Join(root, "House", "E.yml"), "vale := import(\"vale\")\n"+call+"\nmatches := []\n")
		if err != nil {
			t.Fatal(err)
		}
		if _, rerr := s.Run(nlp.Block{Text: "text for " + name}, nil, nil); rerr == nil {
			t.Errorf("%s was allowed", name)
		}
	}
}

// scriptFinds is the matches a script makes of text, each as its text and place.
func scriptFinds(t *testing.T, script, text string) string {
	t.Helper()
	cfg, root := styleTree(t, nil)
	s, err := importing(cfg, filepath.Join(root, "House", "T.yml"), "vale := import(\"vale\")\n"+script+"\n")
	if err != nil {
		t.Fatal(err)
	}
	alerts, err := s.Run(nlp.Block{Text: text}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range alerts {
		got = append(got, a.Match+"@"+strconv.Itoa(a.Span[0]))
	}
	return strings.Join(got, ",")
}

// A masked text is as long as it was, with its lines where they were.
func TestValeMask(t *testing.T) {
	text := "---\nt: é\n---\nword `code` word\n"
	for name, c := range map[string]struct{ call, want string }{
		"a range and a list":  {`vale.mask(scope, [0, 13], [{begin: 19, end: 25}])`, "   \n     \n   \nword        word\n"}, //nolint:dupword // the text that is left
		"undefined, and none": {`vale.mask(scope, undefined, [])`, text},
		"past the end":        {`vale.mask(scope, [30, 99])`, text[:30] + "\n"},
	} {
		got := scriptFinds(t, "m := "+c.call+"\nmatches := m == "+strconv.Quote(c.want)+" ? [] : [{begin: 0, end: 1}]", text)
		if got != "" {
			t.Errorf("%s: masked wrongly", name)
		}
	}
	cfg, root := styleTree(t, nil)
	s, err := importing(cfg, filepath.Join(root, "House", "E.yml"), "vale := import(\"vale\")\nmatches := []\nvale.mask(scope, [1])\n")
	if err == nil {
		_, err = s.Run(nlp.Block{Text: "text"}, nil, nil)
	}
	if err == nil {
		t.Error("a range of one number was allowed")
	}
}

// Sentences and words are Vale's own, each where it is written.
func TestValeSentencesAndWords(t *testing.T) {
	each := `matches := []
for v in %s { matches = append(matches, {begin: v.begin, end: v.end}) }`
	for name, c := range map[string]struct{ call, text, want string }{
		"an abbreviation ends no sentence": {
			"vale.sentences(scope)", "Dr. Smith left at 3 p.m. today. He is back!",
			"Dr. Smith left at 3 p.m. today.@0,He is back!@32",
		},
		"a language named": {
			`vale.sentences(scope, "en")`, "One. Two.", "One.@0,Two.@5",
		},
		"words, with no punctuation": {
			"vale.words(scope)", "It can't (really) be e.g. so.",
			"It@0,can't@3,really@10,be@18,e.g.@21,so@26",
		},
		"a word with a curly quote": {
			"vale.words(scope)", "é isn’t here", "é@0,isn’t@3,here@11",
		},
	} {
		if got := scriptFinds(t, strings.Replace(each, "%s", c.call, 1), c.text); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestValeStats(t *testing.T) {
	got := scriptFinds(t, `s := vale.stats([2, 4, 4, 4, 5, 5, 7, 9])
none := vale.stats([])
ok := s.n == 8 && s.sum == 40.0 && s.mean == 5.0 && s.sd == 2.0 && s.min == 2.0 && s.max == 9.0 && none.n == 0 && none.mean == 0.0
matches := ok ? [] : [{begin: 0, end: 1}]`, "text")
	if got != "" {
		t.Error("stats are wrong")
	}
}

// A delimiter that opens and closes with the same line pairs with itself.
func TestValePairsOfOneDelimiter(t *testing.T) {
	got := scriptFinds(t, "matches := []\nfor m in vale.pairs(scope, `(?m)^----$`, `(?m)^----$`) { matches = append(matches, {begin: m.begin, end: m.end}) }",
		"----\na\n----\n\n----\nb\n")
	if got != "----@13" {
		t.Errorf("unpaired = %q", got)
	}
}

// A script reads each word's part of speech, as a `sequence` rule does.
func TestValeTagged(t *testing.T) {
	got := scriptFinds(t, `matches := []
toks := vale.tagged(scope)
for i := 0; i + 1 < len(toks); i++ {
  if toks[i].text == "was" && toks[i+1].tag == "VBN" {
    matches = append(matches, {begin: toks[i].begin, end: toks[i+1].end})
  }
}`, "Café: the file was written quickly. It was late.")
	if got != "was written@16" {
		t.Errorf("tagged = %q", got)
	}

	cfg, root := styleTree(t, nil)
	s, err := importing(cfg, filepath.Join(root, "House", "E.yml"), "vale := import(\"vale\")\nmatches := []\nvale.tagged(scope, \"zz\")\n")
	if err == nil {
		_, err = s.Run(nlp.Block{Text: "text"}, nil, nil)
	}
	if err == nil || !strings.Contains(err.Error(), "tagged") {
		t.Errorf("a language with no model: %v", err)
	}
}

func TestHeadingTitle(t *testing.T) {
	for written, want := range map[string]string{
		"## Two `code`":       "Two `code`",
		"# One ##":            "One",
		"Three\n-----":        "Three",
		"=====\nTitle\n=====": "Title",
		"== First":            "First",
		"# C#":                "C#",
		"***":                 "",
	} {
		if got := headingTitle(written); got != want {
			t.Errorf("headingTitle(%q) = %q, want %q", written, got, want)
		}
	}
}

// A script asks what a `capitalization` rule would of a text.
func TestValeCased(t *testing.T) {
	for name, c := range map[string]struct{ call, want string }{
		"title case":               {"vale.cased(scope, \"$title\")", "false:Getting Started With the API"},
		"Chicago's":                {"vale.cased(scope, \"$title\", {style: \"Chicago\", threshold: 1.0})", "false:Getting Started with the API"},
		"four words of five pass":  {"vale.cased(scope, \"$title\", {style: \"Chicago\"})", "true:Getting Started with the API"},
		"sentence case":            {"vale.cased(scope, \"$sentence\")", "true:Getting started with the API"},
		"an exception":             {"vale.cased(\"Using vale Studio\", \"$title\", {exceptions: [\"vale\"]}).ok", "true"},
		"a pattern has no form":    {"vale.cased(scope, \"^[A-Z]\")", "true:"},
		"lowercase, and it is not": {"vale.cased(scope, \"$lower\")", "false:getting started with the api"},
	} {
		got := scriptFinds(t, `c := `+c.call+`
r := is_bool(c) ? string(c) : string(c.ok) + ":" + (is_undefined(c.want) ? "" : c.want)
matches := r == `+strconv.Quote(c.want)+` ? [] : [{begin: 0, end: 1}]`, "Getting started with the API")
		if got != "" {
			t.Errorf("%s: not %q", name, c.want)
		}
	}
	cfg, root := styleTree(t, nil)
	s, err := importing(cfg, filepath.Join(root, "House", "E.yml"), "vale := import(\"vale\")\nmatches := []\nvale.cased(scope, \"$title\", {vocab: true})\n")
	if err == nil {
		_, err = s.Run(nlp.Block{Text: "text"}, nil, nil)
	}
	if err == nil || !strings.Contains(err.Error(), "no option") {
		t.Errorf("an unknown option: %v", err)
	}
}
