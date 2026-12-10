package lint

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/vale-cli/vale/v3/internal/core"
)

// QDoc is Qt's documentation markup: LaTeX-style `\commands` inside `/*! ...
// */` comment blocks, in C++ sources or standalone `.qdoc` files. See #784.
//
// qdocToHTML converts it to the HTML the walker reads. Prose is kept
// word-for-word so an alert can be located in the source by search; commands
// become the elements they mean -- sections are headings, `\c` is a code
// span, `\note` is a classed div -- and topic or meta commands are markup
// with nothing to lint.

// qdocVerbatim names the commands whose content runs to a matching `\end<X>`
// and is not prose.
// The command each one ends at is not always `\end<X>`: the code variants all
// close on `\endcode`, and `\oldcode` runs through `\newcode` because both
// halves are code.
var qdocVerbatim = map[string]string{
	"badcode": "endcode",
	"code":    "endcode",
	"css":     "endcss",
	"js":      "endjs",
	"newcode": "endcode",
	"oldcode": "endcode",
	"qml":     "endqml",
	"raw":     "endraw",
}

// qdocSkipLine names the topic, context, quoting, build-system, and
// conditional commands whose whole line is markup: identifiers, file paths,
// cross-references, and expressions, not prose.
var qdocSkipLine = map[string]struct{}{
	"abstract":            {},
	"annotatedlist":       {},
	"attribution":         {},
	"class":               {},
	"cmakecomponent":      {},
	"cmakepackage":        {},
	"cmaketargetitem":     {},
	"codeline":            {},
	"compares":            {},
	"compareswith":        {},
	"contentspage":        {},
	"default":             {},
	"dontdocument":        {},
	"dots":                {},
	"else":                {},
	"endcompareswith":     {},
	"endif":               {},
	"enum":                {},
	"example":             {},
	"externalpage":        {},
	"fn":                  {},
	"generatelist":        {},
	"group":               {},
	"headerfile":          {},
	"if":                  {},
	"include":             {},
	"indexpage":           {},
	"inheaderfile":        {},
	"ingroup":             {},
	"inherits":            {},
	"inmodule":            {},
	"inqmlmodule":         {},
	"instantiates":        {},
	"internal":            {},
	"macro":               {},
	"meta":                {},
	"module":              {},
	"modulestate":         {},
	"namespace":           {},
	"nativetype":          {},
	"nextpage":            {},
	"noautolist":          {},
	"nonreentrant":        {},
	"notranslate":         {},
	"omitvalue":           {},
	"overload":            {},
	"page":                {},
	"preliminary":         {},
	"previouspage":        {},
	"printline":           {},
	"printto":             {},
	"printuntil":          {},
	"property":            {},
	"qmlabstract":         {},
	"qmlattachedproperty": {},
	"qmlattachedsignal":   {},
	"qmlbasictype":        {},
	"qmlclass":            {},
	"qmldefault":          {},
	"qmlenum":             {},
	"qmlenumeratorsfrom":  {},
	"qmlmethod":           {},
	"qmlmodule":           {},
	"qmlproperty":         {},
	"qmlsignal":           {},
	"qmlsingletontype":    {},
	"qmltype":             {},
	"qmlvaluetype":        {},
	"qtcmakepackage":      {},
	"qtcmaketargetitem":   {},
	"qtvariable":          {},
	"quotefile":           {},
	"quotefromfile":       {},
	"readonly":            {},
	"reentrant":           {},
	"reimp":               {},
	"relates":             {},
	"required":            {},
	"sa":                  {},
	"since":               {},
	"sincelist":           {},
	"skipline":            {},
	"skipto":              {},
	"skipuntil":           {},
	"snippet":             {},
	"startpage":           {},
	"tableofcontents":     {},
	"threadsafe":          {},
	"toc":                 {},
	"tocentry":            {},
	"typealias":           {},
	"typedef":             {},
	"variable":            {},
	"wrapper":             {},
}

