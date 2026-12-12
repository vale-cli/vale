package lint

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	"golang.org/x/net/html"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// inCode says whether at is in a block of code.
func (p *placed) inCode(at int) bool {
	line := sort.SearchInts(p.starts, at+1)
	if line < 1 || line >= len(p.owned) {
		return false
	}
	o := p.owned[line]
	return o != nil && o.code
}

// reLabeled is a Markdown link that names a label: `[text][label]` or
// `[label][]`.
var reLabeled = regexp.MustCompile(`\[([^\[\]\n]+)\]\[([^\[\]\n]*)\]`)

// pageLinked is the page's links, anchors and definitions, each where it
// is written: what a script on the page reads by those names.
func pageLinked(f *core.File, m *metaDoc) *nlp.Linked {
	p, src := m.placed, m.placed.src
	out := &nlp.Linked{}
	lineOf := func(at int) int { return max(0, sort.SearchInts(p.starts, at+1)-1) }

	labels := pageLabels(f.NormedExt, src, f.Refs.Defined, f.Refs.Used, p.inCode)
	used, targets, defLines := map[string]bool{}, map[string]string{}, map[int]bool{}
	for _, l := range labels {
		switch l.kind {
		case "reference", "footnote-reference":
			used[l.kind[:1]+refLabel(l.value)] = true
		case "definition":
			targets[refLabel(l.value)] = definedTarget(src, l.at+len(l.value))
			defLines[lineOf(l.at)] = true
		}
	}
	for _, l := range labels {
		end, line, name := l.at+len(l.value), lineOf(l.at), refLabel(l.value)
		switch l.kind {
		case "definition":
			from, to := definedLines(src, l.at)
			out.Definitions = append(out.Definitions, nlp.PageDefinition{
				Kind: "link", Label: l.value, Target: targets[name], Begin: l.at, End: end, Line: line, From: from, To: to, Used: used["r"+name]})
		case "footnote":
			from, to := definedLines(src, l.at)
			out.Definitions = append(out.Definitions, nlp.PageDefinition{
				Kind: "footnote", Label: l.value, Begin: l.at, End: end, Line: line, From: from, To: to, Used: used["f"+name]})
		case "reference":
			out.Links = append(out.Links, nlp.PageLink{
				Kind: "reference", Target: targets[name], Text: l.value, Begin: l.at, End: end, Line: line})
		case "footnote-reference":
			out.Links = append(out.Links, nlp.PageLink{Kind: "footnote", Text: l.value, Begin: l.at, End: end, Line: line})
		}
	}
	if markdownExts[f.NormedExt] && strings.Contains(src, "][") {
		// A label nothing defines is no link to the parser, and is one to
		// whoever wrote it.
		defined := map[string]bool{}
		for _, l := range f.Refs.Defined {
			defined[refLabel(l)] = true
		}
		for _, loc := range reLabeled.FindAllStringSubmatchIndex(src, -1) {
			at, end := loc[4], loc[5]
			if at == end {
				at, end = loc[2], loc[3]
			}
			lineStart := strings.LastIndexByte(src[:at], '\n') + 1
			if defined[refLabel(src[at:end])] || p.inCode(at) || strings.Count(src[lineStart:at], "`")%2 == 1 {
				continue
			}
			out.Links = append(out.Links, nlp.PageLink{Kind: "reference", Text: src[at:end], Begin: at, End: end, Line: lineOf(at)})
		}
	}

	// What a Markdown footnote is made into is not written.
	made := func(id string) bool {
		return markdownExts[f.NormedExt] && (strings.HasPrefix(id, "fn:") || strings.HasPrefix(id, "fnref:"))
	}
	if m.links != nil {
		after := map[int]int{}
		for _, link := range m.links.Links {
			if link.Kind != "link" && link.Kind != "image" || link.Line < 1 || link.Line >= len(p.starts) {
				continue
			}
			if defLines[link.Line-1] && link.Kind == "link" || made(strings.TrimPrefix(link.Target, "#")) {
				// Read off its definition: listed where it is used, as a
				// `reference`.
				continue
			}
			at := targetOffset(p, link, after[link.Line])
			l := nlp.PageLink{Kind: link.Kind, Target: link.Target, Text: link.Text, Line: link.Line - 1}
			if at < 0 {
				l.Begin, l.End = p.starts[link.Line-1], p.starts[link.Line-1]
			} else {
				l.Begin, l.End = at, at+len(link.Target)
				after[link.Line] = l.End + 1
				if markdownExts[f.NormedExt] && link.Kind == "link" && at > 0 && src[at-1] == '<' && strings.HasPrefix(src[l.End:], ">") &&
					(at < 2 || src[at-2] != '(') {
					l.Kind = "autolink"
				}
			}
			out.Links = append(out.Links, l)
		}
		written := map[string]int{}
		for _, a := range m.links.Anchors {
			if made(a.ID) {
				continue
			}
			at := anchorAt(p, a)
			if at < 0 {
				// The reader gave it no line: where the page next writes
				// it, past the anchor of the same name before it.
				if i := strings.Index(src[written[a.ID]:], a.ID); i >= 0 {
					at = written[a.ID] + i
				} else if at = strings.Index(src, a.ID); at < 0 {
					continue
				}
			} else if at < written[a.ID] || !strings.HasPrefix(src[at:], a.ID) {
				// Placed on an anchor already listed, or on no id at all:
				// where the page next writes it as one.
				if next := nextID(src, a.ID, written[a.ID]); next >= 0 {
					at = next
				}
			}
			if strings.HasPrefix(src[at:], a.ID) {
				written[a.ID] = at + len(a.ID)
			}
			anchor := nlp.PageAnchor{Kind: "anchor", ID: a.ID, Begin: at, End: at + len(a.ID), Line: lineOf(at)}
			if a.Level > 0 {
				anchor.Kind = "heading"
			}
			if !strings.HasPrefix(src[at:], a.ID) {
				// Made, not written: the line of what it names.
				anchor.End = at + len(strings.TrimRight(src[at:p.starts[anchor.Line+1]], "\r\n"))
			}
			out.Anchors = append(out.Anchors, anchor)
		}
	}
	// An anchor a reader wrote as data, as QDoc's `\target` is.
	from := 0
	for n := range m.tree.Descendants() {
		if n.Type != html.ElementNode || n.Data != "data" || n.FirstChild == nil || !slices.Contains(strings.Fields(attrOf(n, "class")), "anchor") {
			continue
		}
		id := strings.TrimSpace(n.FirstChild.Data)
		if i := strings.Index(src[from:], id); id != "" && i >= 0 {
			at := from + i
			from = at + len(id)
			out.Anchors = append(out.Anchors, nlp.PageAnchor{Kind: "anchor", ID: id, Begin: at, End: from, Line: lineOf(at)})
		}
	}
	sort.SliceStable(out.Links, func(i, j int) bool { return out.Links[i].Begin < out.Links[j].Begin })
	return out
}

