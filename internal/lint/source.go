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
			if parsed[i+k] == written[j+k] {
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
