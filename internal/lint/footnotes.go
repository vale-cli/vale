package lint

import (
	"github.com/yuin/goldmark"
	gast "github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// footnotesInPlace keeps each footnote where the page defines it.
//
// Markdown's footnotes are written out after everything else, in the order
// they're referred to. Blocks are placed in the source by looking forward
// from the last one, so text out of order is placed wrongly twice over: a
// paragraph below a definition finds its words in the definition first, and
// the note, read last, finds nothing after the end of the page. A match in
// either was reported on the wrong line, or not at all. Read where it is
// written, a note is one more block in order.
type footnotesInPlace struct{}

func (footnotesInPlace) Extend(m goldmark.Markdown) {
	// After the footnote extension's own transformer (999), which is what
	// gathers the notes at the end.
	m.Parser().AddOptions(parser.WithASTTransformers(
		util.Prioritized(footnotePlacer{}, 1000),
	))
}

type footnotePlacer struct{}

func (footnotePlacer) Transform(doc *gast.Document, _ text.Reader, _ parser.Context) {
	var list gast.Node
	for c := doc.LastChild(); c != nil; c = c.PreviousSibling() {
		if c.Kind() == east.KindFootnoteList {
			list = c
			break
		}
	}
	if list == nil {
		return
	}

	for note := list.FirstChild(); note != nil; {
		next := note.NextSibling()
		if at := startOf(note); at >= 0 {
			before := list
			for c := doc.FirstChild(); c != nil && c != list; c = c.NextSibling() {
				if startOf(c) > at {
					before = c
					break
				}
			}
			list.RemoveChild(list, note)
			doc.InsertBefore(doc, before, note)
		}
		note = next
	}

	if !list.HasChildren() {
		doc.RemoveChild(doc, list)
	}
}

// startOf returns where a block's first line of text begins in the source,
// or -1 for a block that holds none.
func startOf(n gast.Node) int {
	if n.Type() == gast.TypeInline {
		return -1
	}
	if lines := n.Lines(); lines != nil && lines.Len() > 0 {
		return lines.At(0).Start
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if at := startOf(c); at >= 0 {
			return at
		}
	}
	return -1
}
