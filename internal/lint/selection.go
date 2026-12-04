package lint

import (
	"bytes"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// markAttr names the elements a selector matched, for the walker.
//
// The rendered HTML is the one channel between the tree the selectors run on
// and the token stream the walker reads, and an attribute is what survives
// it. This one is Vale's own, so an author's classes stay theirs.
const markAttr = "data-vale-doc"

// markSelections prepares a document for rules scoped with `doc(...)`.
//
// The walker reads a token stream and never holds the tree a selector needs,
// so the tree is built here, ahead of it: each heading is wrapped with what
// follows it into a `section`, every element a selector matches is marked
// with that selector's id, and the result is rendered back to the stream the
// walker reads. The mark then reaches each block inside the element as an
// `in.<id>` part of its scope, which is what the selector's rule matches on.
//
// With `quotes`, each quotation is wrapped in a `q` as well, so that a rule
// scoped to `quote` finds it and one scoped to `~quote` leaves it out.
//
// This runs only when some rule declares a selector or asks for quotations,
// so a style with neither reads the document exactly as before.
func markSelections(raw []byte, sels []check.Selection, quotes bool) ([]byte, error) {
	doc, err := markSelectionsTree(raw, sels, quotes)
	if err != nil {
		return raw, err
	}

	var buf bytes.Buffer
	if err = html.Render(&buf, doc); err != nil {
		return raw, err
	}
	return buf.Bytes(), nil
}

// markSelectionsTree is markSelections that stops at the tree, for a reader
// that takes its tokens from it.
func markSelectionsTree(raw []byte, sels []check.Selection, quotes bool, inherit ...bool) (*html.Node, error) {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}

	wrapSections(doc)
	if slices.ContainsFunc(sels, func(s check.Selection) bool { return s.Opens }) {
		markFirstBlock(doc)
	}
	if quotes {
		wrapQuotes(doc)
	}
	// Each element is asked only about the selectors that could match it,
	// in one pass over the tree.
	var anyTag []int
	byTag := map[string][]int{}
	for i, s := range sels {
		if s.Tags == nil {
			anyTag = append(anyTag, i)
			continue
		}
		for _, tag := range s.Tags {
			if list := byTag[tag]; len(list) == 0 || list[len(list)-1] != i {
				byTag[tag] = append(list, i)
			}
		}
	}
	var visit func(n *html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			// In the selectors' own order, which is the order of the marks.
			named, a, b := byTag[n.Data], 0, 0
			for a < len(named) || b < len(anyTag) {
				var i int
				if b == len(anyTag) || a < len(named) && named[a] < anyTag[b] {
					i = named[a]
					a++
				} else {
					i = anyTag[b]
					b++
				}
				switch {
				case !sels[i].Sel.Match(n):
				case sels[i].First:
					// Where the element opens, and nothing inside it: not a
					// mark the walker carries down.
					addAttr(n, firstAttr, sels[i].ID)
				default:
					mark(n, sels[i].ID)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(doc)
	if len(inherit) > 0 && inherit[0] {
		inheritMarks(doc, "")
	}

	return doc, nil
}

// markFirstBlock marks the block the page opens with, which `:first-block`
// selects: the first element of the body that is not its front matter, or
// the heading of the section that is.
func markFirstBlock(doc *html.Node) {
	element := func(n *html.Node) *html.Node {
		for n != nil && n.Type != html.ElementNode {
			n = n.NextSibling
		}
		return n
	}
	var body *html.Node
	var find func(n *html.Node)
	find = func(n *html.Node) {
		for c := n.FirstChild; c != nil && body == nil; c = c.NextSibling {
			if c.Type == html.ElementNode && c.DataAtom == atom.Body {
				body = c
				return
			}
			if c.Type == html.ElementNode && c.DataAtom == atom.Html {
				find(c)
			}
		}
	}
	find(doc)
	if body == nil {
		return
	}
	first := element(body.FirstChild)
	if first != nil && slices.Contains(strings.Fields(attrOf(first, "class")), frontMatterClass) {
		first = element(first.NextSibling)
	}
	if first != nil && first.DataAtom == atom.Section && first.Data == "section" {
		first = element(first.FirstChild)
	}
	if first != nil {
		first.Attr = append(first.Attr, html.Attribute{Key: check.FirstBlockAttr})
	}
}

// attrOf is an element's attribute, or "".
func attrOf(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// inAttr names every selection an element is in: its own and those of the
// elements around it.
const inAttr = "data-vale-in"

// inheritMarks writes, on each element inside a selection, the selections
// it is in. The walker carries that as it descends; the reader of blocks
// as written takes each block on its own.
func inheritMarks(n *html.Node, outer string) {
	in := outer
	if n.Type == html.ElementNode {
		for _, a := range n.Attr {
			if a.Key == markAttr {
				in = strings.TrimSpace(in + " " + a.Val)
			}
		}
		if in != "" {
			n.Attr = append(n.Attr, html.Attribute{Key: inAttr, Val: in})
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		inheritMarks(c, in)
	}
}

// wrapSections encloses each heading and the siblings that follow it, up to
// the next heading of the same or a higher level, in a `section` element.
//
// Sections nest: an h3 after an h2 sits inside the h2's section. The wrapping
// is done among siblings, so a heading inside a list item or a blockquote
// sections its neighbors there and nothing outside.
func wrapSections(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			wrapSections(c)
		}
	}

	var open []*html.Node
	var levels []int

	c := n.FirstChild
	for c != nil {
		next := c.NextSibling

		if level := headingLevel(c); level > 0 {
			for len(open) > 0 && levels[len(levels)-1] >= level {
				open, levels = open[:len(open)-1], levels[:len(levels)-1]
			}

			sec := &html.Node{Type: html.ElementNode, Data: "section", DataAtom: atom.Section}
			if len(open) > 0 {
				open[len(open)-1].AppendChild(sec)
			} else {
				n.InsertBefore(sec, c)
			}

			n.RemoveChild(c)
			sec.AppendChild(c)

			open, levels = append(open, sec), append(levels, level)
		} else if len(open) > 0 {
			n.RemoveChild(c)
			open[len(open)-1].AppendChild(c)
		}

		c = next
	}
}

// headingLevel returns 1 through 6 for a heading element, and 0 otherwise.
func headingLevel(n *html.Node) int {
	if n.Type != html.ElementNode || len(n.Data) != 2 || n.Data[0] != 'h' {
		return 0
	}
	if level := int(n.Data[1] - '0'); level >= 1 && level <= 6 {
		return level
	}
	return 0
}

func mark(n *html.Node, id string) {
	addAttr(n, markAttr, id)
}

// firstAttr names the `::first-line` selections an element matched.
const firstAttr = "data-vale-first"

// addAttr adds a word to an attribute of n's, which it gives n if need be.
func addAttr(n *html.Node, key, word string) {
	for i, a := range n.Attr {
		if a.Key == key {
			n.Attr[i].Val = a.Val + " " + word
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: word})
}

// lintAbsent lints an empty block for each selection the document never
// opened, so a rule can report that the element it names is missing.
//
// The block sits on line one, which is the only place a missing section can
// be reported. Every check but a count sees nothing and says nothing.
func (l *Linter) lintAbsent(f *core.File, sels []check.Selection, seen map[string]bool) error {
	for _, s := range sels {
		if seen[s.ID] {
			continue
		}
		blk := nlp.NewLinedBlock(f.Content, "", "doc."+s.ID+f.MetaScope+f.RealExt, 0)
		if err := l.lintBlock(f, blk, len(f.Lines), 0, true); err != nil {
			return err
		}
	}
	return nil
}

// lintSelection lints a matched element as one block, for a rule whose scope
// is a `doc(...)` term alone.
//
// The block's scope is `doc` plus the id of every selector that matched the
// element, so an element two selectors both name is linted once. Its context
// is the file, as the summary's is: a match is placed by searching the file
// for it, from where the element's first block begins.
func (l *Linter) lintSelection(f *core.File, agg *aggregate) error {
	text := strings.TrimSpace(agg.text.String())
	if text == "" {
		return nil
	}

	scope := "doc." + strings.Join(agg.ids, ".") + f.MetaScope + f.RealExt
	blk := nlp.NewLinedBlock(f.Content, text, scope, agg.line)
	blk.Metrics = agg.metrics
	blk.Anchor = agg.offset

	return l.lintBlock(f, blk, len(f.Lines), 0, true)
}
