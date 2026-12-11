package docscheck

import (
	"bytes"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"

	"github.com/vale-cli/vale/v3/internal/core"
)

// blockTags are the elements that make a block, by kind. Containers (div,
// section, article) don't: AsciiDoc's and reST's wrappers flatten, and a
// block inside another (a paragraph in a list item) belongs to the outer one.
var blockTags = map[string]string{
	"p": "paragraph", "h1": "heading", "h2": "heading", "h3": "heading",
	"h4": "heading", "h5": "heading", "h6": "heading", "pre": "code",
	"ul": "list", "ol": "list", "dl": "list", "table": "table",
	"blockquote": "quote", "hr": "rule", "img": "image", "figure": "figure",
	"details": "details", "video": "media", "audio": "media",
	"iframe": "media", "math": "math",
}

// proseKinds are the kinds whose text is prose a writer may revise.
var proseKinds = map[string]bool{
	"paragraph": true, "heading": true, "list": true, "table": true,
	"quote": true, "figure": true, "details": true, "text": true,
}

// found is a block as the converter made it, before it's placed.
type found struct {
	kind, tag, class string
	level            int
	html             bytes.Buffer
	text             strings.Builder
	// alt is the alternative text of the images in it, and src the first
	// one's source: what the source shows of an image.
	alt   strings.Builder
	src   string
	depth int
	// owner is the container the block is in, by index; -1 for none.
	owner int
	// line is the line the reader says the block starts on, 1-based, or 0.
	line int
}

// container is an element that holds blocks and is one thing in the source:
// an admonition, a callout, a tab set, a titled listing.
type container struct {
	class string
	tag   string
	depth int
	html  bytes.Buffer
	// semantic containers are blocks even around one block (a note's box);
	// a wrapper only when it holds several (an AsciiDoc title and listing).
	semantic bool
}

// semanticClasses name containers that are one block even around one: the
// box, the tab, the column is what's shown.
var semanticClasses = map[string]bool{
	"admonition": true, "note": true, "warning": true, "tip": true, "hint": true,
	"important": true, "caution": true, "attention": true, "danger": true,
	"error": true, "seealso": true, "topic": true, "sidebar": true, "figure": true,
	"tab-set": true, "tab-item": true, "dropdown": true, "card": true, "margin": true,
	"epigraph": true, "pull-quote": true, "columns": true, "column": true,
	"aside": true, "panel-tabset": true, "markdown-alert": true,
	"exampleblock": true, "sidebarblock": true, "openblock": true,
}

// wrapperClasses are AsciiDoc's wrappers around every block: a container
// only when a title or another block shares it.
var wrapperClasses = map[string]bool{
	"paragraph": true, "listingblock": true, "literalblock": true,
	"imageblock": true, "videoblock": true, "quoteblock": true,
	"verseblock": true, "ulist": true, "olist": true, "dlist": true,
	"colist": true, "qlist": true, "hdlist": true, "stemblock": true,
}

// containerOf says whether an element opens a container, and which kind.
func containerOf(name, class string) (bool, bool) {
	if name != "div" && name != "aside" && name != "section" && name != "details" {
		return false, false
	}
	wrapper := false
	for _, c := range strings.Fields(class) {
		switch {
		case semanticClasses[c], strings.HasPrefix(c, "callout"),
			strings.HasPrefix(c, "admonition"), strings.HasPrefix(c, "column"):
			return true, true
		case wrapperClasses[c]:
			wrapper = true
		}
	}
	return wrapper, false
}

// Blocks lists a document's blocks: each one's kind, the 1-based lines of
// the source it came from, whether it's prose, and the HTML its converter
// made of it. raw is that HTML; lines are the source's. Every non-blank
// line belongs to exactly one block: source the converter showed nothing
// for (front matter, comments, directives) is a "raw" block.
func Blocks(raw []byte, lines []string, ext string) []core.Block {
	if raw == nil {
		return paragraphs(lines)
	}
	blocks, containers := scan(raw, false)
	out := place(blocks, containers, lines)
	if ext == ".tex" {
		out = texPreamble(out, lines)
	}
	return out
}

// Inside lists the blocks written inside one: raw is the block's own HTML
// without its outer element, and lines the lines it was placed on. A list's
// items are blocks here, which at the top they are not, so what is nested
// in one (a code block in a list item) can be told from the item.
func Inside(raw []byte, lines []string) []core.Block {
	blocks, containers := scan(raw, true)
	return place(blocks, containers, lines)
}

