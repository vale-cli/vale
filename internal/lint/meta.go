package lint

import (
	"bytes"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/net/html"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// A document's machine-readable content is `meta`, classed with its kind:
//
//	meta.class.url       a link's target
//	meta.class.image     an image's source
//	meta.class.language  a code block's language
//	meta.class.anchor    an id a link can point at
//	meta.class.definition and meta.class.reference
//	                     the labels a Markdown page defines, and uses
//	meta.class.footnote and meta.class.footnote-reference
//	                     the footnotes it defines, and refers to
//
// Each is read as the page writes it. A link written with no target, and a
// block that could name a language and doesn't, are empty blocks, which is
// what lets `occurrence` with `min: 1` report what is missing.

// metaDoc is a page's `meta` values, read before the walk masks its lines.
type metaDoc struct {
	links  *core.LinkSet
	placed *placed
}

// markdownExts are the formats read as Markdown, whose parser says which
// lines each block is on.
var markdownExts = map[string]bool{".md": true, ".mdx": true, ".myst": true, ".mdoc": true, ".qmd": true}

// linedExts are the other formats whose reader says which lines each block
// is on, when it read the file as written.
var linedExts = map[string]bool{".qdoc": true}

// readMeta reads f's `meta` values, or nothing when no rule that runs on f
// asks for `meta`. tree is raw parsed, when it has been; p is the page's
// blocks, when they have been placed.
func (l *Linter) readMeta(f *core.File, raw []byte, tree *html.Node, p *placed) *metaDoc {
	if !l.runsScoped(f, "meta") {
		return nil
	}
	if tree == nil {
		doc, err := html.Parse(bytes.NewReader(raw))
		if err != nil {
			return nil
		}
		tree = doc
	}
	if p == nil {
		p = placeBlocks(f, tree)
	}
	if p == nil {
		// No block says where it is: the page's lines alone.
		p = &placed{src: strings.Join(f.Lines, ""), starts: make([]int, len(f.Lines)+1), owned: make([]*owner, len(f.Lines)+2)}
		for i, line := range f.Lines {
			p.starts[i+1] = p.starts[i] + len(line)
		}
	}
	return &metaDoc{links: collectLinks(f, tree), placed: p}
}

// lintMeta lints each value as `meta.class.<kind>`, where it is written.
func (l *Linter) lintMeta(f *core.File, m *metaDoc) error {
	if m == nil {
		return nil
	}
	p := m.placed

	lint := func(kind, value string, at int) error {
		blk := nlp.NewLinedBlock(p.src, value, "meta.class."+kind+f.RealExt, 0)
		blk.Offset = at
		if at >= 0 {
			// Placed by where it is, not by a line: a value that is missing
			// has no text to be found by, and is reported where it would be.
			blk.Line = -1
		}
		return l.lintBlock(f, blk, len(f.Lines), 0, at < 0)
	}

	// What each kind holds, for a rule that asks whether a value of one has
	// its counterpart in another: a fragment its anchor, a definition its
	// use. `conditional` reads these through `in`.
	{
		if f.Scoped == nil {
			f.Scoped = map[string][]string{}
		}
		add := func(kind, value string) {
			f.Scoped["meta.class."+kind] = append(f.Scoped["meta.class."+kind], value)
		}
		if m.links != nil {
			for _, link := range m.links.Links {
				switch link.Kind {
				case "link":
					add("url", link.Target)
				case "image":
					add("image", link.Target)
				}
			}
			for _, a := range m.links.Anchors {
				add("anchor", a.ID)
			}
		}
		for _, label := range f.Refs.Used {
			add("reference", refLabel(label))
		}
		for _, label := range f.Refs.Defined {
			add("definition", refLabel(label))
		}

		// An anchor is on the line of what it names; a definition is where
		// the page writes its label.
		if m.links != nil {
			for _, a := range m.links.Anchors {
				at := -1
				if a.Line >= 1 && a.Line < len(p.starts) {
					at = p.starts[a.Line-1]
				}
				if err := lint("anchor", a.ID, at); err != nil {
					return err
				}
			}
		}
		// A footnote, where it is used and where it is defined. Both are
		// written in the page's own text, so the page is read for them, code
		// left out.
		inCode := func(at int) bool {
			line := sort.SearchInts(p.starts, at+1)
			if line < 1 || line >= len(p.owned) {
				return false
			}
			o := p.owned[line]
			return o != nil && o.code
		}
		type note struct {
			kind, label string
			at          int
		}
		var notes []note
		var footnotes [][]int
		if markdownExts[f.NormedExt] && strings.Contains(p.src, "[^") {
			footnotes = reFootnote.FindAllStringSubmatchIndex(p.src, -1)
		}
		for _, loc := range footnotes {
			lineStart := strings.LastIndexByte(p.src[:loc[0]], '\n') + 1
			if inCode(loc[0]) || strings.Count(p.src[lineStart:loc[0]], "`")%2 == 1 {
				// Shown as code, in a block or a span: not a footnote.
				continue
			}
			n := note{kind: "footnote-reference", label: refLabel(p.src[loc[2]:loc[3]]), at: loc[2]}
			if loc[1] < len(p.src) && p.src[loc[1]] == ':' && strings.TrimLeft(p.src[lineStart:loc[0]], " \t>") == "" {
				n.kind = "footnote"
			}
			// Every one is known before any is judged: a reference is read
			// before the definition below it.
			add(n.kind, n.label)
			notes = append(notes, n)
		}
		for _, n := range notes {
			if err := lint(n.kind, n.label, n.at); err != nil {
				return err
			}
		}

		defined := map[string]bool{}
		for _, label := range f.Refs.Defined {
			defined[refLabel(label)] = true
		}
		var definitions [][]int
		if strings.Contains(p.src, "]:") {
			definitions = reDefinition.FindAllStringSubmatchIndex(p.src, -1)
		}
		for _, def := range definitions {
			if line := sort.SearchInts(p.starts, def[2]+1); line >= 1 && line < len(p.owned) {
				if o := p.owned[line]; o != nil && o.code {
					continue
				}
			}
			label := refLabel(p.src[def[2]:def[3]])
			if !defined[label] {
				continue // shown as code, or a footnote: not one the page defines
			}
			if err := lint("definition", label, def[2]); err != nil {
				return err
			}
		}
	}

	// after is how far along each line a target has been placed: a link
	// with no target is found by the bracket after the last one placed.
	after := map[int]int{}
	if m.links != nil {
		for _, link := range m.links.Links {
			var kind string
			switch link.Kind {
			case "link":
				kind = "url"
			case "image":
				kind = "image"
			default:
				continue
			}
			at := targetOffset(p, link, after[link.Line])
			if at >= 0 {
				after[link.Line] = at + len(link.Target) + 1
			}
			if err := lint(kind, link.Target, at); err != nil {
				return err
			}
		}
	}

	for _, c := range p.code {
		lang, at, can := codeLanguage(f.NormedExt, f.Lines, p.starts, c)
		if !can {
			continue
		}
		if err := lint("language", lang, at); err != nil {
			return err
		}
	}
	return nil
}

// targetOffset returns where a link's target is written, or -1. from is
// how far along its line the last target was placed.
func targetOffset(p *placed, link core.Link, from int) int {
	if link.Line < 1 || link.Line >= len(p.starts) {
		return -1
	}
	start, end := p.starts[link.Line-1], p.starts[link.Line]
	line := p.src[start:end]
	if len(link.Span) == 2 && link.Span[0] >= 1 {
		// Columns are characters; the offset is bytes.
		col := 1
		for i := range line {
			if col == link.Span[0] {
				return start + i
			}
			col++
		}
	}
	from = max(0, min(from-start, len(line)))
	if link.Target != "" {
		if i := strings.Index(line[from:], link.Target); i >= 0 {
			return start + from + i
		}
		return -1
	}
	// No target: where one would go, inside the brackets that hold none.
	for _, empty := range []string{"]()", `href=""`, "[]"} {
		if i := strings.Index(line[from:], empty); i >= 0 {
			return start + from + i + len(empty) - 1
		}
	}
	return start + from
}

// openers are how each format opens a block of code that can name its
// language, with the language as the first group.
var openers = map[string][]*regexp.Regexp{
	".adoc": {regexp.MustCompile(`^\[(?:source|listing)?(?:[%#.][\w-]+)*(?:\s*,\s*([\w+#.-]*))?`)},
	".rst":  {regexp.MustCompile(`^\s*\.\. (?:code-block|code|sourcecode)::[ \t]*([\w+#.-]*)`)},
	".org":  {regexp.MustCompile(`(?i)^\s*#\+begin_src[ \t]*([\w+#.-]*)`)},
	".tex": {
		regexp.MustCompile(`^\s*\\begin\{minted\}(?:\[[^\]]*\])?\{([\w+#.-]*)\}`),
		regexp.MustCompile(`^\s*\\begin\{lstlisting\}(?:\[[^\]]*?language=\{?([\w+#.-]+)[^\]]*\]|\[[^\]]*\]|)()?`),
	},
	".html": {regexp.MustCompile(`class="[^"]*\blang(?:uage)?-([\w+#.-]+)`)},
	// QDoc names a language by the command a block opens with.
	".qdoc": {regexp.MustCompile(`^\s*\\(qml|js|css)\b`)},
}

// fencedFormats write a block of code between fences.
var fencedFormats = map[string]bool{".md": true, ".mdx": true, ".myst": true, ".mdoc": true, ".qmd": true, ".typ": true}

// codeLanguage reads a block's language off the line that opens it: the
// language, where it is written (or where the block opens, when it names
// none), and whether the block could name one at all. Indented code, a
// literal block and plain `verbatim` can't, so they are missing nothing.
func codeLanguage(ext string, lines []string, starts []int, c codeSpan) (string, int, bool) {
	if c.first < 1 || c.first > len(lines) || c.indented {
		return "", 0, false
	}
	line := strings.TrimRight(lines[c.first-1], "\r\n")

	res := openers[ext]
	if fencedFormats[ext] {
		// Whatever follows the fence says what the block is: a language, or
		// in a dialect `{python}`, `{=html}` or `{.sh}`.
		loc := reFenceMark.FindStringSubmatchIndex(line)
		if loc == nil {
			return "", 0, false
		}
		info := strings.TrimLeft(line[loc[1]:], " \t")
		at := starts[c.first-1] + len(line) - len(info)
		word, _, _ := strings.Cut(strings.TrimSpace(info), " ")
		if word == "" {
			return "", starts[c.first-1] + loc[len(loc)-2], true
		}
		if name := strings.Trim(word, "{}.="); name != "" {
			return name, at + strings.Index(word, name), true
		}
		return word, at, true
	}
	for _, re := range res {
		loc := re.FindStringSubmatchIndex(line)
		if loc == nil {
			continue
		}
		if ext == ".adoc" && !strings.HasPrefix(line, "[source") && !strings.HasPrefix(line, "[,") {
			// A bare listing is text set apart, not code in a language.
			return "", 0, false
		}
		if len(loc) >= 4 && loc[2] >= 0 && loc[3] > loc[2] {
			return line[loc[2]:loc[3]], starts[c.first-1] + loc[2], true
		}
		if ext == ".html" {
			return "", 0, false
		}
		return "", starts[c.first-1] + len(line) - len(strings.TrimLeft(line, " \t")), true
	}
	return "", 0, false
}

// reFootnote is a footnote's label where it is used or defined: `[^label]`.
var reFootnote = regexp.MustCompile(`\[\^([^\]\s]+)\]`)

// reDefinition is a link reference definition: `[label]: target`.
var reDefinition = regexp.MustCompile(`(?m)^ {0,3}\[([^\]\n]+)\]:[ \t]*\S`)

// refLabel is a label as labels are matched: without regard to case, and
// with any run of whitespace as one space.
func refLabel(label string) string {
	return strings.ToLower(strings.Join(strings.Fields(label), " "))
}
