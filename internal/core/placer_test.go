package core

import (
	"strings"
	"testing"
)

// A part's Raw is its line from the column on, counted in runes, whatever
// order the scalars are asked for in.
func TestPlacerCountsRunes(t *testing.T) {
	lines := []string{`{"é":"ab","ü":"cd"}`, `plain`}
	p := &placer{lines: lines}
	for _, c := range []struct {
		line, col int
		want      string
	}{
		{1, 7, `ab","ü":"cd"}`}, {1, 16, `cd"}`}, {1, 3, `é":"ab","ü":"cd"}`},
		{2, 3, `ain`}, {1, 16, `cd"}`}, {1, 99, ``}, {9, 1, ``},
	} {
		if got := p.part(scalarPos{Line: c.line, Column: c.col}, 0).Raw; got != c.want {
			t.Errorf("line %d column %d: %q, want %q", c.line, c.col, got, c.want)
		}
	}
}

func TestPlacerIsLinearOnOneLine(t *testing.T) {
	const n = 200000
	p := &placer{lines: []string{strings.Repeat("ab ", n)}}
	for i := range n {
		p.part(scalarPos{Line: 1, Column: 3*i + 1}, 0)
	}
	if p.col != 3*(n-1) {
		t.Errorf("stopped at column %d", p.col)
	}
}