// texPreamble makes a LaTeX document's preamble its front matter. Blocks
// are placed on runs of lines, so the first one read (a title from the
// preamble, or the text after `\begin{document}`) takes the setup lines
// above it with it, and the last takes `\end{document}`. This gives the
// preamble's lines back: a title keeps its own, what's before it is front
// matter, and what's left around it is raw.
func texPreamble(out []core.Block, lines []string) []core.Block {
	begins, ends := 0, 0
	for i, l := range lines {
		l = uncommented(l)
		if begins == 0 && strings.Contains(l, `\begin{document}`) {
			begins = i + 1
		}
		if strings.Contains(l, `\end{document}`) {
			ends = i + 1
		}
	}
	if begins == 0 {
		return out
	}

	covered := make([]bool, begins+1) // by line, within the preamble
	var body []core.Block
	for _, blk := range out {
		switch {
		case blk.Start > begins:
		case blk.Kind == "heading":
			// The title: from the line that names it.
			for n := blk.Start; n <= min(blk.End, begins); n++ {
				if strings.Contains(lines[n-1], `\title`) {
					blk.Start = n
					break
				}
			}
			blk.End = min(blk.End, begins-1)
			for n := blk.Start; n <= blk.End; n++ {
				covered[n] = true
			}
		case blk.End > begins:
			blk.Start = begins + 1
		default:
			continue // setup lines: front matter, below
		}
		if blk.End >= blk.Start {
			body = append(body, blk)
		}
	}

	var front []core.Block
	for n := 1; n <= begins; n++ {
		if covered[n] || strings.TrimSpace(lines[n-1]) == "" {
			continue
		}
		start := n
		for n+1 <= begins && !covered[n+1] {
			n++
		}
		end := n
		for end > start && strings.TrimSpace(lines[end-1]) == "" {
			end--
		}
		kind := "raw"
		if len(front) == 0 {
			kind = "frontmatter"
		}
		front = append(front, core.Block{Kind: kind, Start: start, End: end})
	}

	result := make([]core.Block, 0, len(front)+len(body)+1)
	result = append(result, front...)
	result = append(result, body...)
	sort.SliceStable(result, func(i, j int) bool { return result[i].Start < result[j].Start })

	// `\end{document}` is nobody's prose.
	if n := len(result); n > 0 && ends > 0 && result[n-1].Kind != "raw" && result[n-1].End == ends && result[n-1].Start < ends {
		result[n-1].End = ends - 1
		for result[n-1].End > result[n-1].Start && strings.TrimSpace(lines[result[n-1].End-1]) == "" {
			result[n-1].End--
		}
		result = append(result, core.Block{Kind: "raw", Start: ends, End: ends})
	}
	return result
}

// paragraphs are the blocks of text with no markup: runs of non-blank lines.
func paragraphs(lines []string) []core.Block {
	var out []core.Block
	start := -1
	for i := 0; i <= len(lines); i++ {
		if i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, core.Block{Kind: "paragraph", Start: start + 1, End: i, Prose: true})
			start = -1
		}
	}
	return out
}

// reLoneImage is a paragraph holding one image and nothing else.
// reLoneMath is a paragraph holding displayed math and nothing else.
var reLoneMath = regexp.MustCompile(`^<p[^>]*>\s*<code class="math display">[^<]*</code>\s*</p>$`)

var reLoneImage = regexp.MustCompile(`^<p[^>]*>\s*<img [^>]*>\s*</p>$`)

// breakTags separate the text on either side of them: "A" in one cell and
// "B" in the next are two words.
var breakTags = map[string]bool{
	"th": true, "td": true, "tr": true, "li": true, "p": true, "br": true,
	"div": true, "dt": true, "dd": true, "caption": true, "figcaption": true,
}

// voidTags never close.
var voidTags = map[string]bool{"br": true, "wbr": true, "img": true, "hr": true, "input": true}

