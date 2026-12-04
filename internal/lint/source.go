package lint

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	gast "github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/renderer"
	grh "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
)

// srcAttr is the lines of the source a block element was written on, as
// `first-last`, 1-based. `raw & doc(...)` reads a block as the page writes
// it, and the Markdown parser knows each block's lines exactly.
const srcAttr = "data-vale-src"

// fencedClass is the class of a code block written between fences:
// `pre.fenced` in a selector, as indented code is `pre:not(.fenced)`.
// frontMatterClass is the class of the block front matter is read as.
const (
	fencedClass      = "fenced"
	frontMatterClass = "frontmatter"
)

// atAttr is where an emphasis was written, as `begin-end` in bytes of the
// file, its markers included: `raw & emphasis` reads each one as written.
const atAttr = "data-vale-at"

// lineAttr is the line of the source a block element starts on, 1-based,
// where the converter says: AsciiDoc's and reStructuredText's do. The
// walker finds a block's text from where the last block's ended, and text
// the converter made up, a table of contents or an admonition's title, is
// found far ahead or not at all: without the line, every block after it
// was behind the search and lost its place.
const lineAttr = "data-vale-line"

// posAttr is where in the source a block element starts, in bytes: what a
// converter that reads the file as it is can say, and a line cannot when
// two blocks are written on one.
const posAttr = "data-vale-pos"

// markedAttr says, on a document, that its blocks were given their lines.
const markedAttr = "data-vale-marked"

var (
	reSetextLine = regexp.MustCompile(`^[ \t>]*(=+|-+)[ \t]*$`)
	reFenceMark  = regexp.MustCompile("^[ \\t>]*([-*+] +|[0-9]+[.)] +)*(`{3,}|~{3,})")
)

// markSourceLines records on each block of a parsed Markdown document the
// lines it was written on. src is what was parsed and written is the file:
// ignore patterns and front matter are rewritten before parsing, which
// adds lines, so a parsed line is mapped back to the line written.
func markSourceLines(doc gast.Node, src []byte, written string) {
	doc.SetAttributeString(markedAttr, true)
	m := srcMarker{src: src, starts: []int{0}}
	if string(src) != written {
		m.to = lineMap(strings.Split(string(src), "\n"), strings.Split(written, "\n"))
	}
	for i, b := range src {
		if b == '\n' {
			m.starts = append(m.starts, i+1)
		}
	}
	m.block(doc)
	m.emphasis(doc, written)
}

// emphasis records on each emphasis where it was written. The parser keeps
// where text is and not where markers are, so an emphasis is placed by
// what it holds: one whose ends can't be told that way is left unplaced.
func (m *srcMarker) emphasis(doc gast.Node, written string) {
	var starts []int // where each line written begins, when lines moved
	place := func(at int) int {
		if m.to == nil {
			return at
		}
		if starts == nil {
			starts = []int{0}
			for i := 0; i < len(written); i++ {
				if written[i] == '\n' {
					starts = append(starts, i+1)
				}
			}
		}
		line := m.lineOf(at)
		if line >= len(m.to) || m.to[line] == 0 || m.to[line] > len(starts) {
			return -1
		}
		return starts[m.to[line]-1] + at - m.starts[line-1]
	}
	_ = gast.Walk(doc, func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		em, ok := n.(*gast.Emphasis)
		if !entering || !ok {
			return gast.WalkContinue, nil
		}
		a, b := m.begins(n), m.ends(n)
		if a < 0 || b-a < 2*em.Level || !markers(m.src[a:a+em.Level]) || !markers(m.src[b-em.Level:b]) {
			return gast.WalkContinue, nil
		}
		if wa, wb := place(a), place(b); wa >= 0 && wb-wa == b-a && wb <= len(written) && written[wa:wb] == string(m.src[a:b]) {
			n.SetAttributeString(atAttr, []byte(strconv.Itoa(wa)+"-"+strconv.Itoa(wb)))
		}
		return gast.WalkContinue, nil
	})
}

// markers reports whether s is a run of one emphasis marker.
func markers(s []byte) bool {
	return (s[0] == '*' || s[0] == '_') && bytes.Count(s, s[:1]) == len(s)
}

