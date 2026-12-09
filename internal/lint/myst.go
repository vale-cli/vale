package lint

import (
	"bytes"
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

// MyST is CommonMark plus Sphinx-style constructs -- directives, roles,
// targets, comments, and block breaks -- that a Markdown parser reads as
// prose. mystExtension parses them into shapes the walker already
// understands. See #667.
//
// A directive's content is Markdown by specification, so a prose directive
// becomes `<div class="<name>">` and its content is linted with the
// directive's name as a class scope (`text.class.note`). A directive whose
// content is literal -- code, math, raw markup -- becomes `<pre>`, which the
// walker skips. Everything else -- targets, comments, block breaks, options,
// role and attribute braces -- renders as nothing at all.

// mystLiteral names the directives whose content is not prose. A project's
// `[sphinx]` section adds to it, through the parser context; see mystSphinx.
var mystLiteral = map[string]struct{}{
	"code":           {},
	"code-block":     {},
	"code-cell":      {},
	"csv-table":      {},
	"eval-rst":       {},
	"highlight":      {},
	"include":        {},
	"literalinclude": {},
	"math":           {},
	"mermaid":        {},
	"raw":            {},
	"sourcecode":     {},
	"toctree":        {},
}

// mystNotCode are the literal directives that are no code block.
var mystNotCode = map[string]struct{}{
	"csv-table": {}, "eval-rst": {}, "highlight": {}, "include": {}, "math": {}, "raw": {}, "toctree": {},
}

var (
	// {name}, the info string that makes a fence a directive.
	mystName = regexp.MustCompile(`^\{([A-Za-z0-9:._+-]+)\}`)
	// (my-label)= on a line of its own.
	mystTarget = regexp.MustCompile(`^\(\S+\)=\s*$`)
	// {.class} / {#id} / {style=...} on a line of its own.
	mystAttrsBlock = regexp.MustCompile(`^\{[^{}\n]*\}\s*$`)
	// :key: value under a directive opener.
	mystOption = regexp.MustCompile(`^\s{0,3}:[^:\s][^:\n]*:`)
	// {role} immediately followed by a code span.
	mystRole = regexp.MustCompile("^\\{[A-Za-z][A-Za-z0-9:._+-]*\\}`")
	// {{ substitution }}
	mystSub = regexp.MustCompile(`^\{\{[^{}\n]*\}\}`)
	// The {.class} of a [text]{.class} inline attribute.
	mystAttrsInline = regexp.MustCompile(`^\{[^{}\n]*\}`)
)

// mystProseRoles names the roles whose content is prose rather than an
// identifier, and mystTargeted the ones among them whose bare content is a
// target -- code, unless a title is written before it in angle brackets. The
// same two lists the reStructuredText server carries; see rstServer.
var (
	mystProseRoles = map[string]struct{}{
		"ref": {}, "doc": {}, "any": {}, "numref": {}, "term": {},
		"guilabel": {}, "menuselection": {}, "abbr": {}, "dfn": {},
	}
	mystTargeted = map[string]struct{}{"ref": {}, "doc": {}, "any": {}, "numref": {}}
	// text <target>
	mystTitle = regexp.MustCompile(`^(.*\S)\s*<[^<>]+>$`)
)

// mystSphinx is a project's `[sphinx]` section as the parsers read it.
type mystSphinx struct {
	code  map[string]struct{}
	prose map[string]struct{}
}

var mystSphinxKey = parser.NewContextKey()

// mystContext carries the `[sphinx]` section into a parse.
func (l *Linter) mystContext() parser.Context {
	set := func(names []string) map[string]struct{} {
		out := make(map[string]struct{}, len(names))
		for _, n := range names {
			out[n] = struct{}{}
		}
		return out
	}
	ctx := parser.NewContext()
	ctx.Set(mystSphinxKey, mystSphinx{
		code:  set(l.Manager.Config.SphinxNames("CodeDirectives")),
		prose: set(l.Manager.Config.SphinxNames("ProseRoles")),
	})
	return ctx
}

func sphinxOf(pc parser.Context) mystSphinx {
	if v, ok := pc.Get(mystSphinxKey).(mystSphinx); ok {
		return v
	}
	return mystSphinx{}
}

// MyST configuration: Markdown, plus the MyST constructs.
var goldMyst = goldmark.New(
	goldmark.WithExtensions(
		extension.GFM,
		extension.Footnote,
		footnotesInPlace{},
		sourceLines{},
		mathExtension{},
		mystExtension{},
	),
	goldmark.WithRendererOptions(
		grh.WithUnsafe(),
	),
)

type mystExtension struct{}

func (mystExtension) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(parser.WithBlockParsers(
		// Ahead of the fenced-code parser (700), so a fence opening a
		// directive is read as one; a plain fence falls through to it.
		util.Prioritized(&mystDirectiveParser{}, 690),
		// Ahead of the paragraph parser (1000), which would otherwise read
		// these lines as prose.
		util.Prioritized(&mystMarkupParser{}, 990),
	))
	m.Parser().AddOptions(parser.WithInlineParsers(
		// Ahead of the emphasis parser and friends; '{' has no built-in
		// owner, so the priority is uncontested.
		util.Prioritized(&mystInlineParser{}, 100),
	))
	m.Renderer().AddOptions(renderer.WithNodeRenderers(
		util.Prioritized(mystRenderer{}, 1),
	))
}