// qdocDivs names the commands that open a classed paragraph -- prose that a
// rule can target by class -- running to the next blank line.
var qdocDivs = map[string]struct{}{
	"brief":     {},
	"important": {},
	"note":      {},
	"warning":   {},
}

var (
	// A block command at the start of a line: \section1, \li, \endlist, ...
	qdocBlockCmd = regexp.MustCompile(`^\s*\\([a-zA-Z0-9]+)\s*(.*)$`)
	// An inline command and its argument: `\c word` or `\c {some words}`,
	// with an optional [qualifier] for `\l`. A braced argument may wrap
	// within its paragraph. `\\` is an escaped backslash, matched first so
	// that the command that follows one is read as text.
	qdocInlineCmd = regexp.MustCompile(`\\\\|\\([a-zA-Z0-9]+)\s*(\[[^\]\n]*\]\s*)?(\{[^{}]*\}|[^\s{][^\s]*)?`)
	// The braced {text} that may follow a braced `\l` target or `\span`
	// attribute.
	qdocLinkText = regexp.MustCompile(`^\s*\{[^{}]*\}`)
	// A `\div` or `\span` attribute list: `{class="header"}`.
	qdocClassAttr = regexp.MustCompile(`class\s*=\s*"([^"]*)"`)
	// A table cell's `{rows,cols}` span, which precedes the cell's prose.
	qdocCellSpan = regexp.MustCompile(`^\{\d+\s*,\s*\d+\}\s*`)
	// What makes a `\list` numbered: `1`, `a`, `A`, `i` or `I`.
	qdocNumbered = regexp.MustCompile(`^(?:\d+|[aAiI])(?:\s|$)`)
	// The `[since]` qualifier that may open a `\deprecated` line.
	qdocSinceQual = regexp.MustCompile(`^\[[^\]\n]*\]\s*`)
)

// qdocClass returns the class named by a `\div` or `\span` attribute list, or
// the argument itself when it is a bare name -- `\div {note}`. An unusable
// class is dropped rather than guessed at, leaving an unclassed element.
func qdocClass(arg string) string {
	arg = qdocArg(arg)
	if m := qdocClassAttr.FindStringSubmatch(arg); m != nil {
		return m[1]
	} else if strings.ContainsAny(arg, `="' `) {
		return ""
	}
	return arg
}

// meta writes one piece of the document's machine-readable content -- an
// anchor name, an image's file name -- under the `meta` scope, where a rule
// about naming can reach it and a style about prose cannot.
func (c *qdocConv) meta(kind, value string, extra ...string) {
	if value == "" {
		return
	}

	class := kind
	for _, e := range extra {
		class += " " + e
	}

	c.html.WriteString(`<data class="` + class + `">` + qdocEsc(value) + "</data>\n")
}

// imageMetaHTML is an inline image's file name, marked `noalt` when
// nothing follows it.
//
// Whether an inline image has alt text is a softer question than for the block
// form: `\inlineimage foo.png` sits mid-sentence, and the words after it are
// as likely to be the rest of the sentence as a description. Anything at all
// following the file name counts, so the reading errs towards saying nothing.
func imageMetaHTML(arg, rest string) string {
	file := qdocArg(arg)
	if file == "" {
		return ""
	}

	class := "image"
	if strings.TrimSpace(rest) == "" {
		class += " noalt"
	}

	return `<data class="` + class + `">` + qdocEsc(file) + "</data>"
}

// qdocOpenDiv writes a `<div>` carrying `arg`'s class, if it names one.
func (c *qdocConv) openDiv(arg string) {
	c.flush()
	if class := qdocClass(arg); class != "" {
		c.html.WriteString(`<div class="` + class + "\">\n")
		return
	}
	c.html.WriteString("<div>\n")
}

// qdocInlineNames names the inline commands, so that one starting a line is
// not mistaken for a block command.
var qdocInlineNames = map[string]struct{}{
	"a": {}, "b": {}, "bold": {}, "c": {}, "e": {}, "i": {}, "l": {},
	"sub": {}, "sup": {}, "tt": {}, "uicontrol": {}, "underline": {},
}