// scan reads the converter's HTML into blocks, in order. Text outside any
// block (some converters write paragraphs bare) is a "text" block that ends
// where a block starts or its container closes.
func scan(raw []byte, items bool) ([]*found, []*container) {
	kindOf := func(name string) string {
		if items && name == "li" {
			return "item"
		}
		return blockTags[name]
	}
	var out []*found
	var cur *found
	var classes []string // the class of each open container, innermost last
	var containers []*container
	var open *container // the outermost container we're in
	skip := 0
	// said is the line the reader gave the element being opened, or one
	// around it, for the block it holds.
	said := 0

	z := xhtml.NewTokenizer(bytes.NewReader(raw))
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			break
		}
		rawTok := append([]byte(nil), z.Raw()...)
		tok := z.Token()
		name := tok.Data
		opening := tt == xhtml.StartTagToken || tt == xhtml.SelfClosingTagToken

		// The open container takes every token until its element closes.
		if open != nil {
			open.html.Write(rawTok)
			if name == open.tag && tt == xhtml.StartTagToken {
				open.depth++
			} else if name == open.tag && tt == xhtml.EndTagToken {
				open.depth--
				if open.depth == 0 {
					open = nil
				}
			}
		}
		owner := len(containers) - 1
		if open == nil {
			owner = -1
		}

		if (name == "script" || name == "style") && tt != xhtml.TextToken {
			if tt == xhtml.StartTagToken {
				skip++
			} else if tt == xhtml.EndTagToken && skip > 0 {
				skip--
			}
			continue
		}
		if skip > 0 {
			continue
		}

		if cur != nil && cur.kind != "text" {
			cur.html.Write(rawTok)
			if tt != xhtml.TextToken && breakTags[name] {
				cur.text.WriteByte(' ')
			}
			switch {
			case tt == xhtml.TextToken:
				cur.text.WriteString(tok.Data)
			case opening && name == "img":
				cur.alt.WriteString(" " + attr(tok, "alt"))
				if cur.src == "" {
					cur.src = attr(tok, "src")
				}
			case tt == xhtml.StartTagToken && name == cur.tag:
				cur.depth++
			case tt == xhtml.EndTagToken && name == cur.tag:
				cur.depth--
				if cur.depth == 0 {
					cur = nil
				}
			}
			continue
		}
		if cur != nil { // loose text: inline markup continues it
			switch {
			case tt == xhtml.TextToken:
				cur.html.Write(rawTok)
				cur.text.WriteString(tok.Data)
				continue
			case opening && kindOf(name) == "":
				cur.html.Write(rawTok)
				if tt == xhtml.StartTagToken && !voidTags[name] {
					cur.depth++
				}
				continue
			case tt == xhtml.EndTagToken && cur.depth > 0:
				cur.html.Write(rawTok)
				cur.depth--
				continue
			}
			cur = nil // a block, or the container's end: handled below
		}

		switch tt {
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			if n, err := strconv.Atoi(attr(tok, "data-vale-line")); err == nil && n > 0 {
				said = n
			}
			kind := kindOf(name)
			// MDX's own syntax at the top of a document (an import, an
			// export, a component, an expression) is written as a bare
			// `code` element: code, not a line of prose.
			if kind == "" && name == "code" && cur == nil && strings.Contains(attr(tok, "class"), "mdxNode") {
				kind = "code"
			}
			if kind == "" {
				if tt == xhtml.StartTagToken && !voidTags[name] {
					class := attr(tok, "class")
					classes = append(classes, class)
					if ok, semantic := containerOf(name, class); ok && open == nil {
						open = &container{class: class, tag: name, depth: 1, semantic: semantic}
						open.html.Write(rawTok)
						containers = append(containers, open)
					}
				}
				continue
			}
			class := attr(tok, "class")
			if class == "" && len(classes) > 0 {
				class = classes[len(classes)-1]
			}
			b := &found{kind: kind, tag: name, class: class, level: tagLevel(name), owner: owner, line: said}
			said = 0
			b.html.Write(rawTok)
			if name == "img" {
				b.src = attr(tok, "src")
				b.alt.WriteString(attr(tok, "alt"))
			}
			out = append(out, b)
			if tt == xhtml.StartTagToken && !voidTags[name] {
				b.depth = 1
				cur = b
			}
		case xhtml.EndTagToken:
			if len(classes) > 0 {
				classes = classes[:len(classes)-1]
			}
		case xhtml.ErrorToken, xhtml.CommentToken, xhtml.DoctypeToken:
			// Not content.
		case xhtml.TextToken:
			if strings.TrimSpace(tok.Data) == "" {
				continue
			}
			b := &found{kind: "text", owner: owner}
			b.html.Write(rawTok)
			b.text.WriteString(tok.Data)
			out = append(out, b)
			cur = b
		}
	}
	return out, containers
}

// How far ahead a block's first word may be, and each next word after the
// one before, in bytes. A block the converter generated (footnotes, a table
// of contents) must not pull the cursor past the blocks after it.
const (
	firstWindow = 8000
	nextWindow  = 600
)

