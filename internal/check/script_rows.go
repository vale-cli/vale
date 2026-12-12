package check

import (
	"strings"
	"unicode/utf8"

	"github.com/vale-cli/tengo/v2"
)

// scriptRowsName is what a script on a table reads its rows by, on the
// terms of scriptLineNames: `rows`, each line of the scope as a row.
//
//   - text: the row as written.
//   - at: where it starts in the scope, in bytes.
//   - cells: what its pipes divide it into, the space after its last
//     dropped: an escaped pipe divides nothing, and a row that opens and
//     closes with a pipe has an empty cell at each end.
//   - pipes: the column each of those pipes is shown in.
//   - gaps: how many spaces are beside each pipe, before it and then after
//     it. A pipe that opens the row has none counted before it, and one
//     that closes it none after.
const scriptRowsName = "rows"

// scriptRows fills `rows`, for a program that reads it.
func scriptRows(p *program, scope string, set map[string]tengo.Object) {
	if !p.reads(scriptRowsName) {
		return
	}
	var rows []tengo.Object
	pos := 0
	for line := range strings.SplitSeq(scope, "\n") {
		rows = append(rows, scriptRow(line, pos))
		pos += len(line) + 1
	}
	set[scriptRowsName] = &tengo.ImmutableArray{Value: rows}
}

func scriptRow(line string, at int) tengo.Object {
	// A row starts after what it is indented and quoted by.
	lead := 0
	for lead < len(line) && (line[lead] == ' ' || line[lead] == '\t' || line[lead] == '>') {
		lead++
	}
	end := len(strings.TrimRight(line, " \t"))

	var cells, pipes, gaps []tengo.Object
	col, cell := 0, 0
	for i := 0; i < len(line); {
		c, size := utf8.DecodeRuneInString(line[i:])
		switch {
		case i < lead:
		case c == '\\':
			// What a backslash escapes is the cell's, whatever it is.
			i++
			col++
			if i < len(line) {
				c, size = utf8.DecodeRuneInString(line[i:])
			} else {
				size = 0
			}
		case c == '|':
			cells = append(cells, &tengo.String{Value: line[cell:i]})
			pipes = append(pipes, &tengo.Int{Value: int64(col)})
			if i > lead {
				j := i
				for j > lead && (line[j-1] == ' ' || line[j-1] == '\t') {
					j--
				}
				gaps = append(gaps, &tengo.Int{Value: int64(i - j)})
			}
			if i+1 < end {
				j := i + 1
				for j < end && (line[j] == ' ' || line[j] == '\t') {
					j++
				}
				gaps = append(gaps, &tengo.Int{Value: int64(j - i - 1)})
			}
			cell = i + 1
		}
		if size > 0 {
			col += shownWidth(c)
		}
		i += size
	}
	cells = append(cells, &tengo.String{Value: line[cell:end]})

	return &tengo.ImmutableMap{Value: map[string]tengo.Object{
		"text":  &tengo.String{Value: line},
		"at":    &tengo.Int{Value: int64(at)},
		"cells": &tengo.ImmutableArray{Value: cells},
		"pipes": &tengo.ImmutableArray{Value: pipes},
		"gaps":  &tengo.ImmutableArray{Value: gaps},
	}}
}

// shownWidth is how many columns a character takes where a table is read
// in a fixed-width font: a CJK character or an emoji two, and a joiner
// none.
func shownWidth(c rune) int {
	switch {
	case c < 0x1100:
		return 1
	case c == 0x200B || c == 0x200D:
		return 0
	case c >= 0x1100 && c <= 0x115F, c >= 0x2E80 && c <= 0xA4CF, c >= 0xAC00 && c <= 0xD7A3,
		c >= 0xF900 && c <= 0xFAFF, c >= 0xFE30 && c <= 0xFE4F, c >= 0xFF00 && c <= 0xFF60,
		c >= 0xFFE0 && c <= 0xFFE6, c >= 0x1F300 && c <= 0x1FAFF,
		c == 0x2705, c == 0x274C, c == 0x274E, c == 0x2728, c == 0x2B50, c == 0x2B55,
		c >= 0x2753 && c <= 0x2755, c == 0x2757, c >= 0x2795 && c <= 0x2797,
		c == 0x26A1, c == 0x26D4, c == 0x231A, c == 0x231B:
		return 2
	}
	return 1
}
