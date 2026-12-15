package lint

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// pageData gathers what a script reads of the page as written from each
// value of a file, such as a notebook's Markdown cells, moved to where the
// value sits in the file: the file is one page.
type pageData struct {
	placed     []nlp.Placed
	linked     nlp.Linked
	commented  [][2]int
	directives []nlp.Directive
	found      bool
}

// take moves f's page data, found in the value text, into the file and
// clears it from f. place puts alerts reported against text where the
// value's other alerts go.
func (d *pageData) take(f *core.File, text, file string, place func([]core.Alert) []core.Alert) {
	if f.Placed == nil && f.Linked == nil && f.Commented == nil && f.Directives == nil {
		return
	}
	d.found = true
	m := newValueMap(text, file, place)

	for _, p := range f.Placed {
		p.Begin, p.End = m.offset(p.Begin), m.offset(p.End)
		if p.Counts != nil {
			lay := *p.Counts
			for _, k := range []int{nlp.LayoutLine, nlp.LayoutWidthLine, nlp.LayoutWrapLine, nlp.LayoutBlankAfterLine} {
				if n := lay.At(k); n > 0 {
					lay.Put(k, m.line(n))
				}
			}
			p.Counts = &lay
		}
		d.placed = append(d.placed, p)
	}
	if l := f.Linked; l != nil {
		for _, x := range l.Links {
			x.Begin, x.End, x.Line = m.offset(x.Begin), m.offset(x.End), m.line(x.Line+1)-1
			d.linked.Links = append(d.linked.Links, x)
		}
		for _, x := range l.Anchors {
			x.Begin, x.End, x.Line = m.offset(x.Begin), m.offset(x.End), m.line(x.Line+1)-1
			d.linked.Anchors = append(d.linked.Anchors, x)
		}
		for _, x := range l.Definitions {
			x.Begin, x.End, x.Line = m.offset(x.Begin), m.offset(x.End), m.line(x.Line+1)-1
			x.From, x.To = m.offset(x.From), m.offset(x.To)
			d.linked.Definitions = append(d.linked.Definitions, x)
		}
	}
	for _, c := range f.Commented {
		d.commented = append(d.commented, [2]int{m.offset(c[0]), m.offset(c[1])})
	}
	for _, x := range f.Directives {
		x.Begin, x.End = m.offset(x.Begin), m.offset(x.End)
		d.directives = append(d.directives, x)
	}
	f.Placed, f.Linked, f.Commented, f.Directives = nil, nil, nil, nil
}

// apply hands the gathered page data to the file's `raw` pass.
func (d *pageData) apply(f *core.File) {
	if !d.found {
		return
	}
	linked := d.linked
	f.Placed, f.Linked, f.Commented, f.Directives = d.placed, &linked, d.commented, d.directives
	f.FrontMatter = nil
}

// valueMap converts places in a value to places in the file.
type valueMap struct {
	text, file         string
	starts, fileStarts []int
	place              func([]core.Alert) []core.Alert
}

func newValueMap(text, file string, place func([]core.Alert) []core.Alert) valueMap {
	return valueMap{text: text, file: file, starts: lineStarts(text), fileStarts: lineStarts(file), place: place}
}

// at places byte b of the value as an alert there would be: its line and
// rune column in the file, both from 1.
func (m valueMap) at(b int) (int, int) {
	b = min(max(b, 0), len(m.text))
	line := max(sort.SearchInts(m.starts, b+1), 1)
	col := utf8.RuneCountInString(m.text[m.starts[line-1]:b]) + 1
	a := m.place([]core.Alert{{Line: line, Span: []int{col, col}}})
	return a[0].Line, a[0].Span[0]
}

// offset is byte b of the value as a byte of the file.
func (m valueMap) offset(b int) int {
	line, col := m.at(b)
	if line < 1 || line > len(m.fileStarts) {
		return b
	}
	start := m.fileStarts[line-1]
	rest := m.file[start:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[:nl]
	}
	for i := range rest {
		if col--; col == 0 {
			return start + i
		}
	}
	return start + len(rest)
}

// line is line n of the value, from 1, as a line of the file.
func (m valueMap) line(n int) int {
	if n < 1 || n > len(m.starts) {
		return n
	}
	line, _ := m.at(m.starts[n-1])
	return line
}
