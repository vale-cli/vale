//go:build !vale_nocode && !vale_noconvert

package lint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

	for _, rowsOf := range []func(*testing.T) ([][]string, int, int){proseRows, summaryRows, metaRows, linkedRows, scopeRows, layoutRows, linedRows, countRows, tableRuleRow} {
		rows, rowsOK, rowsTotal := rowsOf(t)
		for _, row := range rows {
			b.WriteString("| " + strings.Join(row, " | ") + " |\n")
		}
		ok, total = ok+rowsOK, total+rowsTotal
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
		"the next five, whether a scope beside `raw` is handed what a block holds, as the\n" +
		"format writes it. Then, for each scope a rule can name beside `raw`, whether a page\n" +
		"that writes the thing the format's way hands the rule that and nothing else; for\n" +
		"each count a page's structure gives, whether a block is given what Markdown gives\n" +
		"it; for each count read off how a page is written, whether it is what the page\n" +
		"writes; and whether `cells != header_cells` finds a table's short row, and only it.\n" +
		"The prose rows ask what a rule on a prose scope is handed from each construct: each\n" +
		"scope, past its classes, and its text. The summary rows ask which counts a rule on the\n" +
		"whole page is given, those a `metric` formula names and not 0. The meta rows ask whether a `meta.class.*` rule\n" +
		"is handed each value, and only it, where the page writes it, and whether `in` knows it.\n" +
		"The script rows ask whether a `script` on the page is given each by that name, placed where it is written.\n" +
		"The lined counts are checked against what the page writes, not against Markdown.\n" +
		"✓: yes. Otherwise, what came back. Empty: the format has no way to write it.\n\n" + b.String() +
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

// layoutPage is one page in each format: headings, one repeated, an
// ordered list, and a bullet list with a list in its first item. Each block
// holds a word of its own, so it can be found in every format.
var layoutPage = map[string]string{
	"md":   "Intro.\n\n## Alpha\n\nOne.\n\n### Beta\n\nTwo.\n\n### Beta\n\n1. one\n2. two\n3. three\n\nThree.\n\n- red\n\n  - pink\n\n- blue\n\nFour.\n",
	"adoc": "Intro.\n\n== Alpha\n\nOne.\n\n=== Beta\n\nTwo.\n\n=== Beta\n\n1. one\n2. two\n3. three\n\nThree.\n\n* red\n\n** pink\n\n* blue\n\nFour.\n",
	"rst":  "Intro.\n\nAlpha\n=====\n\nOne.\n\nBeta\n----\n\nTwo.\n\nBeta\n----\n\n1. one\n2. two\n3. three\n\nThree.\n\n- red\n\n  - pink\n\n- blue\n\nFour.\n",
	"org":  "Intro.\n\n* Alpha\n\nOne.\n\n** Beta\n\nTwo.\n\n** Beta\n\n1. one\n2. two\n3. three\n\nThree.\n\n- red\n\n  - pink\n\n- blue\n\nFour.\n",
	"html": "<p>Intro.</p>\n\n<h2>Alpha</h2>\n\n<p>One.</p>\n\n<h3>Beta</h3>\n\n<p>Two.</p>\n\n<h3>Beta</h3>\n\n<ol>\n<li>one</li>\n<li>two</li>\n<li>three</li>\n</ol>\n\n<p>Three.</p>\n\n<ul>\n<li>red\n\n<ul>\n<li>pink</li>\n</ul>\n\n</li>\n<li>blue</li>\n</ul>\n\n<p>Four.</p>\n",
	"typ":  "Intro.\n\n== Alpha\n\nOne.\n\n=== Beta\n\nTwo.\n\n=== Beta\n\n1. one\n2. two\n3. three\n\nThree.\n\n- red\n\n  - pink\n\n- blue\n\nFour.\n",
	"tex":  "Intro.\n\n\\section{Alpha}\n\nOne.\n\n\\subsection{Beta}\n\nTwo.\n\n\\subsection{Beta}\n\n\\begin{enumerate}\n\\item one\n\\item two\n\\item three\n\\end{enumerate}\n\nThree.\n\n\\begin{itemize}\n\\item red\n\n\\begin{itemize}\n\\item pink\n\\end{itemize}\n\n\\item blue\n\\end{itemize}\n\nFour.\n",
	"qdoc": "Intro.\n\n\\section1 Alpha\n\nOne.\n\n\\section2 Beta\n\nTwo.\n\n\\section2 Beta\n\n\\list 1\n\\li one\n\\li two\n\\li three\n\\endlist\n\nThree.\n\n\\list\n\\li red\n\n\\list\n\\li pink\n\\endlist\n\n\\li blue\n\\endlist\n\nFour.\n",
}

// layoutCounts are the counts a page's structure gives a block, whatever
// the format writes it with.
var layoutCounts = []string{
	"heading_level", "heading_prev", "heading_seen", "heading_seen_beside",
	"item", "list_item", "list_depth", "list_begin", "list_end", "list_after_list",
	"list_tight", "list_loose", "list_split",
	"number", "list_start", "list_second",
}

// layoutLined are the counts read off the lines a block is written on: what
// the page writes there, not what Markdown would.
var layoutLined = []string{"line", "lines", "blank_before", "blank_after", "first", "last", "width", "wrap"}

// layoutWritten are the counts read off what a line writes: a format that
// writes no number has none to give.
var layoutWritten = map[string]bool{"number": true, "list_start": true, "list_second": true}

// writesNumbers are the formats whose ordered list says its numbers.
var writesNumbers = map[string]bool{"md": true, "mdx": true, "qmd": true, "myst": true, "mdoc": true, "Rmd": true, "adoc": true, "rst": true, "org": true, "typ": true}

// layoutKeys are the words that name the page's blocks, in order.
var layoutKeys = []string{"Alpha", "Beta", "Beta", "one", "two", "three", "red", "pink", "blue"}

// layoutOf is each keyed block's counts on format's page, in layoutKeys'
// order: nil where the block was not found.
func layoutOf(t *testing.T, format string) []map[string]int {
	t.Helper()
	src, ok := layoutPage[format]
	if !ok {
		src = layoutPage["md"]
	}
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/Block.yml", []byte("extends: existence\nmessage: m\nnonword: true\nscope: 'raw & doc(:heading, li)'\ntokens: ['zzzz']\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]map[string]int, len(layoutKeys))
	next := 0
	l.BlockHook = func(b nlp.Block) {
		sel := check.NewSelector(strings.Split(b.Scope, "."))
		if !sel.Has(check.RawBlock) || !sel.Has("in") || b.Layout == nil {
			return
		}
		for i := next; i < len(layoutKeys); i++ {
			if !regexp.MustCompile(`\b` + layoutKeys[i] + `\b`).MatchString(b.Text) {
				continue
			}
			counts := map[string]int{}
			for _, name := range append(slices.Clone(layoutCounts), layoutLined...) {
				counts[name], _ = b.Layout.Get(name)
			}
			out[i], next = counts, i+1
			return
		}
	}
	if _, err = l.LintStringAs(asPage(format, src), "t."+format); err != nil {
		t.Fatal(err)
	}
	return out
}

