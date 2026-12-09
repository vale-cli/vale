package lint

import (
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	grh "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/vale-cli/vale/v3/internal/core"
)

// Quarto is Pandoc Markdown plus knitr- and Jupyter-style code cells. The
// cells already read as fenced code and code spans, so what needs parsing is
// the Pandoc layer: fenced divs, attributes, and shortcodes. See #793.
//
// A fenced div's classes become class scopes (`class.callout-note`) for
// everything inside it, and its fence lines are markup. Attributes and
// shortcodes render as nothing at all.

// Quarto configuration: Markdown, plus the Pandoc constructs.
var goldQmd = goldmark.New(
	goldmark.WithExtensions(
		extension.GFM,
		extension.Footnote,
		extension.DefinitionList,
		footnotesInPlace{},
		sourceLines{},
		mathExtension{},
		quartoExtension{},
	),
	goldmark.WithRendererOptions(
		grh.WithUnsafe(),
	),
)

type quartoExtension struct{}

func (quartoExtension) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(parser.WithBlockParsers(
		// Ahead of the paragraph parser (1000); ':' has no built-in owner.
		util.Prioritized(&quartoDivParser{}, 990),
	))
	m.Parser().AddOptions(parser.WithInlineParsers(
		// '{' has no built-in owner.
		util.Prioritized(&quartoInlineParser{}, 100),
	))
	m.Renderer().AddOptions(renderer.WithNodeRenderers(
		util.Prioritized(quartoRenderer{}, 1),
	))
}

var (
	// {{< shortcode ... >}}
	quartoShortcode = regexp.MustCompile(`^\{\{<[^\n]*?>\}\}`)
	// {#id .class key="val"} -- an identifier or class attribute.
	quartoAttrs = regexp.MustCompile(`^\{[#.][^{}\n]*\}`)
	// Any braced attributes directly after a `]`.
	quartoAttrsAfter = regexp.MustCompile(`^\{[^{}\n]*\}`)
)

// quartoFence reads a fenced-div line: at least three colons, then -- for an
// opener -- attributes or a bare name. It reports whether the line is a
// fence at all, and what follows the colons.
func quartoFence(line []byte, pos int) (string, bool) {
	if pos < 0 || pos >= len(line) || line[pos] != ':' {
		return "", false
	}
	i := pos
	for i < len(line) && line[i] == ':' {
		i++
	}
	if i-pos < 3 {
		return "", false
	}
	return strings.TrimSpace(string(line[i:])), true
}

// quartoClasses reads the class names out of a div opener's attributes:
// `{.callout-note title="x"}` and the bare-word form `warning` alike.
func quartoClasses(rest string) []string {
	rest = strings.TrimSpace(rest)

	var found []string
	if strings.HasPrefix(rest, "{") {
		for _, f := range strings.Fields(strings.Trim(rest, "{}")) {
			if name, ok := strings.CutPrefix(f, "."); ok {
				found = append(found, name)
			}
		}
		return found
	}

	if f := strings.Fields(rest); len(f) > 0 {
		found = append(found, f[0])
	}
	return found
}

// A quartoDiv is one fenced div.
type quartoDiv struct {
	ast.BaseBlock

	classes []string
	closed  bool
}

var kindQuartoDiv = ast.NewNodeKind("QuartoDiv")

func (n *quartoDiv) Kind() ast.NodeKind { return kindQuartoDiv }
func (n *quartoDiv) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

// openDescendant returns the deepest still-open div under n, or nil.
func (n *quartoDiv) openDescendant() *quartoDiv {
	if child, ok := n.LastChild().(*quartoDiv); ok && !child.closed {
		if deeper := child.openDescendant(); deeper != nil {
			return deeper
		}
		return child
	}
	return nil
}

type quartoDivParser struct{}

func (*quartoDivParser) Trigger() []byte {
	return []byte{':'}
}

func (*quartoDivParser) Open(_ ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, segment := reader.PeekLine()

	rest, ok := quartoFence(line, pc.BlockOffset())
	if !ok {
		return nil, parser.NoChildren
	}
	if rest == "" {
		// A stray closer with no open div: markup, nothing more.
		reader.Advance(segment.Len() - 1)
		return &quartoDiv{closed: true}, parser.NoChildren
	}

	node := &quartoDiv{classes: quartoClasses(rest)}
	reader.Advance(segment.Len() - 1)
	return node, parser.HasChildren
}

func (*quartoDivParser) Continue(node ast.Node, reader text.Reader, _ parser.Context) parser.State {
	n := node.(*quartoDiv) //nolint:errcheck // only quartoDiv is opened
	if n.closed {
		return parser.Close
	}

	line, segment := reader.PeekLine()
	w, pos := util.IndentWidth(line, reader.LineOffset())
	rest, ok := quartoFence(line, pos)
	if w > 3 || !ok || rest != "" {
		// Not a closer; an opener is a child and parses on its own.
		return parser.Continue | parser.HasChildren
	}

	// A bare fence closes the innermost open div. When that is a descendant,
	// the line is passed down the chain instead of taken here.
	if n.openDescendant() != nil {
		return parser.Continue | parser.HasChildren
	}

	newline := 1
	if line[len(line)-1] != '\n' {
		newline = 0
	}
	reader.Advance(segment.Stop - segment.Start - newline + segment.Padding)
	return parser.Close
}

func (*quartoDivParser) Close(node ast.Node, _ text.Reader, _ parser.Context) {
	if n, ok := node.(*quartoDiv); ok {
		n.closed = true
	}
}

