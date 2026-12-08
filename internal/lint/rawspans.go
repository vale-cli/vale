package lint

import (
	"regexp"
	"sort"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// A spanForm is one way a format writes something a block holds: the scope
// a rule reads it by, and a pattern whose first group is the thing as
// written. A second group, where there is one, is where a link goes.
type spanForm struct {
	scope string
	re    *regexp.Regexp
}

// before and after are what stands on either side of a marker that makes
// something, in the formats that write emphasis with one character: not a
// word, the marker itself, or a backslash.
const (
	before = `(?:^|[^\w\\*_/~=` + "`" + `])`
	after  = `(?:[^\w*_/~=` + "`" + `]|$)`
)

func form(scope, pattern string) spanForm {
	return spanForm{scope, regexp.MustCompile(`(?m)` + pattern)}
}

// held is what a marker encloses: no space next to the marker, and no line
// that ends inside it.
func held(marker string) string {
	m := regexp.QuoteMeta(marker)
	last := regexp.QuoteMeta(marker[len(marker)-1:])
	return `(` + m + `[^\s` + last + `](?:[^` + last + `\n]*[^\s` + last + `])?` + m + `)`
}

// spanForms is how each format but Markdown writes what a block holds, in
// the order they are looked for: what is found first is not read again, so
// code comes before a link, and a link before the emphasis in its text.
// Markdown's are placed by its parser: see inlineSpans.
var spanForms = map[string][]spanForm{
	".adoc": {
		form("code", before+held("`")+after),
		form("code", before+held("+")+after),
		form("link", `((?:(?:link|xref|mailto):|https?://)([^\s\[\]]+)\[[^\]\n]*\])`),
		form("link", `(<<[^<>\n]+>>)`),
		form("strong", before+held("**")+after),
		form("strong", before+held("*")+after),
		form("emphasis", before+held("__")+after),
		form("emphasis", before+held("_")+after),
	},
	".rst": {
		form("code", before+held("``")+after),
		form("link", "(`[^`<\\n]*<([^<>\\s]+)>`__?)"),
		form("link", "(`[^`\\n]+`__?)"),
		form("strong", before+held("**")+after),
		form("emphasis", before+held("*")+after),
	},
	".org": {
		form("code", before+held("~")+after),
		form("code", before+held("=")+after),
		form("link", `(\[\[([^\]\n]+)\](?:\[[^\]\n]*\])?\])`),
		form("strong", before+held("*")+after),
		form("emphasis", before+held("/")+after),
	},
	".html": {
		form("comment", `(?s)(<!--.*?-->)`),
		form("code", `(?s)(<(?:code|kbd|samp|tt)\b[^>]*>.*?</(?:code|kbd|samp|tt)>)`),
		form("link", `(?s)(<a\b[^>]*\bhref="([^"]*)"[^>]*>.*?</a>)`),
		form("strong", `(?s)(<(strong|b)\b[^>]*>.*?</(?:strong|b)>)`),
		form("emphasis", `(?s)(<(em|i)\b[^>]*>.*?</(?:em|i)>)`),
	},
	".typ": {
		form("code", before+held("`")+after),
		form("link", `(#link\("([^"\n]*)"\)(?:\[[^\]\n]*\])?)`),
		form("strong", before+held("*")+after),
		form("emphasis", before+held("_")+after),
	},
	".tex": {
		form("code", `(\\(?:texttt|lstinline|mintinline)\{[^{}\n]*\})`),
		form("code", `(\\verb\|[^|\n]*\|)`),
		form("link", `(\\href\{([^{}\n]*)\}\{[^{}\n]*\})`),
		form("link", `(\\url\{([^{}\n]*)\})`),
		form("strong", `(\\textbf\{[^{}\n]*\})`),
		form("emphasis", `(\\(?:emph|textit)\{[^{}\n]*\})`),
	},
	".qdoc": {
		form("code", `(\\(?:c|tt|a)\b\s*(?:\{[^{}\n]*\}|[^\s{\\][^\s]*))`),
		form("link", `(\\l\b\s*(?:\[[^\]\n]*\]\s*)?\{([^{}\n]*)\}(?:\s*\{[^{}\n]*\})?)`),
		form("link", `(\\l\s+([^\s{\\][^\s]*))`),
		form("strong", `(\\(?:b|bold|uicontrol)\b\s*(?:\{[^{}\n]*\}|[^\s{\\][^\s]*))`),
		form("emphasis", `(\\(?:e|i)\b\s*(?:\{[^{}\n]*\}|[^\s{\\][^\s]*))`),
	},
}

// formatSpans is what a block as written holds, in a format other than
// Markdown, as that format writes it. A scope the format has no way of
// writing finds nothing.
func formatSpans(ext, text string) []nlp.Inline {
	var spans []nlp.Inline
	// What a form found first is not read again.
	taken := make([]bool, len(text))
	free := func(begin, end int) bool {
		for i := begin; i < end; i++ {
			if taken[i] {
				return false
			}
		}
		return true
	}
	for _, f := range spanForms[ext] {
		for at := 0; at < len(text); {
			m := f.re.FindStringSubmatchIndex(text[at:])
			if m == nil {
				break
			}
			begin, end := at+m[2], at+m[3]
			if !free(begin, end) {
				at = begin + 1
				continue
			}
			spans = append(spans, nlp.Inline{Scope: f.scope, Begin: begin, End: end})
			if f.scope == "link" && len(m) >= 6 && m[4] >= 0 {
				spans = append(spans, nlp.Inline{Scope: "url", Begin: at + m[4], End: at + m[5]})
			}
			if f.scope == "link" {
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
	return bareURLs(text, spans)
}