// layoutRows is a row per count: whether each format gives every block on
// its page what Markdown gives it, or the first block it doesn't.
func layoutRows(t *testing.T) ([][]string, int, int) {
	t.Helper()
	want := layoutOf(t, "md")
	got := map[string][]map[string]int{}
	for _, f := range conformanceFormats {
		got[f] = layoutOf(t, f)
	}
	var rows [][]string
	ok, total := 0, 0
	for _, name := range layoutCounts {
		row := []string{"`" + name + "`"}
		for _, f := range conformanceFormats {
			cell := "ok"
		keys:
			for i, key := range layoutKeys {
				w := -1
				if want[i] != nil {
					w = want[i][name]
				}
				if layoutWritten[name] && !writesNumbers[f] {
					w = -1
				}
				g, found := 0, got[f][i] != nil
				if found {
					g = got[f][i][name]
				}
				switch {
				case !found:
					cell = "no " + key
				case g != w:
					cell = key + ": " + strconv.Itoa(g)
				default:
					continue
				}
				break keys
			}
			total++
			if cell == "ok" {
				ok++
				cell = "✓"
			}
			row = append(row, cell)
		}
		rows = append(rows, row)
	}
	return rows, ok, total
}

// writtenLayout is each keyed block's lined counts as format's page writes
// them: a block is the line its word is on, and an underline below it.
func writtenLayout(format string) []map[string]int {
	src, ok := layoutPage[format]
	if !ok {
		src = layoutPage["md"]
	}
	lines := strings.Split(strings.TrimSuffix(asPage(format, src), "\n"), "\n")
	blank := func(n int) bool { return n >= 1 && n <= len(lines) && strings.TrimSpace(lines[n-1]) == "" }
	underline := regexp.MustCompile(`^(?:=+|-+|~+)$`)
	out := make([]map[string]int, len(layoutKeys))
	from := 0
	for i, key := range layoutKeys {
		re := regexp.MustCompile(`\b` + key + `\b`)
		for n := from; n < len(lines); n++ {
			if !re.MatchString(lines[n]) {
				continue
			}
			first, last := n+1, n+1
			if last < len(lines) && underline.MatchString(lines[last]) {
				last++
			}
			c := map[string]int{"line": first, "lines": last - first + 1}
			for blank(first - 1 - c["blank_before"]) {
				c["blank_before"]++
			}
			for blank(last + 1 + c["blank_after"]) {
				c["blank_after"]++
			}
			c["first"] = btoi(first-c["blank_before"] <= 1)
			c["last"] = btoi(last+c["blank_after"] >= len(lines))
			for _, line := range lines[first-1 : last] {
				c["width"] = max(c["width"], nlp.StrLen(line))
				if sp := strings.LastIndexAny(line, " \t"); sp >= 0 {
					c["wrap"] = max(c["wrap"], nlp.StrLen(line[:sp])+2)
				}
			}
			out[i], from = c, n+1
			break
		}
	}
	return out
}

// linedRows is a row per lined count: whether each format gives every block
// on its page what the page writes, or the first block it doesn't.
func linedRows(t *testing.T) ([][]string, int, int) {
	t.Helper()
	got := map[string][]map[string]int{}
	for _, f := range conformanceFormats {
		got[f] = layoutOf(t, f)
	}
	var rows [][]string
	ok, total := 0, 0
	for _, name := range layoutLined {
		row := []string{"`" + name + "`"}
		for _, f := range conformanceFormats {
			want := writtenLayout(f)
			cell := "ok"
			for i, key := range layoutKeys {
				if got[f][i] == nil || want[i] == nil {
					cell = "no " + key
					break
				}
				if g, w := got[f][i][name], want[i][name]; g != w {
					cell = key + ": " + strconv.Itoa(g) + ", not " + strconv.Itoa(w)
					break
				}
			}
			total++
			if cell == "ok" {
				ok++
				cell = "✓"
			}
			row = append(row, cell)
		}
		rows = append(rows, row)
	}
	return rows, ok, total
}