// place finds each block's lines in the source, then gives every other
// non-blank line to a raw block.
func place(blocks []*found, containers []*container, lines []string) []core.Block {
	src := strings.Join(lines, "")
	loc := newLocator(src)
	n := len(loc.starts)
	if strings.HasSuffix(src, "\n") {
		n-- // the empty line after the last newline isn't a line
	}
	blank := func(i int) bool {
		end := len(src)
		if i+1 < len(loc.starts) {
			end = loc.starts[i+1]
		}
		return strings.TrimSpace(src[loc.starts[i]:end]) == ""
	}

	spans := make([]span, 0, len(blocks))
	cursor := 0
	// lowest is the last line a reader gave: none is looked for above it.
	lowest := 0
	for nth, b := range blocks {
		s := span{b: b, start: -1, end: -1}
		// The text, then the images' alternative text. An image's source
		// only says where a block starts when nothing else does: a
		// reference-style image's URL is in its definition, further down.
		words := strings.Fields(b.text.String())
		// The alternative text is written among the words, not after them:
		// it ends a block only when the block has no words of its own.
		shown := len(words)
		words = append(words, strings.Fields(b.alt.String())...)
		if shown == 0 {
			shown = len(words)
		}
		at, pos := -1, -1
		switch {
		case b.kind == "rule":
			for i := loc.lineOf(cursor); i < n; i++ {
				if !blank(i) && loc.starts[i] >= cursor {
					at, pos = loc.starts[i], loc.starts[i]+1
					break
				}
			}
		default:
			var used int
			// The reader's line is where to look from, and the next block's
			// is where this one's text has ended.
			from, limit := cursor, len(src)
			lined := b.line > 0 && b.line <= n && loc.starts[b.line-1] >= lowest
			if lined {
				from = loc.starts[b.line-1]
				lowest = from
				for _, next := range blocks[nth+1:] {
					if next.line > b.line && next.line <= n {
						limit = loc.starts[next.line-1]
						break
					}
				}
			}
			at, pos, used = findAnchor(src[:limit], words[:shown], from)
			switch {
			case at >= 0:
				pos = findTail(src[:limit], words[used:shown], at, pos)
			case lined && from < limit && !blank(b.line-1):
				// Its text is not written as it is shown: the line the
				// reader gave is where it is.
				at, pos = from, from+len(strings.TrimRight(lineText(src, loc, b.line-1), "\r\n"))
			case b.src != "":
				if j := indexWord(src, b.src, cursor, firstWindow); j >= 0 {
					at, pos = j, j+len(b.src)
				}
			}
		}
		if at >= 0 {
			cursor = pos
			s.start, s.end = loc.lineOf(at), loc.lineOf(pos-1)
		}
		spans = append(spans, s)
	}

	// Blocks on lines an earlier one holds belong to it.
	var placed []span
	for _, s := range spans {
		if s.start < 0 {
			placed = append(placed, s)
			continue
		}
		prev := lastPlaced(placed)
		if prev != nil && s.start <= prev.end {
			if s.end <= prev.end {
				prev.b.html.Write(s.b.html.Bytes())
				continue
			}
			s.start = prev.end + 1
		}
		placed = append(placed, s)
	}

	// Grow each block over the non-blank lines beside it: fences,
	// delimiters, attribute lines, underlines.
	for i := range placed {
		s := &placed[i]
		if s.start < 0 {
			continue
		}
		floor := -1
		if p := lastPlaced(placed[:i]); p != nil {
			floor = p.end
		}
		ceil := n
		for _, nx := range placed[i+1:] {
			if nx.start >= 0 {
				ceil = nx.start
				// What opens code is the code's, though it is written right
				// under this block: a fence, `[source,sh]`, a directive.
				for nx.b.kind == "code" && ceil-1 > s.end && delimiter(strings.TrimSpace(lineText(src, loc, ceil-1))) {
					ceil--
				}
				break
			}
		}
		// A comment on a line of its own is nobody's.
		for s.start-1 > floor && !blank(s.start-1) && !isComment(lineText(src, loc, s.start-1)) {
			s.start--
		}
		for s.end+1 < ceil && !blank(s.end+1) && !isComment(lineText(src, loc, s.end+1)) {
			s.end++
		}
	}

	// A block the converter made but the source doesn't show takes the
	// lines between its neighbours, if any are left; else it's dropped.
	covered := make([]bool, n)
	for _, s := range placed {
		for i := s.start; s.start >= 0 && i <= s.end && i < n; i++ {
			covered[i] = true
		}
	}
	for i := range placed {
		s := &placed[i]
		if s.start >= 0 {
			continue
		}
		from := 0
		if p := lastPlaced(placed[:i]); p != nil {
			from = p.end + 1
		}
		for from < n && (covered[from] || blank(from)) {
			from++
		}
		to := from
		for to < n && !covered[to] && !blank(to) {
			to++
		}
		if to > from {
			s.start, s.end = from, to-1
			for j := from; j < to; j++ {
				covered[j] = true
			}
		}
	}

	var out []core.Block
	var owners []int
	add := func(kind string, start, end int, b *found) {
		blk := core.Block{Kind: kind, Start: start + 1, End: end + 1}
		owner := -1
		if b != nil {
			owner = b.owner
			blk.Level, blk.Class, blk.HTML = b.level, b.class, b.html.String()
			// A paragraph that is one image is the image: Markdown, Org
			// and Typst write an image set on its own line that way.
			if kind == "paragraph" && reLoneImage.MatchString(blk.HTML) {
				kind, blk.Kind = "image", "image"
			}
			// A displayed equation standing as its own paragraph is a
			// block of math; one a sentence runs through stays in it.
			if kind == "paragraph" && reLoneMath.MatchString(blk.HTML) {
				kind, blk.Kind = "math", "math"
			}
			blk.Prose = proseKinds[kind]
			if kind == "frontmatter" {
				blk.HTML = ""
			}
		}
		out = append(out, blk)
		owners = append(owners, owner)
	}
	next := 0 // the first line not yet reported
	flushRaw := func(upto int) {
		for next < upto {
			if blank(next) || covered[next] {
				next++
				continue
			}
			start := next
			for next < upto && !blank(next) && !covered[next] {
				next++
			}
			kind := "raw"
			if start == 0 && isFrontMatterFence(src[loc.starts[0]:min(len(src), loc.starts[0]+4)]) {
				kind = "frontmatter"
				next = start + 1
				for next < upto && !covered[next] && !(next > start && isFrontMatterFence(lineText(src, loc, next))) {
					next++
				}
				if next < upto && !covered[next] {
					next++
				}
			}
			add(kind, start, next-1, nil)
		}
	}
	sorted := make([]span, 0, len(placed))
	for _, s := range placed {
		if s.start >= 0 {
			sorted = append(sorted, s)
		}
	}
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j].start < sorted[j-1].start; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	for _, s := range sorted {
		flushRaw(s.start)
		kind := s.b.kind
		if s.start == 0 && isFrontMatterFence(lineText(src, loc, 0)) {
			// Front matter a converter showed (MyST renders it as code).
			kind = "frontmatter"
		}
		add(kind, s.start, s.end, s.b)
		next = s.end + 1
	}
	flushRaw(n)
	return group(out, owners, containers, func(line int) string {
		return strings.TrimSpace(lineText(src, loc, line-1))
	})
}

