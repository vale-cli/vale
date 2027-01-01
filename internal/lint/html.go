package lint

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	rx "github.com/vale-cli/vale/v3/internal/regex"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
)

// orgExample is how Org marks text the converter must leave alone.
var orgExample = "\n#+BEGIN_EXAMPLE\n$1\n#+END_EXAMPLE\n"

// reFrontMatter is front matter in each form Vale reads: fenced by `---`
// (also `---yaml`, `---toml` or `---json`), `+++` or `;;;`, or a bare JSON
// object followed by an empty line.
var reFrontMatter = regexp.MustCompile(
	`^(?s)(?:(?:---(?:yaml|toml|json)?|\+\+\+|;;;)[ \t]*\n(.+?)\n(?:---|\+\+\+|;;;)|(\{[ \t]*\n.+?\n\})[ \t]*(?:\n[ \t]*\n|\n?\z))`)

// fenceFrontMatter puts a page's front matter in block, the format's code
// block, so it isn't read as prose.
func fenceFrontMatter(content, block string) string {
	m := reFrontMatter.FindStringSubmatchIndex(content)
	if m == nil {
		return content
	}
	// A bare object keeps its braces and the empty line after it.
	group, end := 1, m[1]
	if m[2] < 0 {
		group, end = 2, m[5]
	}
	inner := content[m[2*group]:m[2*group+1]]
	return strings.ReplaceAll(block, "$1", inner) + content[end:]
}

var heading = regexp.MustCompile(`^h\d$`)

func (l *Linter) lintHTML(f *core.File) error {
	if l.Manager.Config.Flags.Built != "" {
		return l.lintTxtToHTML(f)
	}

	s, err := l.Transform(f)
	if err != nil {
		return err
	}

	if s == f.Content {
		s = markHTMLBlocks(s)
		if l.Manager.HasScope(check.RawBlock) {
			s = markHTMLLines(s)
		}
	}

	return l.lintHTMLTokens(f, []byte(s), 0)
}

// markHTMLBlocks has each block element say where it is written, so the
// walker looks for its text from there and not from where the last search
// stopped: a word in an attribute or a script can take that past it.
func markHTMLBlocks(src string) string {
	var out strings.Builder
	out.Grow(len(src) + len(src)/8)

	z := html.NewTokenizer(strings.NewReader(src))
	at := 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		raw := z.Raw()
		if tt == html.StartTagToken {
			name, _ := z.TagName()
			tag := string(name)
			if proseRawText[tag] {
				z.NextIsNotRawText()
			}
			// `<p` and then the rest, as it was written.
			if n := 1 + len(name); !core.StringInSlice(tag, inlineTags) && len(raw) > n &&
				strings.EqualFold(string(raw[1:n]), tag) {
				out.Write(raw[:n])
				out.WriteString(` ` + posAttr + `="` + strconv.Itoa(at) + `"`)
				out.Write(raw[n:])
				at += len(raw)
				continue
			}
		}
		out.Write(raw)
		at += len(raw)
	}
	// What the tokenizer could not read is kept as it is.
	if at < len(src) {
		out.WriteString(src[at:])
	}
	return out.String()
}

// reTextless opens an element that holds no text of its own to find it by.
var reTextless = regexp.MustCompile(`(?i)<hr\b`)

// markHTMLLines has each element with no text say which line it is written
// on: a block is placed in the source by its words, and a rule has none.
func markHTMLLines(src string) string {
	var out strings.Builder
	last, line := 0, 1
	for _, loc := range reTextless.FindAllStringIndex(src, -1) {
		line += strings.Count(src[last:loc[1]], "\n")
		n := strconv.Itoa(line)
		out.WriteString(src[last:loc[1]] + ` ` + srcAttr + `="` + n + `-` + n + `"`)
		last = loc[1]
	}
	out.WriteString(src[last:])
	return out.String()
}

type extensionConfig struct {
	// Normed is the format the file is read as, which selects the parser and
	// the delimiters below. Real is its extension on disk, and RealPath its
	// path.
	Normed, Real, RealPath string
	// Held is the conditional sections whose `if` held for the file.
	Held map[string]bool
}