// scopeParity is what a rule beside `raw` is handed, by scope, from a page
// that writes one thing each format's way: the source, and what the rule
// must be handed, in order. The scope is the dotted parts the span's scope
// must hold. A format with no way to write the thing has no source.
var scopeParity = []struct {
	name, scope string
	src         map[string][2]string
}{
	{"a comment", "comment", map[string][2]string{
		"md": {"<!-- hidden -->\n\nText.\n", "<!-- hidden -->"}, "mdx": {"{/* hidden */}\n\nText.\n", "{/* hidden */}"},
		"myst": {"% hidden\n\nText.\n", "% hidden"}, "mdoc": {"{% comment %}hidden{% /comment %}\n\nText.\n", "{% comment %}hidden{% /comment %}"},
		"adoc": {"// hidden\n\nText.\n", "// hidden"}, "rst": {".. hidden\n\nText.\n", ".. hidden"},
		"org": {"# hidden\n\nText.\n", "# hidden"}, "html": {"<!-- hidden -->\n<p>Text.</p>\n", "<!-- hidden -->"},
		"typ": {"// hidden\n\nText.\n", "// hidden"}, "tex": {"% hidden\n\nText.\n", "% hidden"},
		"qdoc": {"\\omit hidden \\endomit\n\nText.\n", "\\omit hidden \\endomit"},
	}},
	{"math", "math", map[string][2]string{
		"md": {"See $x+1$ now.\n", "$x+1$"}, "adoc": {"See stem:[x+1] now.\n", "stem:[x+1]"},
		"rst": {"See :math:`x+1` now.\n", ":math:`x+1`"}, "org": {"See \\(x+1\\) now.\n", "\\(x+1\\)"},
		"html": {"<p>See <math><mi>x</mi></math> now.</p>\n", "<math><mi>x</mi></math>"},
		"typ":  {"See $x+1$ now.\n", "$x+1$"}, "tex": {"See $x+1$ now.\n", "$x+1$"},
	}},
	{"a footnote's reference", "footnote.reference", map[string][2]string{
		"md": {"A claim.[^1]\n\n[^1]: The source.\n", "[^1]"}, "adoc": {"A claim.footnote:[The source.]\n", "footnote:[The source.]"},
		"rst": {"A claim. [#]_\n\n.. [#] The source.\n", "[#]_"}, "org": {"A claim.[fn:1]\n\n[fn:1] The source.\n", "[fn:1]"},
		"typ": {"A claim.#footnote[The source.]\n", "#footnote[The source.]"}, "tex": {"A claim.\\footnote{The source.}\n", "\\footnote{The source.}"},
		"qdoc": {"A claim.\\footnote{The source.}\n", "\\footnote{The source.}"},
	}},
	{"a footnote's definition", "footnote.definition", map[string][2]string{
		"md": {"A claim.[^1]\n\n[^1]: The source.\n", "[^1]: The source."}, "adoc": {"A claim.footnote:[The source.]\n", "footnote:[The source.]"},
		"rst": {"A claim. [#]_\n\n.. [#] The source.\n", ".. [#] The source."}, "org": {"A claim.[fn:1]\n\n[fn:1] The source.\n", "[fn:1] The source."},
		"typ": {"A claim.#footnote[The source.]\n", "#footnote[The source.]"}, "tex": {"A claim.\\footnote{The source.}\n", "\\footnote{The source.}"},
		"qdoc": {"A claim.\\footnote{The source.}\n", "\\footnote{The source.}"},
	}},
	{"an inline link", "link.inline", map[string][2]string{
		"md":   {"See [the guide](https://example.com/g) now.\n", "[the guide](https://example.com/g)"},
		"adoc": {"See https://example.com/g[the guide] now.\n", "https://example.com/g[the guide]"},
		"rst":  {"See `the guide <https://example.com/g>`_ now.\n", "`the guide <https://example.com/g>`_"},
		"org":  {"See [[https://example.com/g][the guide]] now.\n", "[[https://example.com/g][the guide]]"},
		"html": {"<p>See <a href=\"https://example.com/g\">the guide</a> now.</p>\n", "<a href=\"https://example.com/g\">the guide</a>"},
		"typ":  {"See #link(\"https://example.com/g\")[the guide] now.\n", "#link(\"https://example.com/g\")[the guide]"},
		"tex":  {"See \\href{https://example.com/g}{the guide} now.\n", "\\href{https://example.com/g}{the guide}"},
		"qdoc": {"See \\l {https://example.com/g}{the guide} now.\n", "\\l {https://example.com/g}{the guide}"},
	}},
	{"an autolink", "link.autolink", map[string][2]string{
		"md": {"See <https://vale.sh> now.\n", "<https://vale.sh>"}, "adoc": {"See <https://vale.sh> now.\n", "<https://vale.sh>"},
		"org": {"See <https://vale.sh> now.\n", "<https://vale.sh>"}, "tex": {"See \\url{https://vale.sh} now.\n", "\\url{https://vale.sh}"},
	}},
	{"a reference link", "link.defined", map[string][2]string{
		"adoc": {"See {url-g}[the guide] now.\n\n:url-g: https://example.com/g\n", "{url-g}[the guide]"},
		"org":  {"See [[g:x][the guide]] now.\n\n#+LINK: g https://example.com/\n", "[[g:x][the guide]]"},
		"md":   {"See [the guide][g] now.\n\n[g]: https://example.com/g\n", "[the guide][g]"},
		"rst":  {"See `the guide`_ now.\n\n.. _the guide: https://example.com/g\n", "`the guide`_"},
	}},
	{"a link's definition", "link.definition.used", map[string][2]string{
		"adoc": {"See {url-g}[the guide] now.\n\n:url-g: https://example.com/g\n", ":url-g: https://example.com/g"},
		"org":  {"See [[g:x][the guide]] now.\n\n#+LINK: g https://example.com/\n", "#+LINK: g https://example.com/"},
		"md":   {"See [the guide][g] now.\n\n[g]: https://example.com/g\n", "[g]: https://example.com/g"},
		"rst":  {"See `the guide`_ now.\n\n.. _the guide: https://example.com/g\n", ".. _the guide: https://example.com/g"},
	}},
	{"an unused definition", "link.definition.unused", map[string][2]string{
		"adoc": {"See the guide now.\n\n:url-g: https://example.com/g\n", ":url-g: https://example.com/g"},
		"org":  {"See the guide now.\n\n#+LINK: g https://example.com/\n", "#+LINK: g https://example.com/"},
		"md":   {"See the guide now.\n\n[g]: https://example.com/g\n", "[g]: https://example.com/g"},
		"rst":  {"See the guide now.\n\n.. _the guide: https://example.com/g\n", ".. _the guide: https://example.com/g"},
	}},
	{"a definition's label", "label", map[string][2]string{
		"adoc": {"See the guide now.\n\n:url-g: https://example.com/g\n", ":url-g:"},
		"org":  {"See the guide now.\n\n#+LINK: g https://example.com/\n", "g"},
		"md":   {"See the guide now.\n\n[g]: https://example.com/g\n", "[g]"},
		"rst":  {"See the guide now.\n\n.. _the guide: https://example.com/g\n", "_the guide"},
	}},
	{"a code block's info", "info", map[string][2]string{
		"md": {"```sh\nvale sync\n```\n", "sh"}, "adoc": {"[source,sh]\n----\nvale sync\n----\n", "sh"},
		"rst": {".. code-block:: sh\n\n   vale sync\n", "sh"}, "org": {"#+begin_src sh\nvale sync\n#+end_src\n", "sh"},
		"html": {"<pre><code class=\"language-sh\">vale sync</code></pre>\n", "sh"}, "typ": {"```sh\nvale sync\n```\n", "sh"},
		"tex": {"\\begin{minted}{sh}\nvale sync\n\\end{minted}\n", "sh"}, "qdoc": {"\\qml\nItem {}\n\\endqml\n", "qml"},
	}},
	{"inline HTML", "html", map[string][2]string{
		"md": {"Line<br>break.\n", "<br>"}, "mdx": {"Line<br />break.\n", "<br />"},
		"adoc": {"Line+++<br>+++break.\n", "+++<br>+++"}, "org": {"Line@@html:<br>@@break.\n", "@@html:<br>@@"},
	}},
	{"markers that make no emphasis", "delimiter", map[string][2]string{
		"md": {"Some * loose * words.\n", "* loose *"}, "adoc": {"Some * loose * words.\n", "* loose *"},
		"rst": {"Some * loose * words.\n", "* loose *"}, "org": {"Some * loose * words.\n", "* loose *"},
	}},
	{"emphasis inside a word", "emphasis.intraword", map[string][2]string{
		"md": {"The *n*th time.\n", "*n*"}, "adoc": {"The __n__th time.\n", "__n__"},
		"rst": {"The *n*\\ th time.\n", "*n*"}, "html": {"<p>The <em>n</em>th time.</p>\n", "<em>n</em>"},
		"tex": {"The \\emph{n}th time.\n", "\\emph{n}"}, "qdoc": {"The \\e{n}th time.\n", "\\e{n}"},
	}},
	{"front matter", "frontmatter", map[string][2]string{
		"md":   {"---\ntitle: A page\n---\n\nText.\n", "---\ntitle: A page\n---"},
		"adoc": {"= A page\n:author: Me\n\nText.\n", ":author: Me"},
		"rst":  {":orphan:\n\nText.\n", ":orphan:"},
		"org":  {"#+title: A page\n\nText.\n", "#+title: A page"},
		"typ":  {"#set document(title: \"A page\")\n\nText.\n", "#set document(title: \"A page\")"},
		"tex":  {"\\documentclass{article}\n\\usepackage{hyperref}\n\\begin{document}\nText.\n\\end{document}\n", "\\documentclass{article}\n\\usepackage{hyperref}\n\\begin{document}"},
		"html": {"<head><title>A page</title></head>\n\n<p>Text.</p>\n", "<head><title>A page</title></head>"},
	}},
}

