package check

import (
	"regexp"
	"slices"
	"strings"

	"github.com/d5/tengo/v2"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// What a script is given besides `scope`, when it reads one of these names
// without declaring it. Each is the scope a line at a time, worked out
// here: a script that splits its text and follows its fences does it in an
// interpreter, on every line, and most of a script's time went there.
//
//   - lines: the scope's lines, without their line endings.
//   - line_starts: where each line starts in the scope, in bytes.
//   - line_code: for each line, 0 for text, 1 for a line inside fenced
//     code, and 2 for a fence's own line.
//   - fences: each block of fenced code, as [begin, end] in bytes, its
//     fences included.
var scriptLineNames = []string{"lines", "line_starts", "line_code", "fences"}

// reScriptFence is a line that opens or closes fenced code: how far in it
// is, after any list markers it opens with, the fence, and what follows it.
var reScriptFence = regexp.MustCompile("^([ \t>]*(?:(?:[-*+]|[0-9]{1,9}[.)])[ \t]+)*)(`{3,}|~{3,})(.*)$")

// scriptLines fills the names of scriptLineNames a program reads.
func scriptLines(p *program, scope string, set map[string]tengo.Object) {
	wantLines, wantStarts := p.reads("lines"), p.reads("line_starts")
	wantCode, wantFences := p.reads("line_code"), p.reads("fences")
	if !wantLines && !wantStarts && !wantCode && !wantFences {
		return
	}

	split := strings.Split(scope, "\n")
	var lines, starts, code, fences []tengo.Object
	if wantLines {
		lines = make([]tengo.Object, len(split))
	}
	if wantStarts {
		starts = make([]tengo.Object, len(split))
	}
	if wantCode {
		code = make([]tengo.Object, len(split))
	}

	// The fence that is open, how far in it is written, and where it
	// opened: one closes it that is as long, of the same character, with
	// nothing after it, and no further in than code would be.
	open, indent, opened := "", 0, 0
	pos := 0
	for i, line := range split {
		kind := int64(0)
		if open != "" {
			kind = 1
		}
		if strings.Contains(line, "```") || strings.Contains(line, "~~~") {
			if m := reScriptFence.FindStringSubmatch(line); m != nil {
				switch {
				case open == "":
					open, indent, opened, kind = m[2], len(m[1]), pos, 2
				case m[2][0] == open[0] && len(m[2]) >= len(open) && strings.TrimSpace(m[3]) == "" && len(m[1]) < indent+4:
					open, kind = "", 2
					if wantFences {
						fences = append(fences, byteRange(opened, pos+len(line)))
					}
				}
			}
		}
		if wantLines {
			lines[i] = &tengo.String{Value: line}
		}
		if wantStarts {
			starts[i] = &tengo.Int{Value: int64(pos)}
		}
		if wantCode {
			code[i] = scriptLineKinds[kind]
		}
		pos += len(line) + 1
	}
	// A fence nothing closes runs to the end.
	if open != "" && wantFences {
		fences = append(fences, byteRange(opened, len(scope)))
	}

	if wantLines {
		set["lines"] = &tengo.ImmutableArray{Value: lines}
	}
	if wantStarts {
		set["line_starts"] = &tengo.ImmutableArray{Value: starts}
	}
	if wantCode {
		set["line_code"] = &tengo.ImmutableArray{Value: code}
	}
	if wantFences {
		set["fences"] = &tengo.ImmutableArray{Value: fences}
	}
}

// scriptLineKinds is a line's kind as a script reads it. An Int holds
// nothing a run can change, so the three are every run's.
var scriptLineKinds = [3]tengo.Object{&tengo.Int{Value: 0}, &tengo.Int{Value: 1}, &tengo.Int{Value: 2}}

func byteRange(begin, end int) tengo.Object {
	return &tengo.ImmutableArray{Value: []tengo.Object{&tengo.Int{Value: int64(begin)}, &tengo.Int{Value: int64(end)}}}
}

// What a script on a block as written is given besides, on the same terms:
//
//   - a count of the block's, by the name a `metric` formula reads it by:
//     `indent`, `blank_before`, `heading_level`, `list_depth` and the rest.
//
//   - spans: what the block holds, each as {kind, begin, end}: its code
//     spans, links, comments, tags, math and emphasis, as a scope beside
//     `raw` names them.
//
//   - blocks: for a script on the whole page (`raw`), the page's blocks in
//     order, each as {kind, begin, end} and its counts: `kind` is the
//     element it is (`p`, `h2`, `li`, `pre`, `table`).
//
//   - links, anchors, definitions: for a script on the whole page, what
//     the page links to, the ids a link can point at, and the labels it
//     defines, each with `begin` and `end` in the scope and its `line`.
//
// `lines` is the script's own, the scope's lines, and not the count.
func scriptBlockNames() []string {
	names := append([]string{"spans", "blocks"}, scriptLinkNames...)
	for name := range layoutNames {
		if !slices.Contains(scriptLineNames, name) && name != "row" && name != "cells" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// scriptLinkNames are the names read off the page's links.
var scriptLinkNames = []string{"links", "anchors", "definitions"}

// placedAt is where a link, an anchor or a definition is, as a script
// reads it.
func placedAt(m map[string]tengo.Object, begin, end, line int) tengo.Object {
	m["begin"] = &tengo.Int{Value: int64(begin)}
	m["end"] = &tengo.Int{Value: int64(end)}
	m["line"] = &tengo.Int{Value: int64(line)}
	return &tengo.ImmutableMap{Value: m}
}

// scriptLinks is one of scriptLinkNames, from the page's links.
func scriptLinks(name string, l *nlp.Linked) tengo.Object {
	var out []tengo.Object
	str := func(s string) tengo.Object { return &tengo.String{Value: s} }
	switch {
	case l == nil:
	case name == "links":
		for _, v := range l.Links {
			out = append(out, placedAt(map[string]tengo.Object{
				"kind": str(v.Kind), "target": str(v.Target), "text": str(v.Text),
			}, v.Begin, v.End, v.Line))
		}
	case name == "anchors":
		for _, v := range l.Anchors {
			out = append(out, placedAt(map[string]tengo.Object{
				"kind": str(v.Kind), "id": str(v.ID),
			}, v.Begin, v.End, v.Line))
		}
	default:
		for _, v := range l.Definitions {
			used := tengo.FalseValue
			if v.Used {
				used = tengo.TrueValue
			}
			out = append(out, placedAt(map[string]tengo.Object{
				"kind": str(v.Kind), "label": str(v.Label), "target": str(v.Target), "used": used,
				"from": &tengo.Int{Value: int64(v.From)}, "to": &tengo.Int{Value: int64(v.To)},
			}, v.Begin, v.End, v.Line))
		}
	}
	return &tengo.ImmutableArray{Value: out}
}

// scriptBlock fills the names of scriptBlockNames a program was given.
func scriptBlock(p *program, blk nlp.Block, set map[string]tengo.Object) {
	for _, name := range p.given {
		switch {
		case name == "blocks":
			blocks := make([]tengo.Object, len(blk.Blocks))
			for i, b := range blk.Blocks {
				// Every count, so that one a block hasn't reads as 0.
				m := make(map[string]tengo.Object, len(layoutNames)+3)
				for count := range layoutNames {
					n, _ := b.Counts.Get(count)
					m[count] = &tengo.Int{Value: int64(n)}
				}
				m["kind"] = &tengo.String{Value: b.Kind}
				m["begin"] = &tengo.Int{Value: int64(b.Begin)}
				m["end"] = &tengo.Int{Value: int64(b.End)}
				blocks[i] = &tengo.ImmutableMap{Value: m}
			}
			set[name] = &tengo.ImmutableArray{Value: blocks}
		case slices.Contains(scriptLinkNames, name):
			set[name] = scriptLinks(name, blk.Links)
		case name == "spans":
			spans := make([]tengo.Object, len(blk.Inline))
			for i, in := range blk.Inline {
				spans[i] = &tengo.ImmutableMap{Value: map[string]tengo.Object{
					"kind":  &tengo.String{Value: in.Scope},
					"begin": &tengo.Int{Value: int64(in.Begin)},
					"end":   &tengo.Int{Value: int64(in.End)},
				}}
			}
			set[name] = &tengo.ImmutableArray{Value: spans}
		case layoutNames[name] && !slices.Contains(scriptLineNames, name):
			n, _ := blk.Layout.Get(name)
			set[name] = &tengo.Int{Value: int64(n)}
		}
	}
}

// lineMatch is where a match that names a line is in the scope: the whole
// of line n, from 0, or what `begin` and `end` say of it.
func lineMatch(text string, m map[string]interface{}) (int, int, bool) {
	n, ok := m["line"].(int64)
	if !ok || n < 0 {
		return 0, 0, false
	}
	start := 0
	for ; n > 0; n-- {
		next := strings.IndexByte(text[start:], '\n')
		if next < 0 {
			return 0, 0, false
		}
		start += next + 1
	}
	end := len(text)
	if next := strings.IndexByte(text[start:], '\n'); next >= 0 {
		end = start + next
	}
	begin := start
	if b, given := m["begin"].(int64); given {
		begin = start + int(b)
	}
	if e, given := m["end"].(int64); given {
		end = start + int(e)
	}
	return begin, end, begin >= start && end >= begin && end <= len(text)
}

// FenceRanges is each block of fenced code in a page as written, from
// where its opening fence starts to where its closing one ends, in bytes:
// what a script reads as `fences`.
func FenceRanges(scope string) [][2]int {
	var out [][2]int
	open, indent, opened := "", 0, 0
	pos := 0
	for line := range strings.SplitSeq(scope, "\n") {
		if strings.Contains(line, "```") || strings.Contains(line, "~~~") {
			if m := reScriptFence.FindStringSubmatch(line); m != nil {
				switch {
				case open == "":
					open, indent, opened = m[2], len(m[1]), pos
				case m[2][0] == open[0] && len(m[2]) >= len(open) && strings.TrimSpace(m[3]) == "" && len(m[1]) < indent+4:
					open = ""
					out = append(out, [2]int{opened, pos + len(line)})
				}
			}
		}
		pos += len(line) + 1
	}
	if open != "" {
		out = append(out, [2]int{opened, len(scope)})
	}
	return out
}