// begins is where an inline node's first character was written, or -1.
func (m *srcMarker) begins(n gast.Node) int {
	first := -1
	if c := n.FirstChild(); c != nil {
		first = m.begins(c)
	}
	switch t := n.(type) {
	case *gast.Text:
		return t.Segment.Start
	case *gast.RawHTML:
		if t.Segments.Len() > 0 {
			return t.Segments.At(0).Start
		}
	case *gast.Emphasis:
		if first >= t.Level {
			return first - t.Level
		}
	case *gast.CodeSpan:
		// Back over the space that pads it, to its backticks.
		k := first
		for k > 0 && (m.src[k-1] == ' ' || m.src[k-1] == '\n') {
			k--
		}
		if k > 0 && m.src[k-1] == '`' {
			for k > 0 && m.src[k-1] == '`' {
				k--
			}
			return k
		}
	case *gast.Link:
		if first >= 1 && m.src[first-1] == '[' {
			return first - 1
		}
	case *gast.Image:
		if first >= 2 && m.src[first-2] == '!' && m.src[first-1] == '[' {
			return first - 2
		}
	}
	return -1
}

// ends is where an inline node's last character was written, or -1.
func (m *srcMarker) ends(n gast.Node) int {
	last := -1
	if c := n.LastChild(); c != nil {
		last = m.ends(c)
	}
	size := len(m.src)
	switch t := n.(type) {
	case *gast.Text:
		return t.Segment.Stop
	case *gast.RawHTML:
		if t.Segments.Len() > 0 {
			return t.Segments.At(t.Segments.Len() - 1).Stop
		}
	case *gast.Emphasis:
		if last >= 0 && last+t.Level <= size {
			return last + t.Level
		}
	case *gast.CodeSpan:
		k := last
		for k >= 0 && k < size && (m.src[k] == ' ' || m.src[k] == '\n') {
			k++
		}
		if k >= 0 && k < size && m.src[k] == '`' {
			for k < size && m.src[k] == '`' {
				k++
			}
			return k
		}
	case *east.FootnoteLink:
		// `[^label]`, after what comes before it.
		if prev := n.PreviousSibling(); prev != nil {
			if k := m.ends(prev); k >= 0 && k+1 < size && m.src[k] == '[' && m.src[k+1] == '^' {
				if shut := bytes.IndexByte(m.src[k:min(size, k+1024)], ']'); shut > 0 {
					return k + shut + 1
				}
			}
		}
	case *gast.Link, *gast.Image:
		// After its text: where it goes, a label, or nothing.
		if last < 0 || last >= size || m.src[last] != ']' {
			return -1
		}
		k := last + 1
		switch {
		case k < size && m.src[k] == '(':
			rest := string(m.src[k+1 : min(size, k+1+4096)])
			if to := linkTo(rest); to < len(rest) && rest[to] == ')' {
				return k + to + 2
			}
			return -1
		case k < size && m.src[k] == '[':
			if shut := bytes.IndexByte(m.src[k:min(size, k+1024)], ']'); shut > 0 {
				return k + shut + 1
			}
			return -1
		}
		return k
	}
	return -1
}

type srcMarker struct {
	src    []byte
	starts []int // the offset each line begins at
	last   int   // the last line any block has been placed on, 1-based
	to     []int // for each parsed line, the line written; nil when the same
}

// lineMap pairs the lines parsed with the lines written, in order. A line
// only the parsed text has (the fence a pattern wrapped a match in) maps to
// nothing; a line that was changed in place maps to its original.
func lineMap(parsed, written []string) []int {
	// How many of the next few lines pair up, with parsed running from i
	// and written from j: what tells a line added from one changed.
	const ahead = 6
	agree := func(i, j int) int {
		n := 0
		for k := 0; k < ahead && i+k < len(parsed) && j+k < len(written); k++ {
			// An empty line pairs with any other, and says nothing: a
			// heading written right under front matter had the lines
			// after it placed two lines down.
			if parsed[i+k] == written[j+k] && strings.TrimSpace(parsed[i+k]) != "" {
				n++
			}
		}
		return n
	}

	to := make([]int, len(parsed)+1)
	j := 0
	for i := 0; i < len(parsed) && j < len(written); i++ {
		if parsed[i] != written[j] {
			// Added before this line of the file, if what follows pairs up
			// better that way than as this line rewritten; or if more lines
			// are left than the file has.
			added, changed := agree(i+1, j), agree(i+1, j+1)
			if added > changed || (added == changed && len(parsed)-i > len(written)-j) {
				continue
			}
		}
		to[i+1] = j + 1
		j++
	}
	return to
}

