package lint

import (
	"regexp"
	"strings"
)

// attr is a named attribute a tag, directive or component is written with:
// `title="Heads up"`, `:title: Heads up`. A rule reads its value as
// `meta.class.<name>`, as Markdoc's tags are read.
type attr struct {
	name, value string
	at          int
}

var (
	// reTagAttrs are the attributes of a component, a custom element, a
	// Quarto div or an AsciiDoc block, by the line or tag that holds them.
	reTagAttrs = map[string]*regexp.Regexp{
		".mdx":  regexp.MustCompile(`<[A-Z][\w.]*(\s[^<>]*)>`),
		".html": regexp.MustCompile(`<[a-z][\w]*-[\w-]*(\s[^<>]*)>`),
		".qmd":  regexp.MustCompile(`(?m)^:::+[ \t]*(\{[^}\n]*\})`),
		".adoc": regexp.MustCompile(`(?m)^\[([^\]\n]*)\]$`),
		".typ":  regexp.MustCompile(`#[a-z][\w-]*(\([^()\n]*\))`),
	}
	// reNamedValue is `name="value"`, `name='value'` and, in a list of
	// attributes or arguments, `name=value` and `name: "value"`.
	reNamedValue = regexp.MustCompile(`(?:^|[\s,({])([A-Za-z][\w-]*)\s*(?:=|:\s)\s*(?:"([^"]*)"|'([^']*)'|([^\s,"'(){}\]>]+))`)
	// reOptioned is a directive, as reST and MyST open one: its options
	// are the field list right below it.
	reOptioned = map[string]*regexp.Regexp{
		".rst":  regexp.MustCompile(`(?m)^[ \t]*\.\. [\w:-]+::[^\n]*\n((?:[ \t]+:[\w-]+:[^\n]*\n?)+)`),
		".myst": regexp.MustCompile("(?m)^(?:```+|~~~+)\\{[\\w:-]+\\}[^\\n]*\\n((?:[ \\t]*:[\\w-]+:[^\\n]*\\n?)+)"),
	}
	reOption = regexp.MustCompile(`(?m)^[ \t]*:([\w-]+):[ \t]*(\S[^\n]*?)[ \t]*$`)
)

// pageAttrs reads the named attributes a page in ext writes, out of code.
func pageAttrs(ext, src string, inCode func(int) bool) []attr {
	var attrs []attr
	if re := reOptioned[ext]; re != nil {
		for _, m := range re.FindAllStringSubmatchIndex(src, -1) {
			for _, o := range reOption.FindAllStringSubmatchIndex(src[m[2]:m[3]], -1) {
				attrs = append(attrs, attr{name: src[m[2]+o[2] : m[2]+o[3]], value: src[m[2]+o[4] : m[2]+o[5]], at: m[2] + o[4]})
			}
		}
		return attrs
	}
	re := reTagAttrs[ext]
	if re == nil {
		return nil
	}
	for _, m := range re.FindAllStringSubmatchIndex(src, -1) {
		if inCode(m[0]) {
			continue
		}
		list := src[m[2]:m[3]]
		if ext == ".typ" && !strings.Contains(list, ":") || ext == ".adoc" && !strings.Contains(list, "=") {
			continue
		}
		for _, v := range reNamedValue.FindAllStringSubmatchIndex(list, -1) {
			for g := 4; g <= 8; g += 2 {
				if v[g] >= 0 {
					if v[g+1] > v[g] {
						attrs = append(attrs, attr{name: list[v[2]:v[3]], value: list[v[g]:v[g+1]], at: m[2] + v[g]})
					}
					break
				}
			}
		}
	}
	return attrs
}