// scopeSource is how format writes a row's thing: a Markdown dialect writes
// it as Markdown does unless it has a way of its own.
func scopeSource(src map[string][2]string, format string) ([2]string, bool) {
	if s, ok := src[format]; ok {
		return s, true
	}
	if inlineFamily(format) == "md" {
		s, ok := src["md"]
		return s, ok
	}
	return [2]string{}, false
}

// scopeCell reports whether a rule on `raw & <scope>` is handed want, and
// nothing else, from src: "ok", "nothing", or what it was handed.
func scopeCell(t *testing.T, format, src, scope, want string) string {
	t.Helper()
	parts := strings.Split(scope, ".")
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/Span.yml", []byte("extends: existence\nmessage: m\nscope: 'raw & "+parts[0]+"'\n"))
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
		rest, ok := strings.CutPrefix(b.Scope, check.RawSpan+".")
		if !ok {
			return
		}
		has := strings.Split(rest, ".")
		for _, p := range parts {
			if !slices.Contains(has, p) {
				return
			}
		}
		got = append(got, b.Text)
	}
	if _, err = l.LintStringAs(asPage(format, src), "t."+format); err != nil {
		return "error"
	}
	switch {
	case len(got) == 0:
		return "nothing"
	case len(got) == 1 && got[0] == want:
		return "ok"
	}
	return "`" + strings.ReplaceAll(strings.ReplaceAll(strings.Join(got, "` `"), "|", "\\|"), "\n", "⏎") + "`"
}

// scopeRows is a row per scopeParity entry.
func scopeRows(t *testing.T) ([][]string, int, int) {
	t.Helper()
	var rows [][]string
	ok, total := 0, 0
	for _, s := range scopeParity {
		row := []string{s.name + " (`" + s.scope + "`)"}
		for _, f := range conformanceFormats {
			src, has := scopeSource(s.src, f)
			if !has {
				row = append(row, "")
				continue
			}
			cell := scopeCell(t, f, src[0], s.scope, src[1])
			total++
			if cell == "ok" {
				ok++
				cell = "✓"
			}
			row = append(row, cell)
		}
		rows = append(rows, row)
	}
	return rows, ok, total
}

// countCase is a page in one format, the word that finds a block on it,
// and what a count of that block must be.
type countCase struct {
	src, key string
	want     int
}

// markerList is an ordered list in each format, its second item numbered
// wider than its first and set closer to its marker.
var markerList = map[string]string{
	"md": "9.  nine\n10. ten\n", "adoc": "9.  nine\n10. ten\n", "rst": "9.  nine\n10. ten\n",
	"org": "9.  nine\n10. ten\n", "typ": "9.  nine\n10. ten\n",
	"tex":  "\\begin{enumerate}\n\\item  nine\n\\item ten\n\\end{enumerate}\n",
	"qdoc": "\\list 1\n\\li  nine\n\\li ten\n\\endlist\n",
	"html": "<ol>\n<li>nine</li>\n<li>ten</li>\n</ol>\n",
}

// markerWant is what an item of markerList gives a count, by whether the
// format writes numbers and space after a marker at all.
func markerWant(format, count, key string) int {
	numbered, spaced := writesNumbers[format], format != "html"
	ten := key == "ten"
	switch count {
	case "number":
		switch {
		case !numbered:
			return -1
		case ten:
			return 10
		}
		return 9
	case "number_width":
		switch {
		case !numbered:
			return 0
		case ten:
			return 2
		}
		return 1
	case "marker_space":
		switch {
		case !spaced:
			return 0
		case ten:
			return 1
		}
		return 2
	case "list_aligned":
		return btoi(!numbered)
	case "list_single":
		return 1
	}
	return 0
}

// countParity is, for each count a rule reads off how a page is written,
// the cases in each format that say whether it is given.
func countParity() []struct {
	name  string
	cases func(format string) []countCase
} {
	fromScope := func(name string) map[string][2]string {
		for _, s := range scopeParity {
			if s.scope == name {
				return s.src
			}
		}
		return nil
	}
	comments, matter := fromScope("comment"), fromScope("frontmatter")
	closed := map[string]string{
		"md": "```sh\nvale sync\n```\n", "adoc": "----\nvale sync\n----\n", "org": "#+begin_src sh\nvale sync\n#+end_src\n",
		"typ": "```sh\nvale sync\n```\n", "tex": "\\begin{verbatim}\nvale sync\n\\end{verbatim}\n",
		"html": "<pre>\nvale sync\n</pre>\n", "qdoc": "\\code\nvale sync\n\\endcode\n",
	}
	open := map[string]string{
		"md": "Text.\n\n```sh\nvale sync\n", "adoc": "Text.\n\n----\nvale sync\n",
		"tex": "Text.\n\n\\begin{verbatim}\nvale sync\n", "qdoc": "Text.\n\n\\code\nvale sync\n",
	}
	pick := func(m map[string]string, f string) (string, bool) {
		if s, ok := m[f]; ok {
			return s, true
		}
		if inlineFamily(f) == "md" {
			s, ok := m["md"]
			return s, ok
		}
		return "", false
	}
	rows := []struct {
		name  string
		cases func(format string) []countCase
	}{
		{"comment_before", func(f string) []countCase {
			if s, ok := scopeSource(comments, f); ok {
				return []countCase{{s[0], "Text", 1}}
			}
			return nil
		}},
		{"front_matter", func(f string) []countCase {
			if s, ok := scopeSource(matter, f); ok {
				return []countCase{{s[0], "Text", strings.Count(s[1], "\n") + 1}}
			}
			return nil
		}},
		{"after_front_matter", func(f string) []countCase {
			if s, ok := scopeSource(matter, f); ok {
				return []countCase{{s[0], "Text", 1}}
			}
			return nil
		}},
		{"fence_closed", func(f string) []countCase {
			var cases []countCase
			if s, ok := pick(closed, f); ok {
				cases = append(cases, countCase{s, "vale sync", 1})
			}
			if s, ok := pick(open, f); ok {
				cases = append(cases, countCase{s, "vale sync", 0})
			}
			return cases
		}},
	}
	for _, count := range []string{"number", "number_width", "marker_space", "list_aligned", "list_single", "list_indent", "indent"} {
		rows = append(rows, struct {
			name  string
			cases func(format string) []countCase
		}{count, func(f string) []countCase {
			s, ok := pick(markerList, f)
			if !ok {
				return nil
			}
			return []countCase{{s, "nine", markerWant(f, count, "nine")}, {s, "ten", markerWant(f, count, "ten")}}
		}})
	}
	return rows
}

