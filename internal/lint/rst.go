package lint

import (
	"regexp"
	"strings"

	"github.com/vale-cli/vale/v3/internal/core"
)

// reStructuredText configuration.
//
// reCodeBlock is used to convert Sphinx-style code directives to the regular
// `::` for Docutils, including the use of runtime options (e.g., :caption:).
var reCodeBlock = regexp.MustCompile(`\.\. (?:raw|code(?:-block)?):: *(?:[^\s:]\S*)?(?:\s+:[\w-]+:.*)*`)

// A `contents` directive repeats the document's headings, so it is read as
// a comment. See https://github.com/errata-ai/vale/v2/issues/119.
var reSphinx = regexp.MustCompile(`\.\. contents::`)

// rstArgs is the Docutils command line a host's own rst2html must be given
// for its HTML to be what Vale produces; see ValeConverterOptions.
var rstArgs = []string{
	"--quiet",
	"--halt=5",
	"--report=5",
	"--link-stylesheet",
	"--no-file-insertion",
	"--no-toc-backlinks",
	"--no-footnote-backlinks",
	"--no-section-numbering",
}

// Docutils knows its own directives and roles, and a Sphinx project's files
// use Sphinx's and its extensions' as well; Docutils drops the body of every
// directive it does not know. So the body of an unknown directive is prose,
// except for a named few holding code, data, or generated content, and the
// text of an unknown role is code, except for the reference and interface
// roles, whose text is prose. A project's `[sphinx]` section adds to both
// lists. See #294.
var sphinxCode = map[string]bool{
	"toctree": true, "literalinclude": true, "highlight": true, "index": true,
	"tabularcolumns": true, "math": true, "graphviz": true, "graph": true,
	"digraph": true, "inheritance-diagram": true, "productionlist": true,
	"doctest": true, "testcode": true, "testoutput": true, "testsetup": true,
	"testcleanup": true, "currentmodule": true, "module": true,
	"default-domain": true, "codeauthor": true, "sectionauthor": true,
	"cssclass": true, "rst-class": true,
}

var sphinxProse = map[string]bool{
	"ref": true, "doc": true, "any": true, "numref": true, "term": true,
	"guilabel": true, "menuselection": true, "abbr": true, "dfn": true,
}

// A reference role's bare text names a target, not words.
var sphinxTargeted = map[string]bool{"ref": true, "doc": true, "any": true, "numref": true}

func (l *Linter) lintRST(f *core.File) error {
	s, err := l.prepareRST(f)
	if err != nil {
		return err
	}

	// What was converted is the file but for what ignore patterns and the
	// like rewrote: its lines are the file's when it has as many.
	html, err := l.convertRSTLines(s, strings.Count(s, "\n") == strings.Count(f.Content, "\n"))
	if err != nil {
		return core.NewDocumentError(f.Path, err)
	}

	return l.lintRSTHTML(f, html)
}

// literalBlocks makes each code directive a literal block. The directive's
// options go with it and their lines stay, so the text below keeps its line.
func literalBlocks(s string) string {
	s = reSphinx.ReplaceAllString(s, "..")
	return reCodeBlock.ReplaceAllStringFunc(s, func(m string) string {
		return "::" + strings.Repeat("\n", strings.Count(m, "\n"))
	})
}

// prepareRST is the document as Docutils is given it.
func (l *Linter) prepareRST(f *core.File) (string, error) {
	s, err := l.Transform(f)
	if err != nil {
		return "", err
	}

	return literalBlocks(s), nil
}

// lintRSTHTML lints a document from its converted form.
func (l *Linter) lintRSTHTML(f *core.File, html string) error {
	if err := l.lintMetadata(f); err != nil {
		return err
	}
	return l.lintHTMLTokens(f, []byte(markSubstitutions(rstAsWritten(html))), 0)
}

var (
	// reRSTNote is a footnote or a citation as Docutils sets it out: a
	// table of its label and its text.
	reRSTNote = regexp.MustCompile(`(?s)<table class="docutils (footnote|citation)"([^>]*)>.*?<td class="label">.*?</td>\s*<td>(.*?)</td>\s*</tr>\s*</tbody>\s*</table>`)
	// reRSTCaption is a figure's caption.
	reRSTCaption = regexp.MustCompile(`(?s)<p class="caption"([^>]*)>(.*?)</p>`)
)

// rstAsWritten is Docutils' HTML with a footnote as its text, not a table,
// and a figure's caption as one.
func rstAsWritten(html string) string {
	if strings.Contains(html, `<td class="label">`) {
		html = reRSTNote.ReplaceAllString(html, `<div class="$1"$2>$3</div>`)
	}
	if strings.Contains(html, `class="caption"`) {
		html = reRSTCaption.ReplaceAllString(html, `<figcaption$1>$2</figcaption>`)
	}
	return html
}

// A substitution Docutils couldn't resolve, one a Sphinx project defines in
// its `rst_epilog`, comes through as written, since --report=5 drops the
// `problematic` markup it would get otherwise.
var reSubstitution = regexp.MustCompile(`\|[^\s|<>](?:[^|<>]*[^\s|<>])?\|(?:__?)?`)

// Literal text keeps its pipes as they are.
var reRSTLiteral = regexp.MustCompile(`(?s)<pre\b.*?</pre>|<tt\b.*?</tt>|<code\b.*?</code>`)

// markSubstitutions wraps each unresolved substitution in the `problematic`
// span Docutils would have given it, so it is skipped rather than read as
// prose.
func markSubstitutions(html string) string {
	if !strings.Contains(html, "|") {
		return html
	}

	var b strings.Builder
	last := 0
	for _, lit := range reRSTLiteral.FindAllStringIndex(html, -1) {
		b.WriteString(reSubstitution.ReplaceAllString(html[last:lit[0]], `<span class="problematic">$0</span>`))
		b.WriteString(html[lit[0]:lit[1]])
		last = lit[1]
	}
	b.WriteString(reSubstitution.ReplaceAllString(html[last:], `<span class="problematic">$0</span>`))
	return b.String()
}

// convertRSTBatch converts the documents and returns each one's HTML in
// order.
func (l *Linter) convertRSTBatch(docs []string) ([]string, error) {
	out := make([]string, len(docs))
	for i, doc := range docs {
		html, err := l.convertRST(doc)
		if err != nil {
			return nil, err
		}
		out[i] = html
	}
	return out, nil
}

// rstBody takes the document body out of a full rst2html page.
func rstBody(html string) string {
	html = strings.ReplaceAll(html, "\r", "")

	bodyStart := strings.Index(html, "<body>\n")
	if bodyStart < 0 {
		bodyStart = -7
	}
	bodyEnd := strings.Index(html, "\n</body>")
	if bodyEnd < 0 || bodyEnd >= len(html) {
		bodyEnd = len(html) - 1
		if bodyEnd < 0 {
			bodyEnd = 0
		}
	}

	return html[bodyStart+7 : bodyEnd]
}