// qdocEsc makes text safe to write into the HTML the walker reads.
//
// QDoc prose is kept word-for-word, and Qt's prose talks about markup: a
// sentence explaining that a file "must be included using a <script> tag"
// carries a real tag. Written straight through, it opens an element in the
// converted document -- and `<script>` in particular puts the tokenizer into
// raw-text mode, so the rest of the page is swallowed looking for a close
// that never comes. The tokenizer decodes these again, so the text a rule
// sees, and the text located in the source, are unchanged.
var qdocEscAll = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace

// An HTML comment, which survives escaping: `vale off` and `vale on` reach
// the walker as comments, and a QDoc file writes them the same way any other
// markup does.
var qdocHTMLComment = regexp.MustCompile(`(?s)<!--.*?-->`)

func qdocEsc(text string) string {
	spans := qdocHTMLComment.FindAllStringIndex(text, -1)
	if spans == nil {
		return qdocEscAll(text)
	}

	var out strings.Builder
	last := 0
	for _, s := range spans {
		out.WriteString(qdocEscAll(text[last:s[0]]))
		out.WriteString(text[s[0]:s[1]])
		last = s[1]
	}
	out.WriteString(qdocEscAll(text[last:]))

	return out.String()
}

// qdocArg strips the braces from a command argument.
func qdocArg(arg string) string {
	if strings.HasPrefix(arg, "{") && strings.HasSuffix(arg, "}") {
		return strings.TrimSpace(arg[1 : len(arg)-1])
	}
	return arg
}