// written returns the lines of the file a parsed range was written on, or
// zeros when part of it is not in the file.
func (m *srcMarker) written(first, last int) (int, int) {
	if m.to == nil {
		return first, last
	}
	if first >= len(m.to) || last >= len(m.to) || m.to[first] == 0 || m.to[last] == 0 {
		return 0, 0
	}
	return m.to[first], m.to[last]
}

// lineOf returns the 1-based line holding offset.
func (m *srcMarker) lineOf(offset int) int {
	lo, hi := 0, len(m.starts)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if m.starts[mid] <= offset {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo + 1
}

// line returns line n's text, or nil past the end.
func (m *srcMarker) line(n int) []byte {
	if n < 1 || n > len(m.starts) {
		return nil
	}
	end := len(m.src)
	if n < len(m.starts) {
		end = m.starts[n]
	}
	return bytes.TrimRight(m.src[m.starts[n-1]:end], "\r\n")
}

// block places n and everything in it, returning its first and last line,
// or 0 when it has none of its own.
func (m *srcMarker) block(n gast.Node) (int, int) {
	first, last := 0, 0
	grow := func(a, b int) {
		if a == 0 {
			return
		}
		if first == 0 || a < first {
			first = a
		}
		if b > last {
			last = b
		}
	}

	if n.Type() == gast.TypeBlock {
		if lines := n.Lines(); lines != nil && lines.Len() > 0 {
			a := m.lineOf(lines.At(0).Start)
			b := m.lineOf(max(lines.At(lines.Len()-1).Stop-1, lines.At(0).Start))
			grow(a, b)
		}
	}

	switch t := n.(type) {
	case *gast.Heading:
		if first == 0 {
			// A heading with nothing after its `#`s holds no text, so
			// nothing says where it is: the next line written after what
			// came before it that is such a heading, of its level.
			for l := m.last + 1; l <= len(m.starts); l++ {
				if marks := reEmptyHeading.FindSubmatch(m.line(l)); marks != nil && len(marks[1]) == t.Level {
					grow(l, l)
					break
				}
			}
		}
		// A setext heading's underline is part of it.
		if first > 0 && reSetextLine.Match(m.line(last+1)) &&
			!bytes.HasPrefix(bytes.TrimLeft(m.line(first), " \t>"), []byte("#")) {
			last++
		}
	case *gast.FencedCodeBlock:
		// The fences are part of it: the lines hold only what is between.
		switch {
		case t.Info != nil:
			grow(m.lineOf(t.Info.Segment.Start), m.lineOf(t.Info.Segment.Start))
		case first > 0:
			first--
		default:
			// Empty, with no language: the next fence after what came last.
			for l := m.last + 1; l <= len(m.starts); l++ {
				if reFenceMark.Match(m.line(l)) {
					grow(l, l)
					break
				}
			}
		}
		if first > 0 && reFenceMark.Match(m.line(last+1)) {
			last++
		}
	case *gast.HTMLBlock:
		// The line that closes it is kept apart from its lines.
		if t.HasClosure() {
			l := m.lineOf(t.ClosureLine.Start)
			grow(l, l)
		}
	case *gast.ThematicBreak:
		// A rule holds no text, so nothing says where it is: the next line
		// written after what came before it.
		for l := m.last + 1; l <= len(m.starts); l++ {
			if len(bytes.TrimSpace(m.line(l))) > 0 {
				grow(l, l)
				break
			}
		}
	}
	if last > m.last {
		m.last = last
	}

	if n.Type() != gast.TypeInline {
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if c.Type() == gast.TypeInline {
				break
			}
			grow(m.block(c))
		}
	}
	if last > m.last {
		m.last = last
	}
	// An item whose marker has a line to itself starts there, not at the
	// text under it.
	if _, item := n.(*gast.ListItem); item && first > 1 && reBareMarker.Match(m.line(first-1)) {
		first--
	}

	if first > 0 && carriesSource(n) {
		if a, b := m.written(first, last); a > 0 {
			n.SetAttributeString(srcAttr, []byte(strconv.Itoa(a)+"-"+strconv.Itoa(b)))
		}
	}
	return first, last
}