// countOf is a count of the first block on src, in format, that holds key.
func countOf(t *testing.T, format, src, key, count string) (int, bool) {
	t.Helper()
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/Block.yml", []byte("extends: existence\nmessage: m\nnonword: true\nscope: 'raw & doc(*)'\ntokens: ['zzzz']\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, found := 0, false
	re := regexp.MustCompile(regexp.QuoteMeta(key))
	l.BlockHook = func(b nlp.Block) {
		if found || !strings.HasPrefix(b.Scope, check.RawBlock) || b.Layout == nil || !re.MatchString(b.Text) {
			return
		}
		got, _ = b.Layout.Get(count)
		found = true
	}
	if _, err = l.LintStringAs(asPage(format, src), "t."+format); err != nil {
		t.Fatal(err)
	}
	return got, found
}

// countRows is a row per countParity entry.
func countRows(t *testing.T) ([][]string, int, int) {
	t.Helper()
	var rows [][]string
	ok, total := 0, 0
	for _, c := range countParity() {
		row := []string{"`" + c.name + "`"}
		for _, f := range conformanceFormats {
			cases := c.cases(f)
			if len(cases) == 0 {
				row = append(row, "")
				continue
			}
			cell := "ok"
			for _, k := range cases {
				got, found := countOf(t, f, k.src, k.key, c.name)
				if !found {
					cell = "no " + k.key
					break
				}
				if got != k.want {
					cell = k.key + ": " + strconv.Itoa(got)
					break
				}
			}
			total++
			if cell == "ok" {
				ok++
				cell = "✓"
			}
			row = append(row, cell)
		}
		rows = append(rows, row)
	}
	return rows, ok, total
}

// shortRow is a table in each format whose last row has one cell of two,
// and the line that row is written on.
var shortRow = map[string]struct {
	src  string
	line int
}{
	"md":   {"| A | B |\n|---|---|\n| 1 | 2 |\n| 3 |\n", 4},
	"adoc": {"|===\n| A | B\n\n| 1 | 2\n| 3\n|===\n", 5},
	"rst":  {"=== ===\nA   B\n=== ===\n1   2\n3\n=== ===\n", 5},
	"org":  {"| A | B |\n|---+---|\n| 1 | 2 |\n| 3 |\n", 4},
	"html": {"<table>\n<tr><th>A</th><th>B</th></tr>\n<tr><td>1</td><td>2</td></tr>\n<tr><td>3</td></tr>\n</table>\n", 4},
	"typ":  {"#table(\n  columns: 2,\n  [A], [B],\n  [1], [2],\n  [3],\n)\n", 5},
	"tex":  {"\\begin{tabular}{ll}\nA & B \\\\\n1 & 2 \\\\\n3 \\\\\n\\end{tabular}\n", 4},
	"qdoc": {"\\table\n\\header\n    \\li A\n    \\li B\n\\row\n    \\li 1\n    \\li 2\n\\row\n    \\li 3\n\\endtable\n", 8},
}

// tableRuleRow is whether a rule that asks each row of a table whether it
// has as many cells as the header finds the short row, and only it.
func tableRuleRow(t *testing.T) ([][]string, int, int) {
	t.Helper()
	row := []string{"`cells != header_cells`"}
	ok, total := 0, 0
	for _, f := range conformanceFormats {
		c, has := shortRow[f]
		if !has && inlineFamily(f) == "md" {
			c, has = shortRow["md"]
		}
		if !has {
			row = append(row, "")
			continue
		}
		fs := system.NewMemFS()
		fs.AddFile("/styles/P/Cells.yml", []byte("extends: metric\nmessage: m\nscope: 'raw & doc(table)'\nformula: cells != header_cells\n"))
		cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
		if err != nil {
			t.Fatal(err)
		}
		l, err := NewLinter(cfg)
		if err != nil {
			t.Fatal(err)
		}
		files, err := l.LintStringAs(asPage(f, c.src), "t."+f)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, file := range files {
			for _, a := range file.Alerts {
				lines = append(lines, strconv.Itoa(a.Line-btoi(f == "qdoc")))
			}
		}
		cell := "✓"
		total++
		if len(lines) == 1 && lines[0] == strconv.Itoa(c.line) {
			ok++
		} else {
			cell = "lines " + strings.Join(lines, ",")
			if len(lines) == 0 {
				cell = "nothing"
			}
		}
		row = append(row, cell)
	}
	return [][]string{row}, ok, total
}