// group folds each container's blocks into one, with the delimiters right
// before and after them (a fence, `:::`, an attribute line) that the
// converter showed nothing for. The blocks it holds are its children.
func group(out []core.Block, owners []int, containers []*container, line func(int) string) []core.Block {
	var result []core.Block
	for i := 0; i < len(out); i++ {
		c := owners[i]
		if c < 0 {
			result = append(result, out[i])
			continue
		}
		// The container's last block; raw source between its blocks is its.
		last := i
		for j := i + 1; j < len(out); j++ {
			if owners[j] == c {
				last = j
			} else if owners[j] >= 0 || out[j].Kind != "raw" {
				break
			}
		}
		members := 0
		for j := i; j <= last; j++ {
			if owners[j] == c {
				members++
			}
		}
		if members < 2 && !containers[c].semantic {
			result = append(result, out[i:last+1]...)
			i = last
			continue
		}
		children := append([]core.Block(nil), out[i:last+1]...)
		block := core.Block{
			Kind:     "container",
			Start:    out[i].Start,
			End:      out[last].End,
			Class:    containers[c].class,
			HTML:     containers[c].html.String(),
			Children: children,
		}
		for _, ch := range children {
			block.Prose = block.Prose || ch.Prose
		}
		if n := len(result); n > 0 && result[n-1].Kind == "raw" && delimiter(line(result[n-1].Start)) {
			block.Start = result[n-1].Start
			result = result[:n-1]
		}
		if last+1 < len(out) && owners[last+1] < 0 && out[last+1].Kind == "raw" &&
			out[last+1].Start == out[last+1].End && closing(line(out[last+1].Start)) {
			last++
			block.End = out[last].End
		}
		result = append(result, block)
		i = last
	}
	return result
}

