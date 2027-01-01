package lint

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/yuin/goldmark/text"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// Each block says which lines it was written on, nested ones too, with the
// lines that are only markup: a setext underline, a fence, a rule.
func TestSourceLines(t *testing.T) {
	src := []byte("Title\n=====\n\n- item\n  ```diff\n  + added\n  ```\n- next\n\n***\n\n> quote\n\n```\n```\n\n    indented\n")

	doc := goldMd.Parser().Parse(text.NewReader(src))
	markSourceLines(doc, src, string(src))
	var buf bytes.Buffer
	if err := goldMd.Renderer().Render(&buf, src, doc); err != nil {
		t.Fatal(err)
	}
	out := buf.String()

	for _, want := range []string{
		`<h1 data-vale-src="1-2">`,
		`<ul data-vale-src="4-8">`,
		`<li data-vale-src="4-7">`,
		`<pre data-vale-src="5-7" class="fenced"><code class="language-diff">`,
		`<li data-vale-src="8-8">`,
		`<hr data-vale-src="10-10">`,
		`<blockquote data-vale-src="12-12">`,
		`<pre data-vale-src="14-15" class="fenced"><code>`,
		`<pre data-vale-src="17-17"><code>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
}

// A heading with nothing after its `#`s holds no text, and still says
// which line it is on: the one of its own level.
func TestSourceLinesEmptyHeading(t *testing.T) {
	src := []byte("#\n\nText.\n\n###   \n\n## Next\n\n## ##\n\n- #\n")

	doc := goldMd.Parser().Parse(text.NewReader(src))
	markSourceLines(doc, src, string(src))
	var buf bytes.Buffer
	if err := goldMd.Renderer().Render(&buf, src, doc); err != nil {
		t.Fatal(err)
	}
	out := buf.String()

	for _, want := range []string{
		`<h1 data-vale-src="1-1">`,
		`<h3 data-vale-src="5-5">`,
		`<h2 data-vale-src="7-7"`,
		`<h2 data-vale-src="9-9">`,
		`<h1 data-vale-src="11-11">`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
}

// Front matter is rewritten as a fence before parsing, which adds lines:
// a block below it still says the lines the file has it on.
func TestSourceLinesAfterFrontMatter(t *testing.T) {
	written := "---\ntitle: T\n---\n\n# Title\n\nText `x`.\n"
	parsed := "\n```\ntitle: T\n```\n\n\n# Title\n\nText ``x``.\n"

	src := []byte(parsed)
	doc := goldMd.Parser().Parse(text.NewReader(src))
	markSourceLines(doc, src, written)
	var buf bytes.Buffer
	if err := goldMd.Renderer().Render(&buf, src, doc); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{`<h1 data-vale-src="5-5">`, `<p data-vale-src="7-7">`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
}

// A line a pattern rewrote in place is paired with its original, even when
// the lines after it are alike: taken for a line added, every block below
// it was placed a line off.
func TestLineMapRewrittenLine(t *testing.T) {
	written := strings.Split("a\nSelect {{< icon >}}.\n\n\nb\nc", "\n")
	parsed := strings.Split("a\nSelect `{{< icon >}}`.\n\n\nb\nc", "\n")
	to := lineMap(parsed, written)
	for i := 1; i <= len(parsed); i++ {
		if to[i] != i {
			t.Fatalf("line %d paired with %d: %v", i, to[i], to)
		}
	}

	// And front matter, which a pattern wraps in a fence of its own.
	written = strings.Split("---\ntitle: T\n---\n\n# T\n\nText.", "\n")
	parsed = strings.Split("\n```\ntitle: T\n```\n\n\n# T\n\nText.", "\n")
	to = lineMap(parsed, written)
	if to[7] != 5 || to[9] != 7 {
		t.Fatalf("after front matter: %v", to)
	}
}

// A block as written says where its inline code is: a span is closed by
// the next run of backticks as long as the one that opened it.
func TestCodeSpans(t *testing.T) {
	for text, want := range map[string]string{
		"a `b` c":           "2-5",
		"a ``b ` c`` d `e`": "2-11 14-17",
		"a \\` b ` c":       "",
		"a `b\nc` d":        "2-7",
		"a ` b":             "",
		"```` ```x ```` y":  "0-14",
	} {
		var got []string
		for _, in := range codeSpans(text, false) {
			got = append(got, strconv.Itoa(in.Begin)+"-"+strconv.Itoa(in.End))
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: got %v, want %s", text, got, want)
		}
	}
}

// A block as written says where its emphasis markers made no emphasis, in
// pairs of a kind. What the block holds besides is given as the page's
// reader gives it.
func TestDelimiterSpans(t *testing.T) {
	for _, tt := range []struct {
		text  string
		table bool
		want  string
	}{
		{"a * b * c", false, "single 2-7"},
		{"a * b", false, ""},
		{"** a ** and __ b __", false, "double 0-7, double 12-19"},
		{"*** a ***", false, "triple 0-9"},
		{"_ a * b _ c *", false, "single 0-9, single 4-13"},
		{"a * b * c * d * e", false, "single 2-7, single 10-15"},
		{"* item * a * b", false, "single 7-12"},
		{"> - * item * a * b", false, "single 11-16"},
		{"1. * item * a", false, ""},
		{"a \\* b * c * d", false, "single 7-12"},
		{"`a * b` * c * d `*`", false, "single 8-13"},
		{"$a * b$ * c", false, ""},
		{"[a * b](c_d) * e_f", false, ""},
		{"<b title=\"*\"> * c <!-- * --> d *", false, "single 14-32"},
		{"a **** b ****", false, ""},
		{"| _ a | b _ |\n| * c * | d |", true, "single 16-21"},
		{"_ a | b _\n", false, "single 0-9"},
	} {
		held := inlineSpans(tt.text, tt.table)
		var got []string
		for _, in := range delimiterSpans(tt.text, held, tt.table) {
			got = append(got, strings.TrimPrefix(in.Scope, "delimiter.")+" "+strconv.Itoa(in.Begin)+"-"+strconv.Itoa(in.End))
		}
		if strings.Join(got, ", ") != tt.want {
			t.Errorf("%q: got %v, want %s", tt.text, got, tt.want)
		}
	}

	// Emphasis that was made is the parser's to say.
	text := "*a* * b * **c * d * e**"
	held := []nlp.Inline{{Scope: "emphasis", Begin: 0, End: 3}, {Scope: "strong", Begin: 10, End: 23}}
	got := delimiterSpans(text, held, false)
	if len(got) != 1 || got[0].Begin != 4 || got[0].End != 9 {
		t.Errorf("%q: got %v", text, got)
	}
}

// A block as written says where its comments, links and tags are, and
// where each link goes. What is written like a link and can't be one, an
// address with a space in it, is text.
func TestInlineSpans(t *testing.T) {
	for text, want := range map[string]string{
		"a [b](c) d":                    "url 5-8, link.inline 2-8",
		"a [b](c(d) \"t\") e":           "url 5-15, link.inline 2-15",
		"a [b](c d) e":                  "link.shortcut 2-5",
		"a [b][c] and [d]":              "label 5-8, link.full 2-8, link.shortcut 13-16",
		"[https://a.b](c)":              "url 13-16, link.inline 0-16, url.bare 1-12",
		"[b]: https://c.d \"t\"\nx":     "label 0-3, url 3-20, link.definition 0-20",
		"[b]: https://c.d and more":     "link.shortcut 0-3, url.bare 5-16",
		"[b]:\n  https://c.d\nx":        "label 0-3, url 4-18, link.definition 0-18",
		"[b]:\n\nhttps://c.d":           "link.shortcut 0-3, url.bare 6-17",
		"a \"http://b.c\" (http://d.e)": "url.bare 16-26",
		"> [!NOTE]: \n> text":           "link.shortcut 2-9",
		"[^n]: [a](b)":                  "url 9-12, link.inline 6-12",
		"a <https://b.c> d":             "link.autolink 2-15, url 2-15",
		"a <b class=\"c\"> d </b>":      "html 2-15, html 18-22",
		"a <!-- [b](c) --> [d](e)":      "comment 2-17, url 21-24, link.inline 18-24",
		"a `[b](c)` [d](e)":             "code 2-10, url 14-17, link.inline 11-17",
		"[![a](b)](c)":                  "url 9-12, link.inline 0-12, url 5-8, link.inline 2-8",
		"a \\[b](c) and [d\n\ne](f)":    "",
		"$a `b` [c](d) <e>$ and `f`":    "code 23-26, math 0-18",
		"a $x_1$ and $$y$$ b":           "math 2-7, math 12-17",
		"a \\$5 and $6":                 "",
		"a `$x` and $y$ and `$`":        "code 2-6, code 19-22, math 11-14",
		"a $x\n\ny$ b":                  "",
		"see https://a.b/c. And d@e.f":  "url.bare 4-17, url.bare 23-28",
		"`https://a.b` [c](http://d.e)": "code 0-13, url 17-29, link.inline 14-29, url.bare 1-12",
		"a <code>(b)[c]</code> [d](e)":  "html 2-8, code 2-21, html 14-21, url 25-28, link.inline 22-28",
		"a <CODE class=\"x\">b</CODE>":  "html 2-18, code 2-26, html 19-26",
		"a <code>b and <codes>c</code>": "html 2-8, code 2-29, html 22-29",
		"a <code>b\n\nc</code>":         "html 2-8, html 12-19",
		"a <code>b":                     "html 2-8",
	} {
		var got []string
		for _, in := range inlineSpans(text, false) {
			got = append(got, in.Scope+" "+strconv.Itoa(in.Begin)+"-"+strconv.Itoa(in.End))
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("%q:\n got  %s\n want %s", text, strings.Join(got, ", "), want)
		}
	}
}

// In a table, a `code` element is closed in the cell that opens it.
func TestCodeElementInATable(t *testing.T) {
	for text, want := range map[string]int{
		"| <code>a&#124;b</code> | c |": 1,
		"| <code>a | b</code> |":        0,
	} {
		n := 0
		for _, in := range inlineSpans(text, true) {
			if in.Scope == "code" {
				n++
			}
		}
		if n != want {
			t.Errorf("%q: got %d code spans, want %d", text, n, want)
		}
	}
}

// A link written by label says whether the page defines the label, and a
// definition whether a link uses it, whatever the label's case or spacing.
func TestResolveLinks(t *testing.T) {
	blocks := []markupBlock{
		{text: "A [a][one], [b][none], [Two\n  words][] and [three]."},
		{text: "[ONE]: x\n[one]: y\n[two words]: z\n[four]: w\n[^1]: v", offset: 100},
	}
	inline := make([][]nlp.Inline, len(blocks))
	for i, b := range blocks {
		inline[i] = inlineSpans(b.text, false)
	}
	resolveLinks(".md", blocks, inline)

	var got []string
	for _, spans := range inline {
		for _, in := range spans {
			if strings.HasPrefix(in.Scope, "link.") {
				got = append(got, strings.TrimPrefix(in.Scope, "link."))
			}
		}
	}
	want := "full.defined full.undefined collapsed.defined shortcut.undefined " +
		"definition.used definition.duplicate definition.used definition.unused"
	if strings.Join(got, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
}

// A heading written right under front matter, with no empty line between,
// is paired with its own line, and so is every line after it.
func TestLineMapHeadingUnderFrontMatter(t *testing.T) {
	written := strings.Split("---\ntitle: T\n---\n# T\n\nText.\n\nMore.", "\n")
	parsed := strings.Split("\n```\ntitle: T\n```\n\n# T\n\nText.\n\nMore.", "\n")
	to := lineMap(parsed, written)
	if to[6] != 4 || to[8] != 6 || to[10] != 8 {
		t.Fatalf("under front matter: %v", to)
	}
}
