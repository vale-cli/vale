package lint

import (
	"regexp"
	"sort"
	"strings"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// A spanForm is one way a format writes something a block holds: the scope
// a rule reads it by, and a pattern whose first group is the thing as
// written. Each group after it, where groups names a scope for it, is a
// part read on its own: where a link goes, the label a definition is
// written under.
type spanForm struct {
	scope  string
	re     *regexp.Regexp
	groups []string
	// also is a second scope it is read by: a footnote written where it is
	// referred to is defined there too.
	also string
	// keep, where set, says whether a match is one.
	keep func(string) bool
}

// before and after are what stands on either side of a marker that makes
// something, in the formats that write emphasis with one character: not a
// word, the marker itself, or a backslash.
const (
	before = `(?:^|[^\w\\*_/~=` + "`" + `])`
	after  = `(?:[^\w*_/~=` + "`" + `]|$)`
)

func form(scope, pattern string, groups ...string) spanForm {
	return spanForm{scope: scope, re: regexp.MustCompile(`(?m)` + pattern), groups: groups}
}

// note is a footnote written where it is referred to, and so defined there.
func note(pattern string) spanForm {
	f := form("footnote.reference", pattern)
	f.also = "footnote.definition"
	return f
}

// held is what a marker encloses: no space next to the marker, and no line
// that ends inside it.
func held(marker string) string {
	m := regexp.QuoteMeta(marker)
	last := regexp.QuoteMeta(marker[len(marker)-1:])
	return `(` + m + `[^\s` + last + `](?:[^` + last + `\n]*[^\s` + last + `])?` + m + `)`
}

// loose is a pair of markers with space inside them around words, which
// make nothing: `* like this *`. One that opens a line is an item's marker,
// and one between numbers is arithmetic.
func loose(marker string) string {
	m := regexp.QuoteMeta(marker)
	return `(?:[ \t(])(` + m + `[ \t][^\n]*?[A-Za-z][^\n]*?[ \t]` + m + `)` + after
}

// rstComment says whether an explicit markup block is a comment: not a
// directive.
func rstComment(m string) bool {
	line, _, _ := strings.Cut(m, "\n")
	return !strings.Contains(line, "::")
}

// orgAbbreviated says whether an Org link is written with a name the page
// defines by `#+LINK`, not a scheme.
func orgAbbreviated(m string) bool {
	name, _, _ := strings.Cut(strings.TrimPrefix(m, "[["), ":")
	return !orgSchemes[strings.ToLower(name)]
}

// autolink is an address between angle brackets.
const autolink = `(<(?:https?|ftp|mailto|file|irc):[^\s<>]+>)`

// spanForms is how each format but Markdown writes what a block holds, in
// the order they are looked for: what is found first is not read again, so
// a comment comes before code, code before a link, and a link before the
// emphasis in its text. Markdown's are placed by its parser: see
// inlineSpans.
var spanForms = map[string][]spanForm{
	".adoc": {
		form("comment", `^(////\n(?s:.*?)\n////)$`),
		form("comment", `^(//(?:[^/\n][^\n]*)?)$`),
		// What passes through is the page's own HTML, read before the
		// markers inside it.
		form("html", `(\+\+\+[^\n]*?\+\+\+)`),
		form("html", `(pass:[a-z,]*\[[^\]\n]*\])`),
		form("code", before+held("`")+after),
		form("code", before+held("+")+after),
		form("math", `((?:stem|latexmath|asciimath):\[[^\]\n]*\])`),
		note(`(footnote(?:ref)?:[\w-]*\[[^\]\n]*\])`),
		form("link.definition", `^((:[\w-]+:)[ \t]+((?:https?|ftp|mailto|irc):[^\n]*))$`, "label", "url"),
		form("link.full", `((\{[\w-]+\})\[[^\]\n]*\])`, "label"),
		form("link.autolink", autolink),
		form("link.inline", `((?:(?:link|xref|mailto):|https?://)([^\s\[\]]+)\[[^\]\n]*\])`, "url"),
		form("link.inline", `(<<[^<>\n]+>>)`),
		// Doubled, a marker makes emphasis inside a word too.
		form("strong", `(\*\*[^\s*](?:[^*\n]*[^\s*])?\*\*)`),
		form("strong", before+held("*")+after),
		form("emphasis", `(__[^\s_](?:[^_\n]*[^\s_])?__)`),
		form("emphasis", before+held("_")+after),
		form("delimiter.single", loose("*")),
		form("delimiter.single", loose("_")),
	},
	".rst": {
		form("footnote.definition", `^(\.\. \[(?:#[\w-]*|\*|\d+)\][^\n]*(?:\n[ \t]+[^\n]*)*)`),
		form("link.definition", `^(\.\. (_[^:\n]+):[ \t]*([^\n]*))$`, "label", "url"),
		{scope: "comment", re: regexp.MustCompile(`(?m)^(\.\.(?:[ \t]+[^_\[|\s][^\n]*|[ \t]*$)(?:\n[ \t]+[^\n]*)*)`), keep: rstComment},
		form("code", before+held("``")+after),
		form("math", "(:math:`[^`\\n]*`)"),
		form("footnote.reference", `(\[(?:#[\w-]*|\*|\d+)\]_)`),
		form("link.full", "(`[^`<\\n]*<([^<>\\s]+_)>`__?)", "label"),
		form("link.inline", "(`[^`<\\n]*<([^<>\\s]+)>`__?)", "url"),
		form("link", "(`[^`\\n]+`__)"),
		form("link.shortcut", "(`[^`\\n]+`_)"),
		form("link.shortcut", `(?:^|[\s(])([A-Za-z0-9][\w.+-]*[A-Za-z0-9]_)(?:[\s.,;:!?)]|$)`),
		form("strong", before+held("**")+after),
		form("emphasis", before+held("*")+after),
		form("delimiter.single", loose("*")),
	},
	".org": {
		form("comment", `(?i)^([ \t]*#\+begin_comment\b(?s:.*?)#\+end_comment)`),
		form("comment", `^([ \t]*#(?:[ \t][^\n]*)?)$`),
		form("footnote.definition", `^(\[fn:[\w-]+\][^\n]*(?:\n[^\n*\[#][^\n]*)*)`),
		form("code", before+held("~")+after),
		form("code", before+held("=")+after),
		form("math", `(\\\([^\n]*?\\\))`),
		form("math", `(\\\[[^\n]*?\\\])`),
		form("math", `(\$[^\s$](?:[^$\n]*[^\s$])?\$)`),
		note(`(\[fn:[\w-]*:[^\]\n]+\])`),
		form("footnote.reference", `(\[fn:[\w-]+\])`),
		form("html", `(@@html:[^\n]*?@@)`),
		form("link.definition", `(?i)^([ \t]*#\+link:[ \t]+(\S+)[ \t]+(\S[^\n]*))$`, "label", "url"),
		{scope: "link.full", re: regexp.MustCompile(`(?m)(\[\[([A-Za-z][\w-]*):[^\]\n]*\](?:\[[^\]\n]*\])?\])`), groups: []string{"label"}, keep: orgAbbreviated},
		form("link.autolink", autolink),
		form("link.inline", `(\[\[([^\]\n]+)\](?:\[[^\]\n]*\])?\])`, "url"),
		form("strong", before+held("*")+after),
		form("emphasis", before+held("/")+after),
		form("delimiter.single", loose("*")),
		form("delimiter.single", loose("/")),
	},
	".html": {
		form("comment", `(?s)(<!--.*?-->)`),
		form("code", `(?s)(<(?:code|kbd|samp|tt)\b[^>]*>.*?</(?:code|kbd|samp|tt)>)`),
		form("math", `(?s)(<math\b[^>]*>.*?</math>)`),
		form("link.inline", `(?s)(<a\b[^>]*\bhref="([^"]*)"[^>]*>.*?</a>)`, "url"),
		form("strong", `(?s)(<(?:strong|b)\b[^>]*>.*?</(?:strong|b)>)`),
		form("emphasis", `(?s)(<(?:em|i)\b[^>]*>.*?</(?:em|i)>)`),
	},
	".typ": {
		form("comment", `(?s)(/\*.*?\*/)`),
		form("comment", `(?:^|[ \t])(//[^\n]*)`),
		form("code", before+held("`")+after),
		form("math", `(\$[^$\n]+\$)`),
		note(`(#footnote\[[^\]\n]*\])`),
		form("link.inline", `(#link\("([^"\n]*)"\)(?:\[[^\]\n]*\])?)`, "url"),
		form("strong", before+held("*")+after),
		form("emphasis", before+held("_")+after),
	},
	".tex": {
		form("comment", `(?:^|[^\\])(%[^\n]*)`),
		form("code", `(\\(?:texttt|lstinline|mintinline)\{[^{}\n]*\})`),
		form("code", `(\\verb\|[^|\n]*\|)`),
		form("math", `(\$[^$\n]+\$)`),
		form("math", `(\\\([^\n]*?\\\))`),
		note(`(\\footnote(?:\[[^\]\n]*\])?\{[^{}\n]*\})`),
		form("link.inline", `(\\href\{([^{}\n]*)\}\{[^{}\n]*\})`, "url"),
		form("link.autolink", `(\\url\{([^{}\n]*)\})`, "url"),
		form("strong", `(\\textbf\{[^{}\n]*\})`),
		form("emphasis", `(\\(?:emph|textit)\{[^{}\n]*\})`),
	},
	".qdoc": {
		form("comment", `(?s)(\\omit\b.*?\\endomit\b)`),
		note(`(\\footnote\s*\{[^{}\n]*\})`),
		form("code", `(\\(?:c|tt|a)\b\s*(?:\{[^{}\n]*\}|[^\s{\\][^\s]*))`),
		form("link.inline", `(\\l\b\s*(?:\[[^\]\n]*\]\s*)?\{([^{}\n]*)\}(?:\s*\{[^{}\n]*\})?)`, "url"),
		form("link.inline", `(\\l\s+([^\s{\\][^\s]*))`, "url"),
		form("strong", `(\\(?:b|bold|uicontrol)\b\s*(?:\{[^{}\n]*\}|[^\s{\\][^\s]*))`),
		form("emphasis", `(\\(?:e|i)\b\s*(?:\{[^{}\n]*\}|[^\s{\\][^\s]*))`),
	},
}

// dialectForms are what a Markdown dialect writes its own way, read beside
// what its parser places.
var dialectForms = map[string][]spanForm{
	".mdx":  {form("comment", `(?s)(\{/\*.*?\*/\})`)},
	".myst": {form("comment", `^(%[^\n]*)$`)},
	".mdoc": {form("comment", `(?s)(\{%\s*comment\s*%\}.*?\{%\s*/comment\s*%\})`)},
}

// formatSpans is what a block as written holds, in a format other than
// Markdown, as that format writes it. A scope the format has no way of
// writing finds nothing.
func formatSpans(ext, text string) []nlp.Inline {
	spans := readForms(spanForms[ext], text, nil)
	for i := range spans {
		// Part of a word: `\emph{n}th`. An escaped space joins one in
		// reStructuredText: `*n*\ th`.
		in := &spans[i]
		if in.Scope != "emphasis" && in.Scope != "strong" {
			continue
		}
		joined := wordAt(text, in.Begin-1) || wordAt(text, in.End) ||
			strings.HasPrefix(text[in.End:], "\\ ") && wordAt(text, in.End+2) ||
			in.Begin >= 3 && text[in.Begin-2:in.Begin] == "\\ " && wordAt(text, in.Begin-3)
		if joined {
			in.Scope += ".intraword"
		}
	}
	return bareURLs(text, spans)
}

// readForms reads text by forms, in order, leaving alone what held, the
// spans already found, covers.
func readForms(forms []spanForm, text string, held []nlp.Inline) []nlp.Inline {
	var spans []nlp.Inline
	// What a form found first is not read again.
	taken := make([]bool, len(text))
	for _, in := range held {
		for i := in.Begin; i < in.End && i < len(text); i++ {
			taken[i] = true
		}
	}
	free := func(begin, end int) bool {
		for i := begin; i < end; i++ {
			if taken[i] {
				return false
			}
		}
		return true
	}
	for _, f := range forms {
		for at := 0; at < len(text); {
			m := f.re.FindStringSubmatchIndex(text[at:])
			if m == nil {
				break
			}
			begin, end := at+m[2], at+m[3]
			if !free(begin, end) || f.keep != nil && !f.keep(text[begin:end]) {
				at = begin + 1
				continue
			}
			spans = append(spans, nlp.Inline{Scope: f.scope, Begin: begin, End: end})
			if f.also != "" {
				spans = append(spans, nlp.Inline{Scope: f.also, Begin: begin, End: end})
			}
			for k, scope := range f.groups {
				if g := 2 * (k + 2); scope != "" && len(m) > g+1 && m[g] >= 0 && m[g+1] > m[g] {
					spans = append(spans, nlp.Inline{Scope: scope, Begin: at + m[g], End: at + m[g+1]})
				}
			}
			if strings.HasPrefix(f.scope, "link") {
				// Its ends are its own; its text may hold an emphasis.
				taken[begin], taken[end-1] = true, true
			} else {
				for i := begin; i < end; i++ {
					taken[i] = true
				}
			}
			at = end
		}
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].Begin < spans[j].Begin })
	return spans
}