// match reports whether a config section applies to this file.
//
// Sections are keyed on the file as it is on disk -- `[*.qmd]`, never `[*.md]`
// by way of `[formats] qmd = md` -- which is how `BasedOnStyles` matches, and
// the two have to agree: patterns that ignored text no rule was going to reach
// would be pointless, and the reverse silently lints what the section says to
// skip.
//
// The path is matched as well as the extension. Without it a section keyed on
// one -- `[docs/*.md]` -- could never match, and its patterns were read,
// compiled and then silently never applied. See #839.
func (e extensionConfig) match(c *core.Config, sec string) bool {
	return c.SectionApplies(sec, e.Held, e.Real, e.RealPath)
}

// blockDelimiters wrap a BlockIgnores match in the format's block code
// delimiter. HTML has no source-level one, so a match is wrapped in the
// element the others are converted to.
var blockDelimiters = map[string]string{
	".adoc": "\n----\n$1\n----\n",
	".dita": "<codeblock>$1</codeblock>",
	".html": "<pre>$1</pre>",
	".md":   "\n```\n$1\n```\n",
	".mdx":  "\n```\n$1\n```\n",
	".myst": "\n```\n$1\n```\n",
	".mdoc": "\n```\n$1\n```\n",
	".qdoc": "\n\\code\n$1\n\\endcode\n",
	".qmd":  "\n```\n$1\n```\n",
	".rst":  "\n::\n\n%s\n",
	".tex":  "\n\\begin{verbatim}\n$1\n\\end{verbatim}\n",
	".typ":  "\n```\n$1\n```\n",
	".org":  orgExample,
}

func applyBlockPatterns(c *core.Config, exts extensionConfig, content string) (string, error) {
	block, ok := blockDelimiters[exts.Normed]
	if !ok {
		return content, fmt.Errorf("ignore patterns are not supported in '%s' files", exts.Normed)
	}

	// TODO: Should we assume this?
	s := fenceFrontMatter(content, block)

	for syntax, regexes := range c.BlockIgnores {
		if exts.match(c, syntax) {
			for _, r := range regexes {
				pat, errc := rx.Compile(r)
				if errc != nil { //nolint:gocritic
					return s, core.NewE201FromTarget(
						errc.Error(),
						r,
						c.Flags.Path,
					)
				} else if strings.HasSuffix(exts.Normed, ".rst") {
					// HACK: We need to add padding for the literal block.
					padded, err := pat.ReplaceFunc(s, func(m rx.Match) string {
						return fmt.Sprintf(block, core.Indent(m.String(), "    "))
					}, 0, -1)
					if err != nil {
						return s, core.NewE201FromTarget(err.Error(), r, c.Flags.Path)
					}
					s = padded
				} else {
					var err error
					s, err = pat.Replace(s, block, 0, -1)
					if err != nil {
						return s, core.NewE201FromTarget(
							err.Error(),
							r,
							c.Flags.Path,
						)
					}
				}
			}
		}
	}
	return s, nil
}

var inlineDelimiters = map[string]string{
	".adoc": "`$1`",
	".dita": "<codeph>$1</codeph>",
	".html": "<code>$1</code>",
	".md":   "`$1`",
	".mdx":  "`$1`",
	".myst": "`$1`",
	".mdoc": "`$1`",
	".qdoc": `\c {$1}`,
	".qmd":  "`$1`",
	".rst":  "``$1``",
	".tex":  "\\verb\x1f$1\x1f",
	".typ":  "`$1`",
	".org":  "=$1=",
}

func applyInlinePatterns(c *core.Config, exts extensionConfig, content string) (string, error) {
	inline, ok := inlineDelimiters[exts.Normed]
	if !ok {
		return content, fmt.Errorf("ignore patterns are not supported in '%s' files", exts.Normed)
	}

	for syntax, regexes := range c.TokenIgnores {
		if exts.match(c, syntax) {
			for _, r := range regexes {
				pat, errc := rx.Compile(r)
				if errc != nil {
					return content, core.NewE201FromTarget(
						errc.Error(),
						r,
						c.Flags.Path,
					)
				}
				var err error
				if exts.Normed == ".md" && strings.Contains(content, "<") {
					content, err = ignoreTokensMD(pat, content)
				} else {
					content, err = pat.Replace(content, inline, 0, -1)
				}
				if err != nil {
					return content, core.NewE201FromTarget(
						err.Error(),
						r,
						c.Flags.Path,
					)
				}
			}
		}
	}
	return content, nil
}

