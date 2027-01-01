package lint

import (
	"bytes"
	"regexp"
	"strings"

	"golang.org/x/net/html"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// A document's machine-readable content is `meta`, classed with its kind:
//
//	meta.class.url       a link's target
//	meta.class.image     an image's source
//	meta.class.noalt     the source of an image with no alt text
//	meta.class.language  a code block's language
//	meta.class.anchor    an id a link can point at
//	meta.class.definition and meta.class.reference
//	                     the labels a page's links are defined by, and use
//	meta.class.footnote and meta.class.footnote-reference
//	                     the footnotes it defines, and refers to
//	meta.class.<name>    a tag's, directive's or component's attribute of
//	                     that name, as Markdoc's are
//
// Each is read as the page writes it. A link written with no target, and a
// block that could name a language and doesn't, are empty blocks, which is
// what lets `occurrence` with `min: 1` report what is missing.

// metaDoc is a page's `meta` values, read before the walk masks its lines.
type metaDoc struct {
	links  *core.LinkSet
	placed *placed
	// lint is whether a rule on `meta` runs; linked, whether a script
	// reads the page's links.
	lint, linked bool
	tree         *html.Node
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
	lint, linked := l.runsScoped(f, "meta"), l.runsScoped(f, check.PageLinks)
	if !lint && !linked {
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
	return &metaDoc{links: collectLinks(f, tree), placed: p, lint: lint, linked: linked, tree: tree}
}

// lintMeta lints each value as `meta.class.<kind>`, where it is written.
func (l *Linter) lintMeta(f *core.File, m *metaDoc) error {
	if m == nil {
		return nil
	}
	if m.linked {
		f.Linked = pageLinked(f, m)
	}
	if !m.lint {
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
					if noAlt(f, link) {
						add("noalt", link.Target)
					}
				}
			}
			for _, a := range m.links.Anchors {
				add("anchor", a.ID)
			}
		}
		// An anchor is where its id is written, or on the line of what it
		// names.
		if m.links != nil {
			for _, a := range m.links.Anchors {
				if err := lint("anchor", a.ID, anchorAt(p, a)); err != nil {
					return err
				}
			}
		}

		// Footnotes and labeled links, read where the page writes them, code
		// left out. Every one is known before any is judged: a reference is
		// read before the definition below it.
		inCode := p.inCode
		labels := pageLabels(f.NormedExt, p.src, f.Refs.Defined, f.Refs.Used, inCode)
		for _, l := range labels {
			add(l.kind, refLabel(l.value))
		}
		// An attribute's value is known as written: it is no label.
		for _, a := range pageAttrs(f.NormedExt, p.src, inCode) {
			add(a.name, a.value)
			labels = append(labels, label{kind: a.name, value: a.value, at: a.at})
		}
		for _, l := range labels {
			if err := lint(l.kind, l.value, l.at); err != nil {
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
			if link.Target == "" && attrTarget(f, link) {
				continue
			}
			at := targetOffset(p, link, after[link.Line])
			if at >= 0 {
				after[link.Line] = at + len(link.Target) + 1
			}
			if err := lint(kind, link.Target, at); err != nil {
				return err
			}
			if kind == "image" && noAlt(f, link) {
				if err := lint("noalt", link.Target, at); err != nil {
					return err
				}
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

// reAttrTarget is an AsciiDoc link whose target opens with an attribute.
var reAttrTarget = regexp.MustCompile(`(?:link:|xref:|mailto:|^|[\s(])\{[\w-]+\}[^\s\[\]]*\[`)

// attrTarget says whether a link with no target was written with one the
// page doesn't define: `link:{guide}[text]`, with `guide` set elsewhere.
func attrTarget(f *core.File, link core.Link) bool {
	if f.NormedExt != ".adoc" || link.Line < 1 || link.Line > len(f.Lines) {
		return false
	}
	return reAttrTarget.MatchString(f.Lines[link.Line-1])
}

// noAlt says whether an image has no alt text. The formats whose converter
// makes one up are read as written.
func noAlt(f *core.File, link core.Link) bool {
	if link.Kind != "image" {
		return false
	}
	if link.Line < 1 || link.Line > len(f.Lines) {
		return strings.TrimSpace(link.Text) == ""
	}
	line := f.Lines[link.Line-1]
	switch f.NormedExt {
	case ".adoc":
		// `image::a.png[]`: no first attribute and no `alt=`.
		i := strings.Index(line, link.Target+"[")
		if i < 0 {
			break
		}
		attrs, _, _ := strings.Cut(line[i+len(link.Target)+1:], "]")
		first, _, _ := strings.Cut(attrs, ",")
		return !strings.Contains(attrs, "alt=") && (strings.TrimSpace(first) == "" || strings.Contains(first, "="))
	case ".rst":
		// The directive's options, indented below it.
		for _, next := range f.Lines[link.Line:] {
			if strings.TrimSpace(next) == "" || next[0] != ' ' && next[0] != '\t' {
				break
			}
			if strings.HasPrefix(strings.TrimSpace(next), ":alt:") {
				return false
			}
		}
		return true
	case ".org":
		// `#+ATTR_HTML: :alt text` above it.
		for n := link.Line - 2; n >= 0 && strings.HasPrefix(strings.TrimSpace(f.Lines[n]), "#+"); n-- {
			if strings.Contains(f.Lines[n], ":alt ") {
				return false
			}
		}
		return true
	}
	return strings.TrimSpace(link.Text) == ""
}

// anchorAt is where a's id is written: on the line of what it names or
// near it, as `[#id]` above a heading or `:CUSTOM_ID:` below one. It is
// the line's start when the id is made, not written, and -1 when a has no
// line.
func anchorAt(p *placed, a core.Anchor) int {
	if a.Line < 1 || a.Line >= len(p.starts) {
		return -1
	}
	word := func(b byte) bool {
		return b == '-' || b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
	}
	// Written as an id first, as `#id`, `<id>` or `{id}`, then as a word.
	for _, marked := range []bool{true, false} {
		for _, d := range []int{0, -1, 1, -2, 2, -3, 3} {
			line := a.Line + d
			if line < 1 || line >= len(p.starts) {
				continue
			}
			start, end := p.starts[line-1], p.starts[line]
			for from := start; from < end; {
				i := strings.Index(p.src[from:end], a.ID)
				if i < 0 {
					break
				}
				at := from + i
				from = at + 1
				if at > 0 && p.src[at-1] != '_' && word(p.src[at-1]) || at+len(a.ID) < len(p.src) && word(p.src[at+len(a.ID)]) {
					continue
				}
				if !marked || at > 0 && strings.IndexByte("#_(<{\"'[=", p.src[at-1]) >= 0 {
					return at
				}
			}
		}
	}
	return p.starts[a.Line-1]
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
