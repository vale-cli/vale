package check

import (
	"regexp"
	"testing"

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