// reHTMLBlock is a line that opens a raw HTML block in Markdown, which runs
// to the next blank line.
var reHTMLBlock = regexp.MustCompile(`(?i)^ {0,3}</?(?:address|article|aside|base|basefont|blockquote|body|caption|center|col|colgroup|dd|details|dialog|dir|div|dl|dt|fieldset|figcaption|figure|footer|form|frame|frameset|h[1-6]|head|header|hr|html|iframe|legend|li|link|main|menu|menuitem|nav|noframes|ol|optgroup|option|p|param|search|section|summary|table|tbody|td|tfoot|th|thead|title|tr|track|ul)(?:[\s/>]|$)`)

// reOpenAttr is a tag read up to a place inside a quoted attribute value.
var reOpenAttr = regexp.MustCompile(`^<[A-Za-z][\w:.-]*(?:\s+[^\s"'=<>/]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'=<>` + "`" + `]+))?)*\s+[^\s"'=<>/]+\s*=\s*(?:"[^"]*|'[^']*)$`)

// htmlBlocks returns the byte range of each raw HTML block in a Markdown
// document, in order.
func htmlBlocks(content string) [][2]int {
	var blocks [][2]int
	start, at := -1, 0
	for _, line := range strings.SplitAfter(content, "\n") {
		switch {
		case start < 0 && reHTMLBlock.MatchString(line):
			start = at
		case start >= 0 && strings.TrimSpace(line) == "":
			blocks = append(blocks, [2]int{start, at})
			start = -1
		}
		at += len(line)
	}
	if start >= 0 {
		blocks = append(blocks, [2]int{start, at})
	}
	return blocks
}

// ignoreTokensMD wraps each match of a TokenIgnores pattern as code. In a
// raw HTML block a backtick is text, so the match is a `<code>` element
// there, and one inside an attribute's value is left as written.
func ignoreTokensMD(pat *rx.Regexp, content string) (string, error) {
	blocks := htmlBlocks(content)
	next := 0
	return pat.ReplaceFunc(content, func(m rx.Match) string {
		token := "$1"
		if g := m.GroupByNumber(1); g != nil {
			token = g.String()
		}
		at, _ := m.ByteRange()

		line := content[strings.LastIndexByte(content[:at], '\n')+1 : at]
		if lt := strings.LastIndexByte(line, '<'); lt >= 0 && reOpenAttr.MatchString(line[lt:]) {
			return m.String()
		}
		for next < len(blocks) && blocks[next][1] <= at {
			next++
		}
		if next < len(blocks) && blocks[next][0] <= at {
			return "<code>" + token + "</code>"
		}
		return "`" + token + "`"
	}, 0, -1)
}

// applyCommentPatterns replaces any custom comment delimiters with HTML comment
// tags based on the user configuration. This makes it possible to apply
// comment-based controls using custom comment delimiters.
func applyCommentPatterns(c *core.Config, exts extensionConfig, content string) (string, error) {
	for syntax, delims := range c.CommentDelimiters {
		if exts.match(c, syntax) {
			// This field was not assigned, so do nothing.
			if delims[0] == "" && delims[1] == "" {
				return content, nil
			}
			// Return an error if only one delimiter is configured
			if (delims[0] == "" && delims[1] != "") || (delims[0] != "" && delims[1] == "") {
				return content, fmt.Errorf("CommentDelimiters must be empty or have two values")
			}

			content = strings.ReplaceAll(content, delims[0], "<!--")
			content = strings.ReplaceAll(content, delims[1], "-->")
		}
	}
	return content, nil
}

func applyPatterns(c *core.Config, exts extensionConfig, content string) (string, error) {
	s, err := applyBlockPatterns(c, exts, content)
	if err != nil {
		return s, err
	}

	s, err = applyInlinePatterns(c, exts, s)
	if err != nil {
		return s, err
	}

	s, err = applyCommentPatterns(c, exts, s)
	if err != nil {
		return s, err
	}

	return s, nil
}

func (l *Linter) lintTxtToHTML(f *core.File) error {
	html, err := l.Manager.Config.FS.ReadFile(l.Manager.Config.Flags.Built)
	if err != nil {
		return core.NewDocumentError(f.Path, err)
	}
	return l.lintHTMLTokens(f, html, 0)
}
