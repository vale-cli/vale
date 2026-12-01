package check

import (
	"regexp"
	"strings"

	"github.com/d5/tengo/v2"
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
// is, the fence, and what follows it.
var reScriptFence = regexp.MustCompile("^([ \t>]*)(`{3,}|~{3,})(.*)$")

// scriptLines fills the names of scriptLineNames a program reads.
func scriptLines(p *program, scope string, set map[string]tengo.Object) {
	wantLines, wantStarts := p.has("lines"), p.has("line_starts")
	wantCode, wantFences := p.has("line_code"), p.has("fences")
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