// A mystDirective is one fenced directive: ```{name}, ~~~{name}, or :::{name}.
type mystDirective struct {
	ast.BaseBlock

	name    string
	literal bool

	marker byte
	size   int

	// opts tracks the option lines under the opener: 1 while a field list
	// may continue, 2 inside a ----delimited YAML block, 0 once content has
	// begun.
	opts int
}

var kindMystDirective = ast.NewNodeKind("MystDirective")

func (n *mystDirective) Kind() ast.NodeKind { return kindMystDirective }
func (n *mystDirective) IsRaw() bool        { return n.literal }
func (n *mystDirective) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

type mystDirectiveParser struct{}

func (*mystDirectiveParser) Trigger() []byte {
	return []byte{'`', '~', ':'}
}

func (*mystDirectiveParser) Open(_ ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, segment := reader.PeekLine()
	pos := pc.BlockOffset()
	if pos < 0 || pos >= len(line) {
		return nil, parser.NoChildren
	}

	marker := line[pos]
	if marker != '`' && marker != '~' && marker != ':' {
		return nil, parser.NoChildren
	}
	i := pos
	for i < len(line) && line[i] == marker {
		i++
	}
	size := i - pos
	if size < 3 {
		return nil, parser.NoChildren
	}

	rest := line[i:]
	name := mystName.FindSubmatch(rest[util.TrimLeftSpaceLength(rest):])
	if name == nil {
		// Not a directive. A bare colon fence is not Markdown either, but
		// there is no built-in parser to fall through to -- so it is treated
		// as markup and discarded, closing any open colon directive.
		if marker == ':' && util.IsBlank(rest) {
			reader.Advance(segment.Len() - 1)
			return &mystMarkup{}, parser.NoChildren
		}
		return nil, parser.NoChildren
	}

	node := &mystDirective{
		name:   string(name[1]),
		marker: marker,
		size:   size,
		opts:   1,
	}
	if _, ok := mystLiteral[node.name]; ok {
		node.literal = true
	} else if _, ok = sphinxOf(pc).code[strings.ToLower(node.name)]; ok {
		node.literal = true
	}

	reader.Advance(segment.Len() - 1)
	if node.literal {
		return node, parser.NoChildren
	}
	return node, parser.HasChildren
}

