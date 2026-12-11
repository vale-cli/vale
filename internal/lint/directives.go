package lint

import (
	"regexp"
	"sort"
	"strings"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// A directive is a line of the page that tells its toolchain what to do
// and says nothing to a reader: an include, a conditional, a definition,
// an import, or a tag that opens or closes something. A script reads the
// page's as `directives`, and passes over them with `vale.mask`.

// directiveForm is one way a format writes a directive. The pattern's
// first group is the directive and its second, where it has one, the name.
type directiveForm struct {
	kind string
	re   *regexp.Regexp
	// kindOf, where set, is the kind by the name.
	kindOf func(name string) string
}

func directive(kind, pattern string) directiveForm {
	return directiveForm{kind: kind, re: regexp.MustCompile(`(?m)` + pattern)}
}

// liquidKind is what a Liquid tag is, by its name.
func liquidKind(name string) string {
	switch name {
	case "include", "include_relative", "render", "extends":
		return "include"
	case "if", "elsif", "else", "endif", "unless", "endunless", "case", "when", "endcase":
		return "conditional"
	case "assign", "capture", "endcapture":
		return "definition"
	}
	return "tag"
}

// markdownDirectives are what a site generator reads in a Markdown page.
// None is Markdown's own, so each is known by how it is written.
var markdownDirectives = []directiveForm{
	{re: regexp.MustCompile(`(\{%-?[ \t]*(\w+)[^%\n]*%\})`), kindOf: liquidKind},
	directive("tag", `(\{\{[<%][ \t]*/?[ \t]*([\w./-]+)[^}\n]*[>%]\}\})`),
	directive("tag", `^[ \t]*(</?([A-Za-z][\w.-]*)(?:[ \t][^<>\n]*)?/?>)[ \t]*$`),
}

// directiveForms is how each format writes its directives, in the order
// they are looked for: what is found first is not read again.
var directiveForms = map[string][]directiveForm{
	".adoc": {
		directive("include", `^(include::([^\[\n]+)\[[^\n]*\])[ \t]*$`),
		directive("conditional", `^((?:ifdef|ifndef|ifeval|endif)::([^\[\n]*)\[[^\n]*\])[ \t]*$`),
		directive("definition", `^(:!?([\w-]+)!?:(?:[ \t][^\n]*)?)$`),
	},
	".rst": {
		directive("include", `^[ \t]*(\.\. include::[ \t]*(\S[^\n]*))$`),
		directive("definition", `^[ \t]*(\.\. \|([^|\n]+)\|[ \t]+[\w-]+::[^\n]*)$`),
		directive("conditional", `^[ \t]*(\.\. only::[ \t]*(\S[^\n]*))$`),
		directive("tag", `^[ \t]*(\.\. ([\w-]+)::[^\n]*)$`),
	},
	".org": {
		directive("include", `(?i)^[ \t]*(#\+include:[ \t]*(\S[^\n]*))$`),
		directive("tag", `(?i)^[ \t]*(#\+(?:begin|end)_(\w+)[^\n]*)$`),
		directive("definition", `^[ \t]*(#\+(\w+):[^\n]*)$`),
	},
	".mdx": {
		directive("import", `^((import|export)\b[^\n]*)$`),
	},
	".tex": {
		directive("include", `(\\(?:input|include|subfile)\{([^{}\n]*)\})`),
		directive("definition", `^[ \t]*(\\(?:re)?newcommand\*?\{?\\(\w+)\}?[^\n]*)$`),
	},
	".typ": {
		directive("import", `^[ \t]*(#import[ \t]+"([^"\n]*)"[^\n]*)$`),
		directive("include", `^[ \t]*(#include[ \t]+"([^"\n]*)")`),
		directive("definition", `^[ \t]*(#let[ \t]+([\w-]+)[^\n]*)$`),
		directive("definition", `^[ \t]*(#(set|show)\b[^\n]*)$`),
	},
}

// directives is the page's directives as written, outside its code and
// its comments.
func (p *placed) directives(ext string) []nlp.Directive {
	forms := directiveForms[ext]
	if markdownExts[ext] {
		forms = append(append([]directiveForm{}, forms...), markdownDirectives...)
	}
	if len(forms) == 0 {
		return nil
	}

	// What holds no directive: code, a code span, and a comment.
	held := p.spansOf(ext, "comment", "code")
	for _, b := range p.blocks {
		if b.code {
			held = append(held, [2]int{b.offset, b.offset + len(b.text)})
		}
	}
	sort.Slice(held, func(i, j int) bool { return held[i][0] < held[j][0] })
	free := func(at int) bool {
		i := sort.Search(len(held), func(k int) bool { return held[k][1] > at })
		return i == len(held) || held[i][0] > at
	}

	var out []nlp.Directive
	taken := map[int]bool{}
	for _, f := range forms {
		for _, m := range f.re.FindAllStringSubmatchIndex(p.src, -1) {
			begin, end := m[2], m[3]
			if begin < 0 || taken[begin] || !free(begin) {
				continue
			}
			name := ""
			if len(m) >= 6 && m[4] >= 0 {
				name = strings.TrimSpace(p.src[m[4]:m[5]])
			}
			kind := f.kind
			if f.kindOf != nil {
				kind = f.kindOf(name)
			}
			taken[begin] = true
			out = append(out, nlp.Directive{Kind: kind, Name: name, Begin: begin, End: end})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Begin < out[j].Begin })
	return out
}

// spansOf is where the page's blocks, but its code, hold a span of one of
// scopes.
func (p *placed) spansOf(ext string, scopes ...string) [][2]int {
	var out [][2]int
	for _, b := range p.blocks {
		if b.code {
			continue
		}
		var spans []nlp.Inline
		if markdownExts[ext] {
			spans = inlineSpans(b.text, b.table)
			if forms := dialectForms[ext]; forms != nil {
				spans = append(spans, readForms(forms, b.text, spans)...)
			}
		} else {
			spans = formatSpans(ext, b.text)
		}
		for _, in := range spans {
			for _, scope := range scopes {
				if in.Scope == scope {
					out = append(out, [2]int{b.offset + in.Begin, b.offset + in.End})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}