// isComment is whether a line holds an HTML comment and nothing else.
func isComment(line string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "<!--") && strings.HasSuffix(line, "-->")
}

// closing is whether a line only closes a block: a bare fence (```, :::,
// ----), nothing after it. An opener can carry text; a closer can't.
func closing(line string) bool {
	if len(line) < 2 {
		return false
	}
	for _, r := range line {
		if r != rune(line[0]) {
			return false
		}
	}
	return strings.ContainsRune("`~:.-=*_", rune(line[0]))
}

// delimiter is whether a line opens a container in some format.
func delimiter(line string) bool {
	for _, p := range []string{"```", "~~~", ":::", "....", "----", "====", "****", "____", "--", ".. ", "[", "{%"} {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

// span is a block's lines in the source, 0-based; -1 when not placed.
type span struct {
	b          *found
	start, end int
}

// lastPlaced is the last of xs that was placed.
func lastPlaced(xs []span) *span {
	for i := len(xs) - 1; i >= 0; i-- {
		if xs[i].start >= 0 {
			return &xs[i]
		}
	}
	return nil
}

func lineText(src string, loc *locator, i int) string {
	end := len(src)
	if i+1 < len(loc.starts) {
		end = loc.starts[i+1]
	}
	return src[loc.starts[i]:end]
}

func isFrontMatterFence(s string) bool {
	t := strings.TrimRight(s, "\r\n")
	return t == "---" || t == "+++"
}

// findAnchor is where words begins in src at or after from: the first
// occurrence of one of its first words that the next few follow closely, as
// they do across markup and line breaks. It returns that offset and the end
// of the anchor, and how many words it used, or -1s.
func findAnchor(src string, words []string, from int) (int, int, int) {
	const k, gap = 3, 80
	for skip := 0; skip < len(words) && skip < 6; skip++ {
		rest := words[skip:]
		need := min(k, len(rest)-1)
		for at := from; ; {
			j := indexWord(src, rest[0], at, firstWindow-(at-from))
			if j < 0 {
				break
			}
			pos, ok := j+len(rest[0]), true
			for _, w := range rest[1 : need+1] {
				x := indexWord(src, w, pos, gap)
				if x < 0 {
					// Markup may stand between a word and its punctuation:
					// `**result**:`.
					w = strings.TrimFunc(w, unicode.IsPunct)
					x = indexWord(src, w, pos, gap)
				}
				if x < 0 {
					ok = false
					break
				}
				pos = x + len(w)
			}
			if ok {
				return j, pos, skip + need + 1
			}
			at = j + 1
		}
	}
	return -1, -1, 0
}

// findTail is where a block's words end, from its anchor: each word in
// turn, a little way after the one before. A word far ahead counts only if
// the next follows it closely; alone, it's likely the same word in a later
// block.
func findTail(src string, words []string, at, pos int) int {
	const near, gap = 120, 80
	end := pos
	for i, w := range words {
		j := indexWord(src, w, pos, nextWindow)
		if j < 0 || j < at {
			continue
		}
		if j-pos > near {
			if i+1 >= len(words) || indexWord(src, words[i+1], j+len(w), gap) < 0 {
				continue
			}
		}
		pos = j + len(w)
		end = pos
	}
	return end
}

// indexWord is w's first offset in src at or after from and within limit
// bytes of it, where w isn't part of a longer word.
func indexWord(src, w string, from, limit int) int {
	if w == "" || from > len(src) {
		return -1
	}
	end := min(len(src), from+limit+len(w))
	for at := from; at < end; {
		i := strings.Index(src[at:end], w)
		if i < 0 {
			return -1
		}
		j := at + i
		if boundary(src, j, w) {
			return j
		}
		at = j + 1
	}
	return -1
}

func boundary(src string, at int, w string) bool {
	first, _ := utf8.DecodeRuneInString(w)
	last, _ := utf8.DecodeLastRuneInString(w)
	if isWordRune(first) && at > 0 {
		prev, _ := utf8.DecodeLastRuneInString(src[:at])
		if isWordRune(prev) {
			return false
		}
	}
	if end := at + len(w); isWordRune(last) && end < len(src) {
		next, _ := utf8.DecodeRuneInString(src[end:])
		if isWordRune(next) {
			return false
		}
	}
	return true
}

// isWordRune is whether r continues a word. `_` doesn't: it's emphasis
// markup in most of these formats (`_XXX_`).
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}
