//go:build !vale_nocode && !vale_noconvert

package lint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
	"github.com/vale-cli/vale/v3/internal/system"
)

// conformanceCase is a construct written in each format: see
// testdata/conformance/corpus.json.
type conformanceCase struct {
	Construct string            `json:"construct"`
	Want      string            `json:"want"`
	Sources   map[string]string `json:"sources"`
}

// conformanceFormats are the formats the corpus is written in.
var conformanceFormats = []string{"md", "mdx", "qmd", "myst", "mdoc", "Rmd", "adoc", "rst", "org", "html", "typ", "tex", "qdoc"}

// rawParity is the constructs a page is built from to see whether
// `raw & doc(...)` hands a rule each one as it is written, in every format:
// the construct's name in the conformance corpus, and the element it is.
var rawParity = []struct{ construct, selector string }{
	{"heading", "h1, h2, h3, h4, h5, h6"},
	{"paragraph", "p"},
	{"bullet list", "ul"},
	{"ordered list", "ol"},
	{"table", "table"},
	{"code block", "pre"},
	{"quote", "blockquote"},
	{"rule", "hr"},
}

// rawParityCell reports whether, on a page of every construct, the one
// asked for comes back as exactly its own source: "ok", or what came back.
func rawParityPage(t *testing.T, format string, cases map[string]conformanceCase) map[string]string {
	t.Helper()

	var page strings.Builder
	for _, p := range rawParity {
		src, ok := cases[p.construct].Sources[format]
		if !ok {
			continue
		}
		// A paragraph between constructs: in AsciiDoc one list straight
		// after another is a list inside the first.
		page.WriteString(strings.TrimRight(src, "\n") + "\n\n" + paritySep[format] + "\n\n")
	}

	out := map[string]string{}
	for _, p := range rawParity {
		src, ok := cases[p.construct].Sources[format]
		if !ok {
			continue
		}
		want := strings.TrimRight(src, "\n")

		fs := system.NewMemFS()
		fs.AddFile("/styles/P/Block.yml", []byte("extends: existence\nmessage: m\nnonword: true\nscope: 'raw & doc("+p.selector+")'\ntokens: ['zzzz']\n"))
		cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
		if err != nil {
			t.Fatal(err)
		}
		l, err := NewLinter(cfg)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		l.BlockHook = func(b nlp.Block) {
			sel := check.NewSelector(strings.Split(b.Scope, "."))
			if sel.Has(check.RawBlock) && sel.Has("in") {
				got = append(got, b.Text)
			}
		}
		if _, err = l.LintStringAs(asPage(format, page.String()), "t."+format); err != nil {
			out[p.construct] = "error"
			continue
		}

		// The corpus writes some constructs between lines of context; the
		// construct is the rest. One block must hold all of it and nothing
		// from outside what was written for it.
		context := map[string]bool{"Next.": true, "<p>Next.</p>": true, "Before.": true, "After.": true, "Lead in.": true, "<p>Before.</p>": true, "<p>After.</p>": true}
		lines := map[string]bool{}
		var core []string
		for _, line := range strings.Split(want, "\n") {
			line = strings.TrimSpace(line)
			lines[line] = true
			if line != "" && !context[line] {
				core = append(core, line)
			}
		}
		// A construct may come back as several blocks (a list is its
		// items): together they must hold all of it and nothing else.
		has := map[string]bool{}
		extra := false
		for _, block := range got {
			for _, line := range strings.Split(block, "\n") {
				line = strings.TrimSpace(line)
				if line == "" || context[line] {
					continue
				}
				has[line] = true
				if !lines[line] {
					extra = true
				}
			}
		}
		missing := 0
		for _, line := range core {
			if !has[line] {
				missing++
			}
		}
		verdict := "ok"
		exact := false
		for _, block := range got {
			exact = exact || block == want
		}
		switch {
		case exact:
			// Its own block, whatever else the selector also reached: a
			// paragraph inside a quote is a paragraph too.
		case len(has) == 0:
			verdict = "nothing"
		case extra:
			verdict = "more"
		case missing > 0:
			verdict = "less"
		}
		out[p.construct] = verdict
		if out[p.construct] != "ok" && os.Getenv("RAW_PARITY_SHOW") != "" {
			t.Logf("%s in %s:\n want %q\n  got %q", p.construct, format, want, got)
		}
	}
	return out
}