func (*quartoDivParser) CanInterruptParagraph() bool { return true }
func (*quartoDivParser) CanAcceptIndentedLine() bool { return false }

// A quartoInline is inline Pandoc syntax with nothing to lint: a shortcode,
// or an attribute set.
type quartoInline struct {
	ast.BaseInline

	// attrs is what braced attributes say, as written.
	attrs string
}

var kindQuartoInline = ast.NewNodeKind("QuartoInline")

func (n *quartoInline) Kind() ast.NodeKind { return kindQuartoInline }
func (n *quartoInline) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

type quartoInlineParser struct{}

func (*quartoInlineParser) Trigger() []byte {
	return []byte{'{'}
}

func (*quartoInlineParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()

	// {{< shortcode >}}
	if m := quartoShortcode.Find(line); m != nil {
		block.Advance(len(m))
		return &quartoInline{}
	}
	// {#id} / {.class} -- a heading's or span's attributes.
	if m := quartoAttrs.Find(line); m != nil {
		block.Advance(len(m))
		return &quartoInline{attrs: string(m)}
	}
	// [text]{lang="fr"} -- any attributes directly after a bracket.
	if block.PrecendingCharacter() == ']' {
		if m := quartoAttrsAfter.Find(line); m != nil {
			block.Advance(len(m))
			return &quartoInline{attrs: string(m)}
		}
	}

	return nil
}

type quartoRenderer struct{}

func (quartoRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(kindQuartoDiv, renderQuartoDiv)
	reg.Register(kindQuartoInline, renderMystNothing)
	reg.Register(ast.KindParagraph, renderQuartoParagraph)
	reg.Register(ast.KindImage, renderQuartoImage)
}

// reFigAlt is a figure's alt text, where its attributes give one.
var reFigAlt = regexp.MustCompile(`\bfig-alt="([^"]*)"`)

// quartoFigure is the image a paragraph is, when it holds only one with
// words in its brackets: Pandoc's figure, whose words are its caption. Its
// alt text is what its attributes give as `fig-alt`, or else the caption.
func quartoFigure(p ast.Node) (*ast.Image, string, bool) {
	var img *ast.Image
	alt := ""
	for c := p.FirstChild(); c != nil; c = c.NextSibling() {
		switch t := c.(type) {
		case *ast.Image:
			if img != nil || !t.HasChildren() {
				return nil, "", false
			}
			img = t
		case *quartoInline:
			if img == nil {
				return nil, "", false
			}
			if m := reFigAlt.FindStringSubmatch(t.attrs); m != nil {
				alt = m[1]
			}
		case *ast.Text:
			if !t.SoftLineBreak() && t.Segment.Len() > 0 {
				return nil, "", false
			}
		default:
			return nil, "", false
		}
	}
	return img, alt, img != nil
}

func renderQuartoParagraph(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	tag := "p"
	if _, _, ok := quartoFigure(n); ok {
		tag = "figure"
	}
	if entering {
		_, _ = w.WriteString("<" + tag)
		if n.Attributes() != nil {
			grh.RenderAttributes(w, n, grh.ParagraphAttributeFilter)
		}
		_ = w.WriteByte('>')
	} else {
		_, _ = w.WriteString("</" + tag + ">\n")
	}
	return ast.WalkContinue, nil
}

// renderQuartoImage writes an image, and a figure's with its words as its
// caption.
func renderQuartoImage(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Image)
	img, alt, figure := quartoFigure(n.Parent())
	figure = figure && img == n
	if !entering {
		if figure {
			_, _ = w.WriteString("</figcaption>")
		}
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString(`<img src="`)
	if !grh.IsDangerousURL(n.Destination) {
		_, _ = w.Write(util.EscapeHTML(util.URLEscape(n.Destination, true)))
	}
	_, _ = w.WriteString(`" alt="`)
	if !figure || alt == "" {
		// A figure with no `fig-alt` has its caption for alt text.
		alt = imageText(n, source)
	}
	_, _ = w.Write(util.EscapeHTML([]byte(alt)))
	_ = w.WriteByte('"')
	if n.Title != nil {
		_, _ = w.WriteString(` title="`)
		_, _ = w.Write(util.EscapeHTML(n.Title))
		_ = w.WriteByte('"')
	}
	if n.Attributes() != nil {
		grh.RenderAttributes(w, n, grh.ImageAttributeFilter)
	}
	_ = w.WriteByte('>')
	if !figure {
		return ast.WalkSkipChildren, nil
	}
	_, _ = w.WriteString("<figcaption>")
	return ast.WalkContinue, nil
}

// imageText is an image's words, as its alt text.
func imageText(n ast.Node, source []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Text:
			b.Write(t.Segment.Value(source))
		case *ast.String:
			b.Write(t.Value)
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

func renderQuartoDiv(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n, ok := node.(*quartoDiv)
	if !ok || len(n.classes) == 0 && n.ChildCount() == 0 {
		return ast.WalkContinue, nil
	}

	if entering {
		_, _ = w.WriteString(`<div class="`)
		_, _ = w.Write(util.EscapeHTML([]byte(strings.Join(n.classes, " "))))
		_, _ = w.WriteString("\">\n")
	} else {
		_, _ = w.WriteString("</div>\n")
	}
	return ast.WalkContinue, nil
}

// lintQuarto lints Quarto: Markdown, parsed with the Pandoc constructs.
func (l *Linter) lintQuarto(f *core.File) error {
	return l.lintMarkdownWith(f, goldQmd)
}