// nextID is where src next writes id as an id, at or after from: after
// the `#`, bracket or quote that says so, and not inside a longer name.
func nextID(src, id string, from int) int {
	word := func(b byte) bool {
		return b == '-' || b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
	}
	for from < len(src) {
		i := strings.Index(src[from:], id)
		if i < 0 {
			return -1
		}
		at := from + i
		from = at + 1
		if at == 0 || strings.IndexByte("#(<{\"'[=", src[at-1]) < 0 {
			continue
		}
		if end := at + len(id); end < len(src) && word(src[end]) {
			continue
		}
		return at
	}
	return -1
}

// definedLines is the lines a definition is written on, given where its
// label is: its own, and those under it that are written further in.
func definedLines(src string, label int) (int, int) {
	from := strings.LastIndexByte(src[:label], '\n') + 1
	to := len(src)
	if nl := strings.IndexByte(src[label:], '\n'); nl >= 0 {
		to = label + nl
	}
	for to < len(src) {
		next := len(src)
		if nl := strings.IndexByte(src[to+1:], '\n'); nl >= 0 {
			next = to + 1 + nl
		}
		line := src[to+1 : next]
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") || strings.TrimSpace(line) == "" {
			break
		}
		to = next
	}
	return from, to
}

// definedTarget is what a link's definition gives its label, read off the
// rest of the line the label ends on at from.
func definedTarget(src string, from int) string {
	rest, _, _ := strings.Cut(src[from:], "\n")
	fields := strings.Fields(strings.TrimLeft(rest, "]:>_} \t"))
	if len(fields) == 0 {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(fields[0], "<"), ">")
}