func (*mystDirectiveParser) Continue(node ast.Node, reader text.Reader, _ parser.Context) parser.State {
	n, ok := node.(*mystDirective)
	if !ok {
		// A bare colon fence: one line of markup, already consumed.
		return parser.Close
	}
	line, segment := reader.PeekLine()

	// The closing fence: at least as many markers as the opener, alone on a
	// line.
	w, pos := util.IndentWidth(line, reader.LineOffset())
	if w < 4 {
		i := pos
		for i < len(line) && line[i] == n.marker {
			i++
		}
		if i-pos >= n.size && util.IsBlank(line[i:]) {
			newline := 1
			if line[len(line)-1] != '\n' {
				newline = 0
			}
			reader.Advance(segment.Stop - segment.Start - newline + segment.Padding)
			return parser.Close
		}
	}

	// Option lines come directly after the opener and are markup, not prose.
	if n.opts == 2 {
		done := len(line) >= 3 && string(line[:3]) == "---"
		reader.Advance(segment.Len() - 1)
		if done {
			n.opts = 0
		}
		if n.literal {
			return parser.Continue | parser.NoChildren
		}
		return parser.Continue | parser.HasChildren
	}
	if n.opts == 1 {
		if len(line) >= 3 && string(line[:3]) == "---" {
			n.opts = 2
			reader.Advance(segment.Len() - 1)
			return parser.Continue | parser.HasChildren
		}
		if mystOption.Match(line) {
			reader.Advance(segment.Len() - 1)
			return parser.Continue | parser.HasChildren
		}
		n.opts = 0
	}

	if n.literal {
		seg := text.NewSegmentPadding(segment.Start, segment.Stop, segment.Padding)
		seg.ForceNewline = true
		n.Lines().Append(seg)
		reader.Advance(segment.Stop - segment.Start - 1 + segment.Padding)
		return parser.Continue | parser.NoChildren
	}
	return parser.Continue | parser.HasChildren
}

func (*mystDirectiveParser) Close(ast.Node, text.Reader, parser.Context) {}

func (*mystDirectiveParser) CanInterruptParagraph() bool { return true }
func (*mystDirectiveParser) CanAcceptIndentedLine() bool { return false }

// A mystMarkup line is MyST syntax with nothing to lint: a target, a comment,
// a block break, or an attributes line.
type mystMarkup struct {
	ast.BaseBlock
}

var kindMystMarkup = ast.NewNodeKind("MystMarkup")

func (n *mystMarkup) Kind() ast.NodeKind { return kindMystMarkup }
func (n *mystMarkup) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

type mystMarkupParser struct{}

func (*mystMarkupParser) Trigger() []byte {
	return []byte{'(', '%', '+', '{'}
}

func (*mystMarkupParser) Open(_ ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, segment := reader.PeekLine()
	pos := pc.BlockOffset()
	if pos < 0 || pos >= len(line) {
		return nil, parser.NoChildren
	}

	matched := false
	switch line[pos] {
	case '%':
		matched = true
	case '+':
		i := pos
		for i < len(line) && line[i] == '+' {
			i++
		}
		matched = i-pos >= 3
	case '(':
		matched = mystTarget.Match(line[pos:])
	case '{':
		matched = mystAttrsBlock.Match(line[pos:])
	}
	if !matched {
		return nil, parser.NoChildren
	}

	reader.Advance(segment.Len() - 1)
	return &mystMarkup{}, parser.NoChildren
}

func (*mystMarkupParser) Continue(ast.Node, text.Reader, parser.Context) parser.State {
	return parser.Close
}

func (*mystMarkupParser) Close(ast.Node, text.Reader, parser.Context) {}

func (*mystMarkupParser) CanInterruptParagraph() bool { return true }
func (*mystMarkupParser) CanAcceptIndentedLine() bool { return false }