// reEmptyHeading is a heading with no text: its `#`s, and at most the `#`s
// that close it.
var reEmptyHeading = regexp.MustCompile(`^[ \t>]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*(#{1,6})(?:[ \t]+#*)?[ \t]*$`)

// reBareMarker is a list marker with nothing after it on its line.
var reBareMarker = regexp.MustCompile(`^[ \t>]*(?:[-*+]|\d{1,9}[.)])[ \t]*$`)

// carriesSource reports whether n is written out as an element that can
// carry its lines.
func carriesSource(n gast.Node) bool {
	switch n.Kind() {
	case gast.KindParagraph, gast.KindHeading, gast.KindBlockquote, gast.KindList,
		gast.KindListItem, gast.KindThematicBreak, gast.KindFencedCodeBlock,
		gast.KindCodeBlock, east.KindTable:
		return true
	}
	return false
}

// sourceLines lets a code block carry its lines, which the renderer writes
// for every other block and not for this one.
type sourceLines struct{}

func (sourceLines) Extend(m goldmark.Markdown) {
	m.Renderer().AddOptions(renderer.WithNodeRenderers(
		util.Prioritized(newCodeLines(), 1),
	))
}

// codeLines renders a code block as the renderer does, with the block's
// lines on its `pre`.
type codeLines struct {
	inner map[gast.NodeKind]renderer.NodeRendererFunc
}

func newCodeLines() *codeLines {
	c := &codeLines{inner: map[gast.NodeKind]renderer.NodeRendererFunc{}}
	grh.NewRenderer(grh.WithUnsafe()).RegisterFuncs(c)
	return c
}

// Register keeps the renderer's own function for a kind, to call.
func (c *codeLines) Register(kind gast.NodeKind, fn renderer.NodeRendererFunc) {
	c.inner[kind] = fn
}

func (c *codeLines) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	for _, kind := range []gast.NodeKind{gast.KindFencedCodeBlock, gast.KindCodeBlock} {
		inner := c.inner[kind]
		reg.Register(kind, func(w util.BufWriter, source []byte, n gast.Node, entering bool) (gast.WalkStatus, error) {
			lines, ok := n.AttributeString(srcAttr)
			if entering && !ok && kind == gast.KindFencedCodeBlock && n.PreviousSibling() == nil {
				// The page's first block, between fences nobody wrote: its
				// front matter, which is handed to the parser as code.
				if doc := n.Parent(); doc != nil && doc.Kind() == gast.KindDocument {
					if _, marked := doc.AttributeString(markedAttr); marked {
						return inner(&preWriter{BufWriter: w, attr: ` class="` + frontMatterClass + `"`}, source, n, entering)
					}
				}
			}
			if !entering || !ok {
				return inner(w, source, n, entering)
			}
			value, _ := lines.([]byte)
			attr := ` ` + srcAttr + `="` + string(value) + `"`
			if kind == gast.KindFencedCodeBlock {
				// Nothing else in the view tells a fence from indented code.
				attr += ` class="` + fencedClass + `"`
			}
			return inner(&preWriter{BufWriter: w, attr: attr}, source, n, entering)
		})
	}
}

// preWriter adds an attribute to the `<pre>` a code block opens with.
type preWriter struct {
	util.BufWriter
	attr string
}

func (p *preWriter) WriteString(s string) (int, error) {
	if p.attr != "" && len(s) >= 5 && s[:5] == "<pre>" {
		attr := p.attr
		p.attr = ""
		if _, err := p.BufWriter.WriteString("<pre" + attr + ">"); err != nil {
			return 0, err
		}
		_, err := p.BufWriter.WriteString(s[5:])
		return len(s), err
	}
	return p.BufWriter.WriteString(s)
}