// metaParity is, by `meta.class.*` class, a page that writes a value of it
// each format's way, and the values a rule must be handed. A section's own
// id is an anchor beside the one written for it in rST and MyST.
var metaParity = []struct {
	name, class string
	src         map[string][2]string
}{
	{"an anchor", "anchor", map[string][2]string{
		"md": {"## Setup {#custom}\n", "custom"}, "myst": {"(custom)=\n## Setup\n", "setup|custom"},
		"mdoc": {"## Setup {% #custom %}\n", "custom"}, "adoc": {"[#custom]\n== Setup\n", "custom"},
		"rst": {".. _custom:\n\nSetup\n-----\n", "setup|custom"}, "org": {"** Setup\n:PROPERTIES:\n:CUSTOM_ID: custom\n:END:\n", "custom"},
		"html": {"<h2 id=\"custom\">Setup</h2>\n", "custom"}, "typ": {"== Setup <custom>\n", "custom"},
		"tex": {"\\section{Setup}\\label{custom}\n", "custom"}, "qdoc": {"\\target custom\n\\section1 Setup\n", "custom"},
	}},
	{"a footnote's label", "footnote", map[string][2]string{
		"md": {"A claim.[^n1]\n\n[^n1]: The source.\n", "n1"}, "adoc": {"A claim.footnote:n1[The source.]\n", "n1"},
		"rst": {"A claim. [n1]_\n\n.. [n1] The source.\n", "n1"}, "org": {"A claim.[fn:n1]\n\n[fn:n1] The source.\n", "n1"},
		"typ": {"A claim.#footnote[The source.] <n1>\n", "n1"}, "tex": {"A claim.\\footnotemark[1]\n\n\\footnotetext[1]{The source.}\n", "1"},
	}},
	{"a footnote reference's label", "footnote-reference", map[string][2]string{
		"md": {"A claim.[^n1]\n\n[^n1]: The source.\n", "n1"}, "adoc": {"A claim.footnote:n1[]\n", "n1"},
		"rst": {"A claim. [n1]_\n\n.. [n1] The source.\n", "n1"}, "org": {"A claim.[fn:n1]\n\n[fn:n1] The source.\n", "n1"},
		"typ": {"A claim.#footnote(<n1>)\n", "n1"}, "tex": {"A claim.\\footnotemark[1]\n\n\\footnotetext[1]{The source.}\n", "1"},
	}},
	{"an image with no alt text", "noalt", map[string][2]string{
		"md": {"![](a.png)\n\n![Alt](b.png)\n", "a.png"}, "adoc": {"image::a.png[]\n\nimage::b.png[Alt]\n", "a.png"},
		"rst":  {".. image:: a.png\n\n.. image:: b.png\n   :alt: Alt\n", "a.png"},
		"org":  {"[[./a.png]]\n\n#+ATTR_HTML: :alt Alt\n[[./b.png]]\n", "./a.png"},
		"html": {"<p><img src=\"a.png\"></p>\n<p><img src=\"b.png\" alt=\"Alt\"></p>\n", "a.png"},
		"typ":  {"#image(\"a.png\")\n\n#image(\"b.png\", alt: \"Alt\")\n", "a.png"},
		"tex":  {"\\includegraphics{a.png}\n\n\\includegraphics[alt={Alt}]{b.png}\n", "a.png"},
		"qdoc": {"\\image a.png\n\n\\image b.png Alt\n", "a.png"},
	}},
	{"a tag's named attribute", "title", map[string][2]string{
		"mdoc": {"{% callout title=\"Heads up\" %}\nText.\n{% /callout %}\n", "Heads up"},
		"mdx":  {"<Callout title=\"Heads up\">\n\nText.\n\n</Callout>\n", "Heads up"},
		"qmd":  {"::: {.callout-note title=\"Heads up\"}\nText.\n:::\n", "Heads up"},
		"myst": {"```{note}\n:title: Heads up\n\nText.\n```\n", "Heads up"},
		"rst":  {".. note::\n   :title: Heads up\n\n   Text.\n", "Heads up"},
		"adoc": {"[NOTE,title=\"Heads up\"]\n====\nText.\n====\n", "Heads up"},
		"html": {"<x-callout title=\"Heads up\">Text.</x-callout>\n", "Heads up"},
		"typ":  {"#callout(title: \"Heads up\")[Text.]\n", "Heads up"},
	}},
	{"a link definition's label", "definition", map[string][2]string{
		"md":   {"See [the guide][g] now.\n\n[g]: https://example.com/g\n", "g"},
		"rst":  {"See `the guide`_ now.\n\n.. _the guide: https://example.com/g\n", "the guide"},
		"adoc": {"See {url-g}[the guide] now.\n\n:url-g: https://example.com/g\n", "url-g"},
		"org":  {"See [[g:x][the guide]] now.\n\n#+LINK: g https://example.com/\n", "g"},
	}},
	{"a link reference's label", "reference", map[string][2]string{
		"md":   {"See [the guide][g] now.\n\n[g]: https://example.com/g\n", "g"},
		"rst":  {"See `the guide`_ now.\n\n.. _the guide: https://example.com/g\n", "the guide"},
		"adoc": {"See {url-g}[the guide] now.\n\n:url-g: https://example.com/g\n", "url-g"},
		"org":  {"See [[g:x][the guide]] now.\n\n#+LINK: g https://example.com/\n", "g"},
	}},
}

// metaValueCell reports whether a rule on `meta.class.<class>` is handed
// want, and nothing else, where src writes it, and whether `in` knows it.
func metaValueCell(t *testing.T, format, src, class, want string) string {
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
	page := asPage(format, src)
	var got []string
	placed := true
	l.BlockHook = func(b nlp.Block) {
		parts := strings.Split(strings.TrimSuffix(b.Scope, "."+format), ".")
		if parts[0] != "meta" || !slices.Contains(parts, class) {
			return
		}
		got = append(got, b.Text)
		if !strings.Contains(src, b.Text) {
			return // made, not written
		}
		if b.Offset < 0 || !strings.HasPrefix(page[min(b.Offset, len(page)):], b.Text) {
			placed = false
		}
	}
	files, err := l.LintStringAs(page, "t."+format)
	if err != nil || len(files) != 1 {
		return "error"
	}
	values := strings.Split(want, "|")
	known := files[0].Scoped["meta.class."+class]
	switch {
	case len(got) == 0:
		return "nothing"
	case !slices.Equal(got, values):
		return "`" + strings.Join(got, "` `") + "`"
	case !placed:
		return "misplaced"
	case !slices.Equal(known, values):
		return "`in`: " + strings.Join(known, ", ")
	}
	return "ok"
}

// metaRows is a row per metaParity entry.
func metaRows(t *testing.T) ([][]string, int, int) {
	t.Helper()
	var rows [][]string
	ok, total := 0, 0
	for _, m := range metaParity {
		row := []string{m.name + " (`meta.class." + m.class + "`)"}
		for _, f := range conformanceFormats {
			src, has := scopeSource(m.src, f)
			if !has {
				row = append(row, "")
				continue
			}
			cell := metaValueCell(t, f, src[0], m.class, src[1])
			total++
			if cell == "ok" {
				ok++
				cell = "✓"
			}
			row = append(row, cell)
		}
		rows = append(rows, row)
	}
	return rows, ok, total
}