// mystRoleText reads a prose role's content from line, where the braces run
// to at and a code span follows. It returns the text to lint and how far the
// whole role reaches, or 0 when the role's content is not prose.
func mystRoleText(line []byte, at int, pc parser.Context) ([]byte, int) {
	name := strings.ToLower(string(line[1 : at-1]))
	if i := strings.LastIndexByte(name, ':'); i >= 0 {
		name = name[i+1:]
	}
	_, prose := mystProseRoles[name]
	if _, cfg := sphinxOf(pc).prose[name]; !prose && !cfg {
		return nil, 0
	}

	// The span's opening run of backticks, then the matching closing run.
	rest := line[at:]
	ticks := 0
	for ticks < len(rest) && rest[ticks] == '`' {
		ticks++
	}
	end := bytes.Index(rest[ticks:], rest[:ticks])
	if ticks == 0 || end < 0 {
		return nil, 0
	}
	content := bytes.TrimSpace(rest[ticks : ticks+end])

	if m := mystTitle.FindSubmatch(content); m != nil {
		content = m[1]
	} else if _, targeted := mystTargeted[name]; targeted {
		return nil, 0
	}
	return content, at + ticks + end + ticks
}

// A mystInline is inline MyST syntax with nothing to lint: a role's braces, a
// substitution, or an inline attribute.
type mystInline struct {
	ast.BaseInline
}

var kindMystInline = ast.NewNodeKind("MystInline")

func (n *mystInline) Kind() ast.NodeKind { return kindMystInline }
func (n *mystInline) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

type mystInlineParser struct{}

func (*mystInlineParser) Trigger() []byte {
	return []byte{'{'}
}

func (*mystInlineParser) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, _ := block.PeekLine()

	// {{ substitution }}
	if m := mystSub.Find(line); m != nil {
		block.Advance(len(m))
		return &mystInline{}
	}
	// {role}`content` -- the braces alone, so that the code span that follows
	// is skipped as inline code: a role's content is an identifier. Except
	// for the roles whose content is prose, which is read as text -- its
	// title, when one is written before a target in angle brackets.
	if m := mystRole.Find(line); m != nil {
		if text, n := mystRoleText(line, len(m)-1, pc); n > 0 {
			block.Advance(n)
			return ast.NewString(text)
		}
		block.Advance(len(m) - 1)
		return &mystInline{}
	}
	// [text]{.class} -- the braces follow the closing bracket.
	if block.PrecendingCharacter() == ']' {
		if m := mystAttrsInline.Find(line); m != nil {
			block.Advance(len(m))
			return &mystInline{}
		}
	}

	return nil
}

type mystRenderer struct{}

func (mystRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(kindMystDirective, renderMystDirective)
	reg.Register(ast.KindParagraph, renderMystParagraph)
	reg.Register(kindMystMarkup, renderMystNothing)
	reg.Register(kindMystInline, renderMystNothing)
}

func renderMystDirective(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n, ok := node.(*mystDirective)
	if !ok {
		return ast.WalkContinue, nil
	}

	if n.literal {
		if entering {
			if _, notCode := mystNotCode[n.name]; notCode {
				_, _ = w.WriteString(`<pre class="uncounted">`)
			} else {
				_, _ = w.WriteString("<pre>")
			}
			for i := 0; i < n.Lines().Len(); i++ {
				line := n.Lines().At(i)
				_, _ = w.Write(util.EscapeHTML(line.Value(source)))
			}
		} else {
			_, _ = w.WriteString("</pre>\n")
		}
		return ast.WalkContinue, nil
	}

	if entering {
		_, _ = w.WriteString(`<div class="`)
		_, _ = w.Write(util.EscapeHTML([]byte(n.name)))
		_, _ = w.WriteString("\">\n")
	} else {
		_, _ = w.WriteString("</div>\n")
	}
	return ast.WalkContinue, nil
}

// renderMystParagraph writes a paragraph, and a figure's first as its
// caption.
func renderMystParagraph(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	tag := "p"
	if d, ok := n.Parent().(*mystDirective); ok && d.name == "figure" && d.FirstChild() == n {
		tag = "figcaption"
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

func renderMystNothing(_ util.BufWriter, _ []byte, _ ast.Node, _ bool) (ast.WalkStatus, error) {
	return ast.WalkSkipChildren, nil
}

// lintMyST lints MyST: Markdown, parsed with the MyST constructs.
func (l *Linter) lintMyST(f *core.File) error {
	return l.lintMarkdownWith(f, goldMyst)
}
