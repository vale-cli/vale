package lint

import (
	"regexp"
	"sort"
	"strings"
)

// label is a footnote's or a link's label, where the page writes it.
type label struct {
	kind, value string
	at          int
}

// labelForm is a way a format writes a label: the first group is the label
// as it is matched.
type labelForm struct {
	kind string
	re   *regexp.Regexp
}

// URL schemes an Org link names, which are not abbreviations.
var orgSchemes = map[string]bool{
	"http": true, "https": true, "ftp": true, "file": true, "mailto": true, "id": true, "doi": true,
	"news": true, "shell": true, "elisp": true, "info": true, "help": true, "attachment": true, "irc": true,
}

// labelForms are how each format other than Markdown writes footnotes and
// labeled links. A footnote written where it is used is both, and a link
// definition's label is one only when the page gives it a target.
var labelForms = map[string][]labelForm{
	".adoc": {
		{"footnote", regexp.MustCompile(`footnote:([\w-]+)\[[^\]\n]*[^\]\s][^\]\n]*\]`)},
		{"footnote", regexp.MustCompile(`footnoteref:\[([\w-]+),[^\]\n]*[^\]\s,][^\]\n]*\]`)},
		{"footnote-reference", regexp.MustCompile(`footnote:([\w-]+)\[`)},
		{"footnote-reference", regexp.MustCompile(`footnoteref:\[([\w-]+)`)},
		{"definition", regexp.MustCompile(`(?m)^:([\w-]+):[ \t]+(?:https?|ftp|mailto|irc):\S`)},
		{"reference", regexp.MustCompile(`\{([\w-]+)\}`)},
	},
	".rst": {
		{"footnote", regexp.MustCompile(`(?m)^[ \t]*\.\. \[#?([\w-]+)\]`)},
		{"footnote-reference", regexp.MustCompile(`\[#?([\w-]+)\]_`)},
		{"definition", regexp.MustCompile("(?m)^[ \\t]*\\.\\. _`?([^:`\\n]+)`?:[ \\t]*\\S")},
		{"reference", regexp.MustCompile("`([^`<\\n]+)`_(?:[^_]|$)")},
		{"reference", regexp.MustCompile("`[^`<\\n]*<([^<>\\s]+)_>`_")},
		{"reference", regexp.MustCompile(`(?:^|[\s(])([A-Za-z0-9][\w.+-]*[A-Za-z0-9])_(?:[\s.,;:!?)]|$)`)},
	},
	".org": {
		{"footnote", regexp.MustCompile(`(?m)^\[fn:([\w-]+)\]`)},
		{"footnote", regexp.MustCompile(`\[fn:([\w-]+):[^\]\n]*[^\]\s][^\]\n]*\]`)},
		{"footnote-reference", regexp.MustCompile(`\[fn:([\w-]+)[\]:]`)},
		{"definition", regexp.MustCompile(`(?im)^[ \t]*#\+link:[ \t]+(\S+)[ \t]+\S`)},
		{"reference", regexp.MustCompile(`\[\[([A-Za-z][\w-]*):`)},
	},
	".typ": {
		{"footnote", regexp.MustCompile(`#footnote\[[^\]\n]*\][ \t]*<([\w.:-]+)>`)},
		{"footnote-reference", regexp.MustCompile(`#footnote\[[^\]\n]*\][ \t]*<([\w.:-]+)>`)},
		{"footnote-reference", regexp.MustCompile(`#footnote\(<([\w.:-]+)>\)`)},
	},
	".tex": {
		{"footnote", regexp.MustCompile(`\\footnote(?:text)?\[([^\]\s]+)\]\s*\{`)},
		{"footnote-reference", regexp.MustCompile(`\\footnote(?:mark)?\[([^\]\s]+)\]`)},
	},
}