// TestRawParity records, per format, whether each construct is handed to a
// `raw & doc(...)` rule as it is written, and whether its data reaches a
// `meta` rule, against the table recorded in testdata/conformance.
func TestRawParity(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "conformance", "corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var list []conformanceCase
	if err = json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	cases := map[string]conformanceCase{}
	for _, c := range list {
		cases[c.Construct] = c
	}

	var b strings.Builder
	b.WriteString("| Construct | " + strings.Join(conformanceFormats, " | ") + " |\n|---|" + strings.Repeat("---|", len(conformanceFormats)) + "\n")
	cells := map[string]map[string]string{}
	for _, f := range conformanceFormats {
		cells[f] = rawParityPage(t, f, cases)
	}
	ok, total := 0, 0
	for _, p := range rawParity {
		row := []string{p.construct}
		for _, f := range conformanceFormats {
			cell := cells[f][p.construct]
			if cell != "" {
				total++
			}
			if cell == "ok" {
				ok++
				cell = "✓"
			}
			row = append(row, cell)
		}
		b.WriteString("| " + strings.Join(row, " | ") + " |\n")
	}
	row := []string{"code in a list item"}
	for _, f := range conformanceFormats {
		cell := nestedCell(t, f)
		total++
		if cell == "ok" {
			ok++
			cell = "✓"
		}
		row = append(row, cell)
	}
	b.WriteString("| " + strings.Join(row, " | ") + " |\n")

	for _, m := range []struct{ name, construct, class string }{
		{"a link's target", "link", "url"},
		{"an image's source", "image", "image"},
		{"a code block's language", "code block", "language"},
	} {
		cells := []string{m.name}
		for _, f := range conformanceFormats {
			src, has := cases[m.construct].Sources[f]
			if named, ok := namedCode[f]; ok && m.class == "language" {
				// The corpus's block names no language in these.
				src = named
			}
			if !has {
				cells = append(cells, "")
				continue
			}
			cell := metaCell(t, f, src, m.class)
			total++
			if cell == "ok" {
				ok++
				cell = "✓"
			}
			cells = append(cells, cell)
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
	}

	for _, in := range inlineParity {
		held := []string{in.name}
		for _, f := range conformanceFormats {
			written, has := in.written[inlineFamily(f)]
			if !has {
				held = append(held, "")
				continue
			}
			cell := spanCell(t, f, in.scope, written)
			total++
			if cell == "ok" {
				ok++
				cell = "✓"
			}
			held = append(held, cell)
		}
		b.WriteString("| " + strings.Join(held, " | ") + " |\n")
	}

	keys := make([]string, 0, len(cells))
	for k := range cells {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	t.Logf("%d of %d\n%s", ok, total, b.String())
	// The table is kept, so a change to a reader shows as a changed cell.
	doc := "# What a rule is handed in each format\n\n" +
		"Generated by `TestRawParity` (`VALE_UPDATE_CONFORMANCE=1 go test ./internal/lint -run RawParity`); don't edit.\n\n" +
		"A page of each construct is written in each format. The first rows ask whether a\n" +
		"`raw & doc(...)` rule is handed the construct as the page writes it, and nothing\n" +
		"else; the next three, whether its data reaches a `meta.class.*` rule as written;\n" +
		"and the last, whether a scope beside `raw` is handed what a block holds, as the\n" +
		"format writes it. ✓: yes. Otherwise, what came back.\n\n" + b.String() +
		"\n" + strconv.Itoa(ok) + " of " + strconv.Itoa(total) + ".\n"
	path := filepath.Join("..", "..", "testdata", "conformance", "formats-raw.md")
	if os.Getenv("VALE_UPDATE_CONFORMANCE") != "" {
		if err = os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	recorded, _ := os.ReadFile(path)
	if strings.ReplaceAll(string(recorded), "\r\n", "\n") != doc {
		t.Errorf("the table changed; run with VALE_UPDATE_CONFORMANCE=1 if that is meant:\n%s", b.String())
	}
}

// asPage is src as a file of format holds it: a QDoc file's document is
// what its `/*! ... */` comments hold.
func asPage(format, src string) string {
	if format == "qdoc" {
		return "/*!\n" + src + "*/\n"
	}
	return src
}

// paritySep is a paragraph in each format, written between two constructs.
var paritySep = map[string]string{"html": "<p>Next.</p>", "tex": "Next."}

func init() {
	for _, f := range conformanceFormats {
		if paritySep[f] == "" {
			paritySep[f] = "Next."
		}
	}
}

// nestedCode is a list item holding a code block, in each format.
var nestedCode = map[string]string{
	"md":   "- item\n\n  ```\n  code\n  ```\n",
	"mdx":  "- item\n\n  ```\n  code\n  ```\n",
	"qmd":  "- item\n\n  ```\n  code\n  ```\n",
	"myst": "- item\n\n  ```\n  code\n  ```\n",
	"mdoc": "- item\n\n  ```\n  code\n  ```\n",
	"Rmd":  "- item\n\n  ```\n  code\n  ```\n",
	"adoc": "* item\n+\n----\ncode\n----\n",
	"rst":  "- item\n\n  ::\n\n      code\n",
	"org":  "- item\n  #+begin_src sh\n  code\n  #+end_src\n",
	"html": "<ul>\n<li>item\n<pre>\ncode\n</pre>\n</li>\n</ul>\n",
	"typ":  "- item\n  ```\n  code\n  ```\n",
	"tex":  "\\begin{itemize}\n\\item item\n\\begin{verbatim}\ncode\n\\end{verbatim}\n\\end{itemize}\n",
	"qdoc": "\\list\n\\li item\n\\code\ncode\n\\endcode\n\\endlist\n",
}

// rawBlocksOf returns what a rule scoped `raw & <terms>` is handed for src.
func rawBlocksOf(t *testing.T, format, src, terms string) []string {
	t.Helper()
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/Block.yml", []byte("extends: existence\nmessage: m\nnonword: true\nscope: 'raw & "+terms+"'\ntokens: ['zzzz']\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := check.NewScope([]string{"raw & " + terms})
	var got []string
	l.BlockHook = func(b nlp.Block) {
		if want.Matches(b) {
			got = append(got, b.Text)
		}
	}
	if _, err = l.LintStringAs(asPage(format, src), "t."+format); err != nil {
		return nil
	}
	return got
}

// nestedCell reports whether code inside a list item can be left out of a
// rule on the list, and reached by a rule on code.
func nestedCell(t *testing.T, format string) string {
	t.Helper()
	src := nestedCode[format]
	list := strings.Join(rawBlocksOf(t, format, src, "doc(ul) & ~doc(pre)"), "\n")
	code := strings.Join(rawBlocksOf(t, format, src, "doc(pre)"), "\n")
	switch {
	case !strings.Contains(list, "item"):
		return "no item"
	case strings.Contains(list, "code"):
		return "code in list"
	case !strings.Contains(code, "code"):
		return "no code"
	case strings.Contains(code, "item"):
		return "item in code"
	}
	return "ok"
}

// metaCell reports whether src's data of one kind reaches a rule scoped to
// `meta.class.<class>`, as text the page holds.
func metaCell(t *testing.T, format, src, class string) string {
	t.Helper()
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/Meta.yml", []byte("extends: existence\nmessage: m\nnonword: true\nscope: meta.class."+class+"\ntokens: ['zzzz']\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	l.BlockHook = func(b nlp.Block) {
		if strings.HasPrefix(b.Scope, "meta.class."+class) {
			got = append(got, b.Text)
		}
	}
	if _, err = l.LintStringAs(asPage(format, src), "t."+format); err != nil {
		return "error"
	}
	switch {
	case len(got) == 0:
		return "nothing"
	case got[0] == "":
		return "empty"
	case !strings.Contains(src, got[0]):
		return "not written"
	}
	return "ok"
}

// inlineParity is what a block as written holds, by the scope a rule reads
// it with, and how each format writes it. The Markdown dialects write one
// way.
var inlineParity = []struct {
	name, scope string
	written     map[string]string
}{
	{"a code span", "code", map[string]string{
		"md": "`vale sync`", "adoc": "`vale sync`", "rst": "``vale sync``", "org": "~vale sync~",
		"html": "<code>vale sync</code>", "typ": "`vale sync`", "tex": `\texttt{vale sync}`,
		"qdoc": `\c {vale sync}`,
	}},
	{"emphasis", "emphasis", map[string]string{
		"md": "*very*", "adoc": "_very_", "rst": "*very*", "org": "/very/",
		"html": "<em>very</em>", "typ": "_very_", "tex": `\emph{very}`,
		"qdoc": `\e very`,
	}},
	{"strong", "strong", map[string]string{
		"md": "**very**", "adoc": "*very*", "rst": "**very**", "org": "*very*",
		"html": "<strong>very</strong>", "typ": "*very*", "tex": `\textbf{very}`,
		"qdoc": `\b very`,
	}},
	{"a link", "link", map[string]string{
		"md": "[the guide](https://example.com/g)", "adoc": "https://example.com/g[the guide]",
		"rst": "`the guide <https://example.com/g>`_", "org": "[[https://example.com/g][the guide]]",
		"html": `<a href="https://example.com/g">the guide</a>`, "typ": `#link("https://example.com/g")[the guide]`,
		"tex": `\href{https://example.com/g}{the guide}`, "qdoc": `\l {https://example.com/g}{the guide}`,
	}},
	{"an address on its own", "url.bare", map[string]string{
		"md": "https://example.com/g", "adoc": "https://example.com/g", "rst": "https://example.com/g",
		"org": "https://example.com/g", "html": "https://example.com/g", "typ": "https://example.com/g",
		"tex": "https://example.com/g", "qdoc": "https://example.com/g",
	}},
}

// inlineFamily is the format whose inline syntax f writes.
func inlineFamily(f string) string {
	switch f {
	case "mdx", "qmd", "myst", "mdoc", "Rmd":
		return "md"
	}
	return f
}

// spanCell reports whether a rule on `raw & <scope>` is handed written, and
// nothing else, from a sentence that holds it: "ok", or what came back.
func spanCell(t *testing.T, format, scope, written string) string {
	t.Helper()
	src := "See " + written + " now.\n"
	if format == "html" {
		src = "<p>See " + written + " now.</p>\n"
	}

	fs := system.NewMemFS()
	fs.AddFile("/styles/P/Span.yml", []byte("extends: existence\nmessage: m\nscope: 'raw & "+scope+"'\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	kind, _, _ := strings.Cut(scope, ".")
	var got []string
	l.BlockHook = func(b nlp.Block) {
		if strings.HasPrefix(b.Scope, check.RawSpan+"."+kind) {
			got = append(got, b.Text)
		}
	}
	if _, err = l.LintStringAs(asPage(format, src), "t."+format); err != nil {
		return "error"
	}
	switch {
	case len(got) == 0:
		return "nothing"
	case len(got) == 1 && got[0] == written:
		return "ok"
	}
	return "`" + strings.ReplaceAll(strings.Join(got, "` `"), "|", "\\|") + "`"
}

// namedCode is a code block that names its language, in the formats whose
// block in the corpus is one that can't.
var namedCode = map[string]string{
	"html": "<pre><code class=\"language-sh\">vale sync</code></pre>\n",
	"tex":  "\\begin{minted}{sh}\nvale sync\n\\end{minted}\n",
	"qdoc": "\\qml\nItem {}\n\\endqml\n",
}