// linkedOf is what a script on the page is given as `links`, `anchors` and
// `definitions` for src.
func linkedOf(t *testing.T, format, src string) (*nlp.Linked, string) {
	t.Helper()
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/Links.yml", []byte("extends: script\nmessage: m\nscope: raw\nscript: |\n  n := len(links) + len(anchors) + len(definitions)\n  matches := []\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	page := asPage(format, src)
	var got *nlp.Linked
	l.BlockHook = func(b nlp.Block) {
		if strings.HasPrefix(b.Scope, "raw.") && b.Links != nil {
			got = b.Links
		}
	}
	if _, err = l.LintStringAs(page, "t."+format); err != nil {
		return nil, page
	}
	return got, page
}

// linkedParity is, by the name a script reads, the metaParity pages that
// write one and how to read what came back: each entry's kind and value,
// and whether it is placed where the page writes the value.
var linkedParity = []struct {
	name, kind, from string
}{
	{"anchors", "", "an anchor"},
	{"definitions", "link", "a link definition's label"},
	{"definitions", "footnote", "a footnote's label"},
	{"links", "reference", "a link reference's label"},
	{"links", "footnote", "a footnote reference's label"},
}

// linkedCell reports whether a script is given want under name, placed.
func linkedCell(t *testing.T, format, src, name, kind, want string) string {
	t.Helper()
	linked, page := linkedOf(t, format, src)
	if linked == nil {
		return "nothing"
	}
	var got []string
	placed := true
	add := func(entryKind, value string, begin, end int) {
		if kind != "" && entryKind != kind {
			return
		}
		got = append(got, value)
		if strings.Contains(src, value) && (begin < 0 || end > len(page) || page[begin:end] != value) {
			placed = false
		}
	}
	switch name {
	case "anchors":
		for _, a := range linked.Anchors {
			add(a.Kind, a.ID, a.Begin, a.End)
		}
	case "definitions":
		for _, d := range linked.Definitions {
			add(d.Kind, d.Label, d.Begin, d.End)
			if kind == d.Kind && !d.Used {
				return "unused"
			}
			if kind == "link" && d.Target == "" {
				return "no target"
			}
		}
	default:
		for _, l := range linked.Links {
			add(l.Kind, l.Text, l.Begin, l.End)
		}
	}
	switch {
	case len(got) == 0:
		return "nothing"
	case !slices.Equal(got, strings.Split(want, "|")):
		return "`" + strings.Join(got, "` `") + "`"
	case !placed:
		return "misplaced"
	}
	return "ok"
}

// linkedRows is a row per linkedParity entry, and one for a link's target.
func linkedRows(t *testing.T) ([][]string, int, int) {
	t.Helper()
	var rows [][]string
	ok, total := 0, 0
	count := func(cell string) string {
		total++
		if cell == "ok" {
			ok++
			return "✓"
		}
		return cell
	}
	for _, p := range linkedParity {
		var from map[string][2]string
		for _, m := range metaParity {
			if m.name == p.from {
				from = m.src
			}
		}
		title := p.from + " (script `" + p.name + "`)"
		row := []string{title}
		for _, f := range conformanceFormats {
			src, has := scopeSource(from, f)
			if !has {
				row = append(row, "")
				continue
			}
			row = append(row, count(linkedCell(t, f, src[0], p.name, p.kind, src[1])))
		}
		rows = append(rows, row)
	}
	return rows, ok, total
}

// proseParity is, by corpus construct, what a rule on a prose scope is
// handed: each scope, past its classes, and the text it holds. A format
// that writes the construct differently says what it is handed instead.
var proseParity = []struct {
	construct, want string
	not             map[string]string
}{
	// A lone reST section is the page's title; `**` is Org's second level.
	{"heading", "text.heading.h2«Install it»", map[string]string{"rst": "text.heading.h1«Install it»", "org": "text.heading.h3«Install it»"}},
	{"paragraph", "text«Some plain prose here.»", nil},
	{"bullet list", "text.list«one» text.list«two»", nil},
	{"ordered list", "text.list«one» text.list«two»", nil},
	{"task list", "text.list«done» text.list«todo»", nil},
	// Typst's table and LaTeX's tabular write no header here.
	{"table", "text.table.cell«1» text.table.cell«2» text.table.header«A» text.table.header«B»", map[string]string{
		"typ": "text.table.cell«1» text.table.cell«2» text.table.cell«A» text.table.cell«B»",
		"tex": "text.table.cell«1» text.table.cell«2» text.table.cell«A» text.table.cell«B»",
	}},
	{"quote", "text.blockquote«Quoted words here.»", map[string]string{"rst": "text.blockquote«Quoted words here.» text«Lead in.»"}},
	// Neither Org's nor LaTeX's image here has alt text; Quarto's is a figure.
	{"image", "text.attr.alt«A plot»", map[string]string{"org": "", "tex": "", "qmd": "text.attr.alt«A plot» text.figure.caption«A plot»"}},
	// Markdown's title is no caption, and some formats write no alt text.
	{"figure+caption", "text.attr.alt«A plot» text.figure.caption«The plot»", map[string]string{
		"md": "text.attr.alt«A plot»", "qmd": "text.attr.alt«The plot» text.figure.caption«The plot»",
		"myst": "text.figure.caption«The plot»", "rst": "text.figure.caption«The plot»", "org": "text.figure.caption«The plot»",
		"tex": "text.figure.caption«The plot»", "qdoc": "text.figure.caption«The plot»",
	}},
	// Markdown and MDX have no admonition: it is what they write.
	{"admonition", "text«Mind this.»", map[string]string{"md": "text.blockquote«[!NOTE] Mind this.»", "mdx": "text«:::note Mind this. :::»"}},
	{"math block", "", nil},
	// A title is a heading, and other front matter no prose. This page in
	// LaTeX has no title.
	{"front matter", "text.frontmatter.title«A page» text«Text.»", map[string]string{
		"adoc": "text.heading.h1«A page» text«Text.»", "org": "text.heading.h1«A page» text«Text.»",
		"typ": "text.heading.h1«A page» text«Text.»", "rst": "text«Text.»", "tex": "text«Text.»",
	}},
	{"footnote", "text«A claim.» text«The source.»", nil},
	{"rule", "text«After.» text«Before.»", nil},
	{"comment", "text«Text.»", nil},
}