// pageLabels reads the labels a page in ext writes, out of code. defined
// and used are a Markdown page's labels, as its parser read them.
func pageLabels(ext, src string, defined, used []string, inCode func(int) bool) []label {
	var labels []label
	add := func(kind, value string, at int) {
		if value != "" && !inCode(at) {
			labels = append(labels, label{kind: kind, value: value, at: at})
		}
	}
	if markdownExts[ext] {
		mdLabels(src, defined, used, add)
	} else {
		for _, form := range labelForms[ext] {
			for _, m := range form.re.FindAllStringSubmatchIndex(src, -1) {
				if ext == ".org" && form.kind == "footnote-reference" && (m[0] == 0 || src[m[0]-1] == '\n') {
					continue // a definition
				}
				if ext == ".rst" && form.kind == "reference" && !rstOpens(src, m[2]) {
					continue // the backtick closes what is before it
				}
				add(form.kind, src[m[2]:m[3]], m[2])
			}
		}
	}
	if ext == ".adoc" || ext == ".org" {
		// A name a link is written with is a label only when the page defines
		// it, or when nothing else could have made it.
		names := map[string]bool{}
		for _, l := range labels {
			if l.kind == "definition" {
				names[refLabel(l.value)] = true
			}
		}
		kept := labels[:0]
		for _, l := range labels {
			if l.kind == "reference" && !names[refLabel(l.value)] {
				if ext == ".org" && orgSchemes[strings.ToLower(l.value)] {
					continue
				}
				if ext == ".adoc" && !strings.HasPrefix(src[l.at+len(l.value)+1:], "[") {
					continue // an attribute, not a link
				}
			}
			kept = append(kept, l)
		}
		labels = kept
	}
	sort.SliceStable(labels, func(i, j int) bool { return labels[i].at < labels[j].at })
	return labels
}

// rstOpens says whether a backtick before at opens text: it follows space
// or an opening mark, and text follows it.
func rstOpens(src string, at int) bool {
	if at == 0 || src[at-1] != '`' {
		return true
	}
	if src[at] == ' ' || src[at] == '\t' {
		return false
	}
	return at == 1 || strings.IndexByte(" \t\n'\"([{<-/:", src[at-2]) >= 0
}

// mdLabels reads a Markdown page's footnotes, definitions and the labels
// its links use. A label the parser didn't take for one is text.
func mdLabels(src string, defined, used []string, add func(kind, value string, at int)) {
	inSpan := func(at int) bool {
		lineStart := strings.LastIndexByte(src[:at], '\n') + 1
		return strings.Count(src[lineStart:at], "`")%2 == 1
	}
	if strings.Contains(src, "[^") {
		for _, loc := range reFootnote.FindAllStringSubmatchIndex(src, -1) {
			if inSpan(loc[0]) {
				continue
			}
			lineStart := strings.LastIndexByte(src[:loc[0]], '\n') + 1
			kind := "footnote-reference"
			if loc[1] < len(src) && src[loc[1]] == ':' && strings.TrimLeft(src[lineStart:loc[0]], " \t>") == "" {
				kind = "footnote"
			}
			add(kind, src[loc[2]:loc[3]], loc[2])
		}
	}
	isDefined, isUsed := map[string]bool{}, map[string]bool{}
	for _, l := range defined {
		isDefined[refLabel(l)] = true
	}
	for _, l := range used {
		isUsed[refLabel(l)] = true
	}
	var defs [][]int
	if strings.Contains(src, "]:") {
		defs = reDefinition.FindAllStringSubmatchIndex(src, -1)
	}
	isDef := map[int]bool{}
	for _, def := range defs {
		isDef[def[2]] = true
		if isDefined[refLabel(src[def[2]:def[3]])] {
			add("definition", src[def[2]:def[3]], def[2])
		}
	}
	if len(isUsed) == 0 {
		return
	}
	for _, loc := range reBracketed.FindAllStringSubmatchIndex(src, -1) {
		at, end := loc[2], loc[3]
		next := ""
		if loc[1] < len(src) {
			next = src[loc[1]:]
		}
		switch {
		case isDef[at], strings.HasPrefix(src[at:end], "^"), inSpan(at):
			continue
		case strings.HasPrefix(next, "("), strings.HasPrefix(next, "[") && !strings.HasPrefix(next, "[]"):
			continue // the text of a link, not its label
		}
		if isUsed[refLabel(src[at:end])] {
			add("reference", src[at:end], at)
		}
	}
}

// reBracketed is text in brackets: `[label]`.
var reBracketed = regexp.MustCompile(`\[([^\[\]\n]+)\]`)