// qdocInline rewrites a line's inline commands: `\c` and `\a` become code
// spans, `\b` and friends keep their text in the matching tag, `\l` keeps a
// link's text, and any other command is markup, removed with its meaning.
func qdocInline(text string) string {
	var out strings.Builder

	for {
		loc := qdocInlineCmd.FindStringSubmatchIndex(text)
		if loc == nil {
			out.WriteString(qdocEsc(text))
			break
		}
		out.WriteString(qdocEsc(text[:loc[0]]))

		if loc[2] < 0 {
			// `\\` is a literal backslash, not a command.
			out.WriteString(`\`)
			text = text[loc[1]:]
			continue
		}

		name := text[loc[2]:loc[3]]
		arg := ""
		if loc[6] >= 0 {
			arg = text[loc[6]:loc[7]]
		}
		rest := text[loc[1]:]

		switch name {
		case "c", "tt", "a":
			out.WriteString("<code>" + qdocEsc(qdocArg(arg)) + "</code>")
		case "b", "bold", "uicontrol":
			out.WriteString("<strong>" + qdocEsc(qdocArg(arg)) + "</strong>")
		case "e", "i":
			out.WriteString("<em>" + qdocEsc(qdocArg(arg)) + "</em>")
		case "underline":
			out.WriteString("<u>" + qdocEsc(qdocArg(arg)) + "</u>")
		case "sub", "sup":
			out.WriteString("<" + name + ">" + qdocEsc(qdocArg(arg)) + "</" + name + ">")
		case "l":
			label := qdocArg(arg)
			// Where the link goes is the page's data, for a rule on `meta`.
			target := label
			if strings.HasPrefix(arg, "{") {
				if m := qdocLinkText.FindString(rest); m != "" {
					label = qdocArg(strings.TrimSpace(m))
					rest = rest[len(m):]
				}
			}
			out.WriteString(`<a href="` + qdocEsc(target) + `">` + qdocEsc(label) + "</a>")
		case "span":
			// `\span {class="x"} {text}`: the attribute names a class a rule
			// can be scoped to, the braced text that follows is prose.
			label := ""
			if m := qdocLinkText.FindString(rest); m != "" {
				label = qdocArg(strings.TrimSpace(m))
				rest = rest[len(m):]
			}
			if class := qdocClass(arg); class != "" {
				out.WriteString(`<span class="` + class + `">` + qdocEsc(label) + "</span>")
			} else {
				out.WriteString("<span>" + qdocEsc(label) + "</span>")
			}
		case "image", "inlineimage":
			// The argument is a file name, published like the block form's so
			// that a rule about images sees inline ones too; a caption, if
			// any, stays in `rest` and is read as ordinary prose.
			out.WriteString(imageMetaHTML(arg, rest))
		case "unicode":
			// The argument is a code point, not prose.
		default:
			// An unknown command is markup; whatever followed it is prose.
			rest = text[loc[3]:]
		}

		text = rest
	}

	return out.String()
}

// qdocContext is one open `\list` or `\table`.
type qdocContext struct {
	kind   string // "list" or "table"
	tag    string // the element it is written as: ul, ol or table
	inItem bool
	header bool
	// id and item are its own lines and its open item's (see mark).
	id, item int
}

// qdocConv converts one QDoc document.
type qdocConv struct {
	html strings.Builder
	para []string
	div  string // an open \note / \brief / ... paragraph's class

	stack    []qdocContext
	verbatim string // the \end command that closes the open verbatim block
	omitted  bool

	// values is an open run of `\value` entries, written as QDoc writes
	// them: a table of each name and its description. valueCell is an
	// open description, valueSkip an `\omitvalue` whose lines are passed
	// over, and valueID the table's lines (see mark).
	values, valueCell, valueSkip bool
	valueID                      int

	// pre, divID and quotes are the open code block's, \note's and
	// quotations' lines (see mark).
	pre, divID int
	quotes     []int

	// inComment says whether the reader is inside a `/*! ... */` block, the
	// only place QDoc looks. A comment body extracted from a source file
	// starts inside one; a whole file starts outside.
	inComment bool

	// open counts the parentheses a skipped command's argument has left
	// open: a `\fn` signature wrapped onto the next line goes on until they
	// close, and its continuation is code too. See #1240.
	open int

	// lines has each block say which line of the source it starts on (see
	// lineAttr); lineNo is the line being read and paraLine the one the
	// open paragraph started on.
	lines            bool
	lineNo, paraLine int

	// srcs is the lines each block was written on, by the id its element
	// holds until the document is done; last is the last line read that
	// held anything.
	srcs [][2]int
	last int
}

// srcMark is what an element holds in place of its lines until they are
// known.
var srcMark = regexp.MustCompile("\x00(\\d+)\x00")

// mark has an element say which lines it was written on (see srcAttr), from
// first to where close says it ends: its attribute, and the id to close it
// by, or -1.
func (c *qdocConv) mark(first int) (string, int) {
	if !c.lines || first <= 0 {
		return "", -1
	}
	c.srcs = append(c.srcs, [2]int{first, 0})
	id := len(c.srcs) - 1
	return ` ` + srcAttr + `="` + "\x00" + strconv.Itoa(id) + "\x00" + `"`, id
}

// markEnd ends what mark began, on line last.
func (c *qdocConv) markEnd(id, last int) {
	if id >= 0 && id < len(c.srcs) {
		c.srcs[id][1] = max(last, c.srcs[id][0])
	}
}

// on is the attributes of a block written on its own line.
func (c *qdocConv) on(line int) string {
	attr, id := c.mark(line)
	c.markEnd(id, line)
	return c.at(line) + attr
}

// placed is the converted document with each element's lines filled in. One
// never closed ends where the reading did.
func (c *qdocConv) placed() string {
	out := c.html.String()
	if len(c.srcs) == 0 {
		return out
	}
	return srcMark.ReplaceAllStringFunc(out, func(m string) string {
		id, _ := strconv.Atoi(m[1 : len(m)-1])
		at := c.srcs[id]
		if at[1] == 0 {
			at[1] = max(c.last, at[0])
		}
		return strconv.Itoa(at[0]) + "-" + strconv.Itoa(at[1])
	})
}

// at is the attribute that says a block starts on line.
func (c *qdocConv) at(line int) string {
	if !c.lines || line <= 0 {
		return ""
	}
	return ` ` + lineAttr + `="` + strconv.Itoa(line) + `"`
}

// parenDepth is how many more parentheses s opens than it closes.
func parenDepth(s string) int {
	return strings.Count(s, "(") - strings.Count(s, ")")
}

func (c *qdocConv) flush() {
	if len(c.para) == 0 {
		return
	}
	text := qdocInline(strings.Join(c.para, "\n"))
	c.para = nil
	line := c.paraLine
	c.paraLine = 0

	if n := len(c.stack); c.valueCell || n > 0 && c.stack[n-1].inItem {
		c.html.WriteString(text + "\n")
		return
	}
	attr, id := c.mark(line)
	c.markEnd(id, c.last)
	c.html.WriteString("<p" + c.at(line) + attr + ">" + text + "</p>\n")
}

// value opens an entry of a value list: `\value Name Its description`,
// which goes on over the lines that follow.
func (c *qdocConv) value(rest string) {
	if c.values {
		c.endValueCell()
	} else {
		c.flush()
		var attr string
		attr, c.valueID = c.mark(c.lineNo)
		c.html.WriteString(`<table class="valuelist"` + attr + ">\n")
		c.values = true
	}
	c.valueSkip = false

	name, desc, _ := strings.Cut(rest, " ")
	c.html.WriteString("<tr><td><code>" + qdocEsc(name) + "</code></td><td" + c.at(c.lineNo) + ">")
	c.valueCell = true
	if desc = strings.TrimSpace(desc); desc != "" {
		c.para = append(c.para, desc)
	}
}

// endValueCell ends an open description, and leaves its list open.
func (c *qdocConv) endValueCell() {
	if !c.valueCell {
		return
	}
	c.flush()
	c.html.WriteString("</td></tr>\n")
	c.valueCell = false
}

// closeValues ends an open value list.
func (c *qdocConv) closeValues() {
	if !c.values {
		return
	}
	c.endValueCell()
	c.html.WriteString("</table>\n")
	c.markEnd(c.valueID, c.last)
	c.values, c.valueSkip = false, false
}

// closeDiv ends an open \note-style paragraph.
func (c *qdocConv) closeDiv() {
	c.flush()
	if c.div != "" {
		c.html.WriteString("</div>\n")
		c.div = ""
		c.markEnd(c.divID, c.last)
	}
}

// item opens a `\li` -- a list item, or a table cell in the current row.
func (c *qdocConv) item(rest string) {
	n := len(c.stack)
	if n == 0 {
		c.para = append(c.para, rest)
		return
	}

	c.endItem()
	top := &c.stack[n-1]
	top.inItem = true

	// A table cell may open with a `{rows,cols}` span, which is markup.
	rest = qdocCellSpan.ReplaceAllString(rest, "")

	tag := "li"
	if top.kind == "table" {
		tag = "td"
		if top.header {
			tag = "th"
		}
	}
	// A table's cells are its own lines, as a list's items are not.
	attr, id := "", -1
	if top.kind == "list" {
		attr, id = c.mark(c.lineNo)
	}
	top.item = id
	c.html.WriteString("<" + tag + c.at(c.lineNo) + attr + ">")
	if rest != "" {
		c.para = append(c.para, rest)
	}
}

func (c *qdocConv) endItem() {
	n := len(c.stack)
	if n == 0 || !c.stack[n-1].inItem {
		return
	}
	c.flush()
	top := &c.stack[n-1]

	tag := "li"
	if top.kind == "table" {
		tag = "td"
		if top.header {
			tag = "th"
		}
	}
	c.html.WriteString("</" + tag + ">\n")
	top.inItem = false
	c.markEnd(top.item, c.last)
}

// qdocBlankDelims blanks the comment delimiters of a standalone .qdoc file,
// which a command or its prose may share a line with: `/*! \page index.html`.
// They are replaced by spaces rather than removed so that a column in the
// converted line is still a column in the source.
func qdocBlankDelims(raw string) string {
	if i := strings.Index(raw, "/*!"); i >= 0 && strings.TrimSpace(raw[:i]) == "" {
		raw = raw[:i] + "   " + raw[i+3:]
	}
	if i := strings.LastIndex(raw, "*/"); i >= 0 && strings.TrimSpace(raw[i+2:]) == "" {
		raw = raw[:i] + "  " + raw[i+2:]
	}
	return raw
}

// endsVerbatim reports whether name closes the open verbatim block. Both the
// command QDoc documents and the symmetrical `\end<X>` are accepted, so a
// source that writes `\endbadcode` is not read as unterminated.
func (c *qdocConv) endsVerbatim(name string) bool {
	return name == qdocVerbatim[c.verbatim] || name == "end"+c.verbatim
}

// opensComment reports whether the line starts a `/*!` documentation comment.
func qdocOpensComment(raw string) bool {
	i := strings.Index(raw, "/*!")
	return i >= 0 && strings.TrimSpace(raw[:i]) == ""
}

// line reads one line of a QDoc source, tracking which of them the reader is
// meant to see at all.
//
// QDoc documents a project from its `/*! ... */` comments and nothing else.
// A `.qdoc` file is a file of those comments, and what sits between them --
// a licence header, a `//! [name]` snippet whose body is shell or C++ -- is
// no more prose than the code in a `.cpp` file is.
func (c *qdocConv) line(raw string) {
	closes := strings.HasSuffix(strings.TrimSpace(raw), "*/")

	// A verbatim or omitted block cannot outlive the comment holding it. An
	// unterminated one -- a `\code` whose `\endcode` was never written, or a
	// spelling this converter does not know -- would otherwise swallow the
	// rest of the file.
	if closes {
		c.open = 0
		if c.verbatim != "" {
			c.html.WriteString("</code></pre>\n")
			c.verbatim = ""
			c.markEnd(c.pre, c.last)
		}
		c.omitted = false
	}

	if c.inComment || qdocOpensComment(raw) {
		c.inComment = true
		blanked := qdocBlankDelims(raw)
		c.content(blanked)
		if strings.TrimSpace(blanked) != "" {
			c.last = c.lineNo
		}
	}
	// A paragraph that this line opened starts on it.
	if len(c.para) > 0 && c.paraLine == 0 {
		c.paraLine = c.lineNo
	} else if len(c.para) == 0 {
		c.paraLine = 0
	}

	if closes {
		c.inComment = false
		c.closeValues()
		c.closeDiv()
	}
}

func (c *qdocConv) content(raw string) { //nolint:gocyclo // one case per command family
	trimmed := strings.TrimSpace(raw)

	if c.verbatim != "" {
		if m := qdocBlockCmd.FindStringSubmatch(raw); m != nil && c.endsVerbatim(m[1]) {
			c.verbatim = ""
			c.html.WriteString("</code></pre>\n")
			c.markEnd(c.pre, c.lineNo)
		}
		// The content itself is dropped: it was never prose.
		return
	}
	if c.omitted {
		if m := qdocBlockCmd.FindStringSubmatch(raw); m != nil && m[1] == "endomit" {
			c.omitted = false
		}
		return
	}

	// A `//` line inside a comment is a snippet marker -- `//! [intro]` --
	// or code, never prose. QDoc renders nothing for it, so it does not end
	// the paragraph it sits in the middle of either.
	if strings.HasPrefix(trimmed, "//") {
		return
	}

	if trimmed == "" {
		// A blank line ends a signature, closed or not, so one missing a
		// parenthesis can't swallow the prose after it.
		c.open = 0
		c.endValueCell()
		c.closeDiv()
		c.flush()
		return
	}

	if c.open > 0 {
		c.open += parenDepth(trimmed)
		return
	}

	m := qdocBlockCmd.FindStringSubmatch(raw)
	inline := m == nil
	if !inline {
		_, inline = qdocInlineNames[m[1]]
	}
	if inline {
		// Text under a value goes on with its description; any other ends
		// the list.
		if c.valueSkip {
			return
		}
		if !c.valueCell {
			c.closeValues()
		}
		c.para = append(c.para, raw)
		return
	}
	name, rest := m[1], strings.TrimSpace(m[2])
	switch {
	case name == "value":
		c.value(rest)
		return
	case name == "omitvalue" && c.values:
		// Not published: the entry and what is said of it.
		c.endValueCell()
		c.valueSkip = true
		return
	}
	c.closeValues()

	switch {
	case name == "omit":
		c.flush()
		// An omission closed on its own line, `\omit x \endomit`, ends
		// there, and any prose after it is a paragraph of its own.
		if i := strings.Index(rest, `\endomit`); i >= 0 {
			if after := strings.TrimSpace(rest[i+len(`\endomit`):]); after != "" {
				c.para = append(c.para, after)
			}
		} else {
			c.omitted = true
		}
	case func() bool { _, ok := qdocVerbatim[name]; return ok }():
		c.flush()
		c.verbatim = name
		var attr string
		attr, c.pre = c.mark(c.lineNo)
		c.html.WriteString("<pre" + attr + "><code>")
	case func() bool { _, ok := qdocSkipLine[name]; return ok }():
		c.flush()
		c.open = max(parenDepth(rest), 0)
	case func() bool { _, ok := qdocDivs[name]; return ok }():
		c.closeDiv()
		c.div = name
		var attr string
		attr, c.divID = c.mark(c.lineNo)
		c.html.WriteString(`<div class="` + name + `"` + attr + ">\n")
		if rest != "" {
			c.para = append(c.para, rest)
		}
	case name == "title":
		c.flush()
		c.html.WriteString("<h1" + c.on(c.lineNo) + ">" + qdocInline(rest) + "</h1>\n")
	case name == "subtitle":
		c.flush()
		c.html.WriteString(`<h2 class="subtitle"` + c.on(c.lineNo) + `>` + qdocInline(rest) + "</h2>\n")
	case name == "deprecated":
		// `\deprecated [6.0] Use \l Foo instead.`: the version is markup,
		// the replacement advice that may follow it is prose.
		c.flush()
		if rest = qdocSinceQual.ReplaceAllString(rest, ""); rest != "" {
			c.para = append(c.para, rest)
		}
	case strings.HasPrefix(name, "section") && len(name) == 8 && name[7] >= '1' && name[7] <= '4':
		c.closeDiv()
		level := string('1' + name[7] - '0')
		c.html.WriteString("<h" + level + c.on(c.lineNo) + ">" + qdocInline(rest) + "</h" + level + ">\n")
	case name == "list":
		c.flush()
		// `\list 1`, `\list a` and `\list i` are numbered.
		tag := "ul"
		if qdocNumbered.MatchString(rest) {
			tag = "ol"
		}
		attr, id := c.mark(c.lineNo)
		c.stack = append(c.stack, qdocContext{kind: "list", tag: tag, id: id})
		c.html.WriteString("<" + tag + attr + ">\n")
	case name == "endlist", name == "endtable":
		c.endItem()
		tag := "ul"
		if n := len(c.stack); n > 0 {
			tag = c.stack[n-1].tag
			c.markEnd(c.stack[n-1].id, c.lineNo)
			c.stack = c.stack[:n-1]
		} else if name == "endtable" {
			tag = "table"
		}
		c.html.WriteString("</" + tag + ">\n")
	case name == "table":
		c.flush()
		attr, id := c.mark(c.lineNo)
		c.stack = append(c.stack, qdocContext{kind: "table", tag: "table", id: id})
		c.html.WriteString("<table" + attr + ">\n")
	case name == "header", name == "row":
		c.endItem()
		if n := len(c.stack); n > 0 {
			c.stack[n-1].header = name == "header"
		}
		c.html.WriteString("<tr>\n")
	case name == "li", name == "o":
		c.item(rest)
	case name == "quotation":
		c.flush()
		attr, id := c.mark(c.lineNo)
		c.quotes = append(c.quotes, id)
		c.html.WriteString("<blockquote" + attr + ">\n")
	case name == "endquotation":
		c.flush()
		if n := len(c.quotes); n > 0 {
			c.markEnd(c.quotes[n-1], c.lineNo)
			c.quotes = c.quotes[:n-1]
		}
		c.html.WriteString("</blockquote>\n")
	case name == "div":
		c.openDiv(rest)
	case name == "details":
		// `\details {Summary text}`: the summary is prose of its own.
		c.flush()
		c.html.WriteString(`<div class="details">` + "\n")
		if summary := qdocArg(rest); summary != "" {
			c.html.WriteString(`<p class="summary"` + c.on(c.lineNo) + `>` + qdocInline(summary) + "</p>\n")
		}
	case name == "enddiv", name == "enddetails":
		c.flush()
		c.html.WriteString("</div>\n")
	case name == "legalese":
		c.flush()
		c.html.WriteString(`<div class="legalese">` + "\n")
	case name == "endlegalese":
		c.flush()
		c.html.WriteString("</div>\n")
	case name == "caption":
		c.flush()
		c.html.WriteString("<figcaption" + c.on(c.lineNo) + ">" + qdocInline(rest) + "</figcaption>\n")
	case name == "target", name == "keyword":
		// The anchor a link points at: a name, reachable under `meta` for a
		// rule about naming and invisible to one about prose.
		c.flush()
		c.meta("anchor", qdocArg(rest))
	case name == "image", name == "inlineimage":
		// `\image file.png Its alt text.`: an image, read as every format's.
		c.flush()
		fields := strings.Fields(rest)
		if len(fields) > 0 {
			c.html.WriteString(`<img src="` + qdocEsc(fields[0]) + `" alt="` +
				qdocEsc(strings.Join(fields[1:], " ")) + `">` + "\n")
		}
	default:
		// An unknown block command: the command is markup, the rest prose.
		if rest != "" {
			c.para = append(c.para, rest)
		}
	}
}

// qdocToHTML converts a whole QDoc source: the `/*! ... */` comments in it
// are the document, and everything else is code.
func qdocToHTML(content string) string { return qdocConvert(content, false) }

// qdocFragmentToHTML converts the body of a single comment, already extracted
// from a source file, so there is no `/*!` left to wait for.
func qdocFragmentToHTML(content string) string { return qdocConvert(content, true) }

func qdocConvert(content string, inComment bool, lines ...bool) string {
	conv := &qdocConv{inComment: inComment, lines: len(lines) > 0 && lines[0]}
	for i, line := range strings.Split(content, "\n") {
		conv.lineNo = i + 1
		conv.line(line)
	}
	conv.closeValues()
	conv.closeDiv()
	conv.flush()
	return conv.placed()
}

// lintQDoc lints a QDoc source: Qt's documentation markup.
//
// A `.qdocinc` is the exception. It is an include -- the body of a comment,
// pulled into a document by `\include` -- so its markup is not wrapped in
// `/*! ... */`, and reading it as a `.qdoc` file leaves the whole thing
// unread while waiting for a comment to open. Starting inside one reads both
// shapes: a `/*!` still opens a comment where the file writes one. See #784.
func (l *Linter) lintQDoc(f *core.File) error {
	if f.RealExt == ".qdocinc" {
		return l.lintQDocWith(f, true)
	}
	return l.lintQDocWith(f, false)
}

// lintQDocFragment lints one QDoc comment lifted out of a code file.
func (l *Linter) lintQDocFragment(f *core.File) error {
	return l.lintQDocWith(f, true)
}

func (l *Linter) lintQDocWith(f *core.File, inComment bool) error {
	err := l.lintMetadata(f)
	if err != nil {
		return err
	}

	s, err := l.Transform(f)
	if err != nil {
		return err
	}

	// The lines are the file's only when nothing was rewritten before
	// reading.
	return l.lintHTMLTokens(f, []byte(qdocConvert(s, inComment, s == f.Content)), 0)
}