// proseCell is what rules on prose scopes are handed from src, in the form
// proseParity says it: "ok" when it is want.
func proseCell(t *testing.T, format, src, want string) string {
	t.Helper()
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/M.yml", []byte("extends: existence\nmessage: m\ntokens: [zzzz]\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	classes := regexp.MustCompile(`\.class\.[\w-]+|\.in\.[\w-]+`)
	seen := map[string]bool{}
	l.BlockHook = func(b nlp.Block) {
		scope := strings.TrimSuffix(b.Scope, "."+format)
		if !strings.HasPrefix(scope, "text") {
			return
		}
		// What is masked, code or a mark the converter made, is no text.
		text := strings.Join(strings.Fields(strings.ReplaceAll(b.Text, "*", " ")), " ")
		if text != "" {
			seen[classes.ReplaceAllString(scope, "")+"«"+text+"»"] = true
		}
	}
	if _, err = l.LintStringAs(asPage(format, src), "t."+format); err != nil {
		return "error"
	}
	got := make([]string, 0, len(seen))
	for k := range seen {
		got = append(got, k)
	}
	sort.Strings(got)
	if strings.Join(got, " ") == want {
		return "ok"
	}
	if len(got) == 0 {
		return "nothing"
	}
	return "`" + strings.ReplaceAll(strings.Join(got, " "), "|", "\\|") + "`"
}

// proseRows is a row per proseParity entry.
func proseRows(t *testing.T) ([][]string, int, int) {
	t.Helper()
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
	var rows [][]string
	ok, total := 0, 0
	for _, p := range proseParity {
		row := []string{p.construct + " (prose)"}
		for _, f := range conformanceFormats {
			src, has := cases[p.construct].Sources[f]
			if !has {
				row = append(row, "")
				continue
			}
			want := p.want
			if w, differs := p.not[f]; differs {
				want = w
			}
			cell := proseCell(t, f, src, want)
			total++
			if cell == "ok" {
				ok++
				cell = "✓"
			}
			row = append(row, cell)
		}
		rows = append(rows, row)
	}
	return rows, ok, total
}

// summaryParity is, for each construct, the counts a rule on the whole page
// is given: the ones a `metric` formula names, those not 0. Where a format
// differs, it says so in its own way of writing the construct.
var summaryParity = []struct {
	construct, want string
	not             map[string]string
}{
	// rST's one section is the page's title; Org's `*` is h2, as `#+title`
	// is h1.
	{"heading", "heading_h2=1", map[string]string{"rst": "heading_h1=1", "org": "heading_h3=1"}},
	{"paragraph", "paragraphs=1 sentences=1 words=4", nil},
	{"bullet list", "list=2 sentences=2 words=2", nil},
	{"ordered list", "list=2 sentences=2 words=2", nil},
	{"task list", "list=2 sentences=2 words=2", nil},
	// These have no definition lists: the page is a paragraph.
	{"definition list", "paragraphs=2 sentences=2 words=3", map[string]string{
		"md": "paragraphs=1 sentences=1 words=3", "mdx": "paragraphs=1 sentences=1 words=3",
		"myst": "paragraphs=1 sentences=1 words=3", "mdoc": "paragraphs=1 sentences=1 words=3",
		"Rmd": "paragraphs=1 sentences=1 words=3",
	}},
	{"table", "sentences=4 words=4", nil},
	{"code block", "pre=1", nil},
	// rST needs a paragraph above an indented quote.
	{"quote", "blockquote=1 sentences=1 words=3", map[string]string{"rst": "blockquote=1 paragraphs=1 sentences=2 words=5"}},
	{"image", "", nil},
	{"figure+caption", "", nil},
	// Neither has admonitions: the page is what it writes.
	{"admonition", "paragraphs=1 sentences=1 words=2", map[string]string{
		"md": "blockquote=1 sentences=1 words=3", "mdx": "paragraphs=1 sentences=2 words=3",
	}},
	{"math block", "", nil},
	{"rule", "paragraphs=2 sentences=2 words=2", nil},
	// These write the page's title in their front matter.
	{"front matter", "paragraphs=1 sentences=1 words=1", map[string]string{
		"adoc": "heading_h1=1 paragraphs=1 sentences=1 words=1", "org": "heading_h1=1 paragraphs=1 sentences=1 words=1",
		"typ": "heading_h1=1 paragraphs=1 sentences=1 words=1",
	}},
	{"comment", "paragraphs=1 sentences=1 words=1", nil},
	{"footnote", "paragraphs=2 sentences=2 words=4", nil},
	{"details", "paragraphs=2 sentences=2 words=3", nil},
	{"include", "", nil},
	{"link", "paragraphs=1 sentences=1 words=3", nil},
	{"reference link", "paragraphs=1 sentences=1 words=3", nil},
	{"autolink", "paragraphs=1 sentences=1 words=1", nil},
	{"explicit anchor", "heading_h2=1", map[string]string{"rst": "heading_h1=1", "org": "heading_h3=1"}},
	{"wiki link", "paragraphs=1 sentences=1 words=2", nil},
}

// summaryCounts are the counts a page-level formula can name.
var summaryCounts = map[string]bool{"pre": true, "list": true, "blockquote": true, "paragraphs": true}

// summaryCell is the counts a `summary` rule is given for src.
func summaryCell(t *testing.T, format, src string) string {
	t.Helper()
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/M.yml", []byte("extends: metric\nmessage: m\nformula: words\ncondition: '> 100000'\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, seen := []string{}, false
	l.BlockHook = func(b nlp.Block) {
		if !strings.HasPrefix(b.Scope, "summary") {
			return
		}
		seen = true
		for k, v := range b.Metrics {
			k = strings.ReplaceAll(k, ".", "_")
			if v != 0 && (summaryCounts[k] || strings.HasPrefix(k, "heading_h")) {
				got = append(got, k+"="+strconv.Itoa(v))
			}
		}
		doc := b.Summarize()
		for k, v := range map[string]float64{"words": doc.NumWords, "sentences": doc.NumSentences} {
			if v != 0 {
				got = append(got, k+"="+strconv.Itoa(int(v)))
			}
		}
	}
	if _, err = l.LintStringAs(asPage(format, src), "t."+format); err != nil {
		return "error"
	}
	if !seen {
		return "nothing"
	}
	sort.Strings(got)
	return strings.Join(got, " ")
}

// summaryRows is a row per summaryParity entry.
func summaryRows(t *testing.T) ([][]string, int, int) {
	t.Helper()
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
	var rows [][]string
	ok, total := 0, 0
	for _, p := range summaryParity {
		row := []string{p.construct + " (summary)"}
		for _, f := range conformanceFormats {
			src, has := cases[p.construct].Sources[f]
			if !has {
				row = append(row, "")
				continue
			}
			want := p.want
			if w, differs := p.not[f]; differs {
				want = w
			}
			cell := summaryCell(t, f, src)
			total++
			switch cell {
			case want:
				ok++
				cell = "✓"
			case "":
				cell = "none"
			default:
				cell = "`" + cell + "`"
			}
			row = append(row, cell)
		}
		rows = append(rows, row)
	}
	return rows, ok, total
}
