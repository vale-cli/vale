package lint

import (
	"bytes"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/docscheck"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// `raw` beside a `doc(...)` term is the page's blocks as written, each its
// own source lines with their markers, fences, underlines and indentation:
// see check.RawBlock. They are built only when a rule asks for them.

// markupBlock is one block as written.
type markupBlock struct {
	kind   string // the element it is: p, h2, li, pre, table
	text   string
	table  bool   // a table, whose pipes end a cell and what is in it
	code   bool   // a block of code, which holds nothing but its text
	offset int    // where it begins in the source
	in     string // the selections it is in
	// layout counts how the block is laid out, for `metric`.
	layout *nlp.Layout
}

// An owner is a block written on some of the page's lines.
type owner struct {
	kind string // the element it is
	in   string // the selections it is in
	code bool
	// exact is a block whose reader said where it is.
	exact bool
	// fenced is code written between fences.
	fenced bool
	// frontMatter is the block of code the page's front matter is read as.
	frontMatter bool
	// heading is the block's level when it is a heading, 1 to 6.
	heading int
	// table is a table.
	table bool
}

// placed is a page's blocks as written: the source, each line's block,
// and the blocks of code.
type placed struct {
	src    string
	starts []int
	blocks []markupBlock
	// frontMatter is the page's front matter as written, where it has
	// any: no block of the page, and read by `raw & frontmatter`.
	frontMatter *markupBlock
	code        []codeSpan
	// marked is each emphasis the reader placed, by where it is in src.
	marked []nlp.Inline
	// commented is the lines, from 1, that hold nothing but a comment or
	// part of one.
	commented []bool
	owned     []*owner
	// firstAt is the `::first-line` selections that open on each line.
	firstAt map[int]string
	// itemAt is, for a line an ordered list's item opens on, which item of
	// its list it is, from 1.
	itemAt map[int]int
	// inlineAt is, for a line an item opens on, how many items open on it
	// before that one; listInlineAt the same for the line its list opens on.
	inlineAt, listInlineAt map[int]int
	// listAt is, for a line a list's item opens on, the lines its list's
	// first and second items open on; the second is 0 in a list of one.
	listAt map[int][2]int
	// lists is, for a line inside a list, how deep in lists it is, from 0,
	// and the first and last lines of the outermost list it is in.
	lists map[int][3]int
	// shapeAt is, for a line a list's item opens on, how its list is set
	// out, and which of its items this is, from 0.
	shapeAt map[int]itemShape
}

// listShape is how a list is set out: the line each of its items opens on,
// and the lines, after an item's first, that the blocks it holds open on.
// The gaps between its items are counted from these when a rule asks.
type listShape struct {
	items []int
	parts []int
	// loose and tight are the items that have a blank line above them,
	// and that have none; split is whether an item holds a block with a
	// blank line above it. -1 until counted.
	loose, tight, split int
	// aligned is whether every item's number ends in the same column.
	aligned int
	// first and last are the lines the list is written on.
	first, last int
	// nested is, for each item, whether the last thing it holds is a list.
	nested []bool
}

type itemShape struct {
	list *listShape
	nth  int
}

// codeSpan is a block of code: its lines, 1-based, and whether it is
// written between fences or indented.
type codeSpan struct {
	first, last int
	fenced      bool
	indented    bool
}

// reLineComment is an HTML comment written on one line.
var reLineComment = regexp.MustCompile(`<!--.*?-->`)

// reLineCode is a code span written on one line.
var reLineCode = regexp.MustCompile("`+[^`]*`+")

// placeBlocks returns the page's blocks as written, from the parsed
// document view. A line belongs to the innermost block written on it.
//
// Markdown's elements say which lines they are on, so its blocks are exact.
// The other formats' are placed by their text. It is called before the
// walk, which masks the lines it has read.
func placeBlocks(f *core.File, tree *html.Node) *placed {
	p := ownedLines(tree, len(f.Lines))
	if p == nil || !markdownExts[f.NormedExt] && !linedExts[f.NormedExt] {
		exact := p
		if p = claimedLines(f, tree); p == nil {
			return nil
		}
		// A reader that says where some of its blocks are, the ones it
		// shows no text for, is believed over where their neighbors were
		// found.
		if exact != nil {
			for i, o := range exact.owned {
				if o != nil {
					p.owned[i] = o
				}
			}
		}
	}
	owned := p.owned
	if markdownExts[f.NormedExt] {
		endIndentedTables(f.Lines, owned)
	}

	starts := make([]int, len(f.Lines)+1)
	for i, line := range f.Lines {
		starts[i+1] = starts[i] + len(line)
	}
	p.src, p.starts = strings.Join(f.Lines, ""), starts
	blank := func(n int) bool {
		return n >= 1 && n <= len(f.Lines) && strings.TrimRight(f.Lines[n-1], " \t\r\n") == ""
	}

	// commented is the lines that hold nothing but a comment, or part of
	// one written over several lines.
	commented := make([]bool, len(f.Lines)+2)
	open := false
	for i, line := range f.Lines {
		rest := reLineComment.ReplaceAllString(line, "")
		if open {
			end := strings.Index(rest, "-->")
			if end < 0 {
				commented[i+1] = true
				continue
			}
			rest, open = rest[end+3:], false
		}
		// A comment opens where `<!--` is written, and not in a code span.
		if start := strings.Index(rest, "<!--"); start >= 0 && strings.Contains(rest, "`") {
			start = strings.Index(reLineCode.ReplaceAllStringFunc(rest, func(s string) string { return strings.Repeat("`", len(s)) }), "<!--")
			if start >= 0 {
				rest, open = rest[:start], true
			}
		} else if start >= 0 {
			rest, open = rest[:start], true
		}
		commented[i+1] = strings.Trim(rest, "> \t\r\n") == "" && strings.TrimSpace(line) != ""
	}
	// A line is a comment too where the format's comment is all it holds.
	for _, n := range commentLines(f.NormedExt, p.src, starts) {
		commented[n] = true
	}
	p.commented = commented
	// between is a line that separates two blocks: an empty one, a
	// blockquote's `>` on its own, or a comment on its own. A reader sees
	// nothing there.
	between := func(n int) bool {
		if n < 1 || n > len(f.Lines) {
			return false
		}
		return commented[n] || strings.Trim(f.Lines[n-1], "> \t\r\n") == ""
	}

	// An empty line is between blocks wherever it is, as is a blockquote's
	// `>` with nothing after it. Only code holds its own, and a table, which
	// may set its rows apart with one.
	skip := make([]bool, len(f.Lines)+2)
	for n := 1; n <= len(f.Lines); n++ {
		if o := owned[n]; o != nil && (o.code || o.table) {
			continue
		}
		if blank(n) {
			owned[n] = nil
		} else if line := f.Lines[n-1]; strings.Contains(line, ">") && strings.Trim(line, "> \t\r\n") == "" {
			owned[n], skip[n] = nil, true
		}
	}

	// Front matter the parser never saw is nobody's lines: it ends at the
	// line that closes it.
	frontMatterStart, frontMatterEnd := 1, 0
	if len(f.Lines) > 0 {
		if closer, ok := frontMatterClosers[strings.TrimSpace(f.Lines[0])]; ok {
			for n := 2; n <= len(f.Lines) && owned[n] == nil; n++ {
				line := strings.TrimRight(f.Lines[n-1], " \t\r\n")
				if closer != "}" {
					line = strings.TrimSpace(line)
				}
				if line == closer {
					frontMatterEnd = n
					break
				}
			}
		}
	}
	if frontMatterEnd == 0 {
		frontMatterStart, frontMatterEnd = headerLines(f.NormedExt, f.Lines)
	}

	if frontMatterEnd > 0 {
		// How it is laid out is what follows it: the empty lines under
		// it, and whether anything is written after those.
		after := 0
		for n := frontMatterEnd + 1; n <= len(f.Lines) && strings.TrimRight(f.Lines[n-1], "\r\n") == ""; n++ {
			after++
		}
		lay := &nlp.Layout{}
		lay.Put(nlp.LayoutLine, frontMatterStart)
		lay.Put(nlp.LayoutLines, frontMatterEnd-frontMatterStart+1)
		lay.Put(nlp.LayoutFirst, btoi(frontMatterStart == 1))
		lay.Put(nlp.LayoutBlankAfter, after)
		lay.Put(nlp.LayoutBlankAfterLine, frontMatterEnd)
		lay.Put(nlp.LayoutLast, btoi(frontMatterEnd+after >= len(f.Lines)))
		p.frontMatter = &markupBlock{
			text:   strings.TrimRight(strings.Join(f.Lines[frontMatterStart-1:frontMatterEnd], ""), "\r\n"),
			offset: starts[frontMatterStart-1],
			layout: lay,
		}
	}

	frontMatterLines := 0
	if frontMatterEnd > 0 {
		frontMatterLines = frontMatterEnd - frontMatterStart + 1
	}

	slice := func(first, last int, in string) markupBlock {
		text := strings.Join(f.Lines[first-1:last], "")
		if ids := p.firstAt[first]; ids != "" {
			in = strings.TrimSpace(in + " " + ids)
		}
		mb := markupBlock{text: strings.TrimRight(text, "\r\n"), offset: starts[first-1], in: in}

		before, after, comments := 0, 0, 0
		for between(first - 1 - before) {
			if commented[first-1-before] {
				comments++
			}
			before++
		}
		for between(last + 1 + after) {
			after++
		}
		// width is the longest line, and wrap the furthest along a line
		// that its last word starts: a line that could have been broken
		// before a limit and wasn't.
		width, widthAt, wrap, wrapAt := 0, first, 0, first
		for i, line := range f.Lines[first-1 : last] {
			line = strings.TrimRight(line, "\r\n")
			if n := nlp.StrLen(line); n > width {
				width, widthAt = n, first+i
			}
			if sp := strings.LastIndexAny(line, " \t"); sp >= 0 {
				col := nlp.StrLen(line[:sp]) + 2
				if sp == len(line)-1 {
					// No word follows the last space.
					col = nlp.StrLen(line)
				}
				if col > wrap {
					wrap, wrapAt = col, first+i
				}
			}
		}
		head := f.Lines[first-1]
		listIndent, listStart, listSecond := 0, -1, -1
		if at, ok := p.listAt[first]; ok {
			opener := f.Lines[at[0]-1]
			listIndent = indentAfter(opener, p.listInlineAt[first])
			listStart = leadingNumber(opener)
			if at[1] > 0 {
				listSecond = leadingNumber(f.Lines[at[1]-1])
			}
		}
		// How the list this item is in is set out: which item it is, and
		// how many of the items after the first have a blank line above
		// them, how many have none, and whether any item holds a block
		// with a blank line above it.
		listItem, listLoose, listTight, listSplit, listAligned, listSingle, listAfterList := 0, 0, 0, 0, 0, 0, 0
		if at, ok := p.shapeAt[first]; ok {
			shape := at.list
			if shape.loose < 0 {
				shape.loose = 0
				for i, line := range shape.items[1:] {
					// Past what only closes the item above: `</li>`.
					above := line - 1
					for above > shape.first && reListOnly.MatchString(f.Lines[above-1]) {
						above--
					}
					switch {
					case !between(above):
						shape.tight++
					case !shape.nested[i]:
						// The blank line under a list an item ends with is
						// the list's, and says nothing of this one.
						shape.loose++
					}
				}
				for _, line := range shape.parts {
					if between(line - 1) {
						shape.split = 1
					}
				}
				shape.aligned = 1
				for _, line := range shape.items {
					if numberEnd(f.Lines[line-1]) != numberEnd(f.Lines[shape.items[0]-1]) {
						shape.aligned = 0
					}
				}
			}
			listItem, listLoose, listTight, listSplit = at.nth+1, shape.loose, shape.tight, shape.split
			listAfterList = btoi(at.nth > 0 && shape.nested[at.nth-1])
			listAligned = shape.aligned
			// Every item on a line of its own, and nothing between them.
			// In a quotation, the `>` line under a list is the list's.
			listSingle = btoi(shape.first > 0 && shape.last-shape.first+1 == len(shape.items) && !skip[shape.last+1])
		}
		listDepth, listBegin, listEnd := -1, 0, 0
		if in, ok := p.lists[first]; ok {
			listDepth, listBegin, listEnd = in[0], btoi(first == in[1]), btoi(last == in[2])
		}
		lay := &nlp.Layout{}
		mb.layout = lay
		lay.Put(nlp.LayoutLine, first)
		lay.Put(nlp.LayoutLines, last-first+1)
		lay.Put(nlp.LayoutWidth, width)
		lay.Put(nlp.LayoutWrap, wrap)
		lay.Put(nlp.LayoutWidthLine, widthAt)
		lay.Put(nlp.LayoutWrapLine, wrapAt)
		lay.Put(nlp.LayoutItem, p.itemAt[first])
		lay.Put(nlp.LayoutNumber, leadingNumber(head))
		// What the list this item is in opens with: its first item's
		// indentation and number, and its second item's number.
		lay.Put(nlp.LayoutListIndent, listIndent)
		lay.Put(nlp.LayoutListStart, listStart)
		lay.Put(nlp.LayoutListSecond, listSecond)
		// How deep in lists the block is, from 0, or -1 outside one;
		// and whether it opens or ends the outermost list it is in.
		lay.Put(nlp.LayoutListDepth, listDepth)
		lay.Put(nlp.LayoutListBegin, listBegin)
		lay.Put(nlp.LayoutListEnd, listEnd)
		lay.Put(nlp.LayoutListItem, listItem)
		lay.Put(nlp.LayoutListLoose, listLoose)
		lay.Put(nlp.LayoutListTight, listTight)
		lay.Put(nlp.LayoutListSplit, listSplit)
		// Whether every item of the list ends its number in the same
		// column, and how many digits this one's is written with.
		lay.Put(nlp.LayoutListAligned, listAligned)
		lay.Put(nlp.LayoutNumberWidth, numberWidth(head))
		// Whether each item of the list is one line, and how much
		// space follows this one's marker.
		lay.Put(nlp.LayoutListSingle, listSingle)
		lay.Put(nlp.LayoutMarkerSpace, markerSpace(head))
		// Whether the item above this one ends with a list of its own.
		lay.Put(nlp.LayoutListAfterList, listAfterList)
		// How many lines of front matter the page opens with.
		lay.Put(nlp.LayoutFrontMatter, frontMatterLines)
		lay.Put(nlp.LayoutIndent, indentAfter(head, p.inlineAt[first]))
		lay.Put(nlp.LayoutBlankBefore, before)
		lay.Put(nlp.LayoutBlankAfter, after)
		// What follows a block is reported where the block ends.
		lay.Put(nlp.LayoutBlankAfterLine, last)
		lay.Put(nlp.LayoutCommentBefore, comments)
		// Front matter is not written on the page: what follows it is first.
		// In MDX a component is what holds a block: the one right under
		// its opening tag is first, and the one right above its closing
		// tag is last.
		under, above := false, false
		if f.RealExt == ".mdx" {
			opener := strings.TrimSpace(f.Lines[max(first-2, 0)])
			under = before == 0 && first > 1 && !strings.HasSuffix(opener, "/>") && reTagOpens.MatchString(opener)
			above = after == 0 && last < len(f.Lines) && reTagCloses.MatchString(f.Lines[last])
		}
		lay.Put(nlp.LayoutFirst, btoi(under || first-before <= 1 || frontMatterEnd > 0 && first-before-1 == frontMatterEnd))
		lay.Put(nlp.LayoutLast, btoi(above || last+after >= len(f.Lines)))
		// For a rule that counts the front matter as written above it.
		lay.Put(nlp.LayoutAfterFrontMatter, btoi(frontMatterEnd > 0 && first-before-1 == frontMatterEnd))

		return mb
	}

	var blocks []markupBlock
	prevHeading := 0
	above := map[string]int{}
	var beside [7]map[string]int
	for l := range beside {
		beside[l] = map[string]int{}
	}
	for first := 1; first <= len(f.Lines); {
		o := owned[first]
		if skip[first] {
			first++
			continue
		}
		if o == nil && blank(first) {
			// A run of more than one empty line is a block of its own: the
			// gap, for a rule about how wide it is. The empty lines under
			// front matter are not on the page.
			last := first
			for owned[last+1] == nil && blank(last+1) {
				last++
			}
			above := owned[first-1]
			if last > first && (above == nil || !above.frontMatter) && (frontMatterEnd == 0 || first-1 != frontMatterEnd) {
				blocks = append(blocks, markupBlock{
					text:   strings.Join(f.Lines[first-1:last], ""),
					offset: starts[first-1],
				})
			}
			first = last + 1
			continue
		}
		if o == nil && first >= frontMatterStart && first <= frontMatterEnd {
			// Front matter is not written on the page.
			first = frontMatterEnd + 1
			continue
		}
		last := first
		for last < len(f.Lines) && owned[last+1] == o && !skip[last+1] &&
			(o != nil || strings.TrimRight(f.Lines[last], "\r\n") != "") {
			last++
		}
		in := ""
		if o != nil {
			in = o.in
			if o.code {
				// Code Markdown places with no fence is indented.
				p.code = append(p.code, codeSpan{first: first, last: last, fenced: o.fenced, indented: o.exact && !o.fenced && markdownExts[f.NormedExt]})
			}
		}
		mb := slice(first, last, in)
		if o != nil {
			mb.kind = o.kind
		}
		mb.table = o != nil && o.table
		mb.code = o != nil && o.code
		if o != nil && o.heading > 0 {
			// A heading's level, and the level of the heading before it
			// on the page: 0 for the page's first.
			mb.layout.Put(nlp.LayoutHeadingLevel, o.heading)
			mb.layout.Put(nlp.LayoutHeadingPrev, prevHeading)
			prevHeading = o.heading

			// How many headings above it say the same: on the page, and
			// among the ones beside it under the same heading.
			said := headingText(mb.text, f.NormedExt)
			for l := o.heading + 1; l <= 6; l++ {
				beside[l] = map[string]int{}
			}
			mb.layout.Put(nlp.LayoutHeadingSeen, above[said])
			mb.layout.Put(nlp.LayoutHeadingSeenBeside, beside[o.heading][said])
			above[said]++
			beside[o.heading][said]++
		}
		if o != nil && o.fenced {
			// Whether a fence is closed by a line of its own: one left open
			// runs to the end of what holds it.
			mb.layout.Put(nlp.LayoutFenceClosed, btoi(last > first && reFenceMark.MatchString(strings.TrimRight(f.Lines[last-1], "\r\n"))))
		} else if closer := codeClosers[f.NormedExt]; o != nil && o.code && closer != nil {
			// The same of a format that closes code its own way.
			mb.layout.Put(nlp.LayoutFenceClosed, btoi(last > first && closer.MatchString(strings.TrimRight(f.Lines[last-1], "\r\n"))))
		}
		blocks = append(blocks, mb)
		first = last + 1
	}
	p.blocks = blocks
	return p
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ownedLines returns, for each line (1-based), the innermost element
// written on it, or nil when no element says where it is.
func ownedLines(tree *html.Node, n int) *placed {
	p := &placed{owned: make([]*owner, n+2), firstAt: map[int]string{}, itemAt: map[int]int{}, inlineAt: map[int]int{}, listInlineAt: map[int]int{}, listAt: map[int][2]int{}, lists: map[int][3]int{}, shapeAt: map[int]itemShape{}}
	found := false

	// Elements are visited outermost first, so the last to claim a line is
	// the innermost on it.
	// depth is how deep in lists an element is, and nested the same without
	// regard to quotations: what the outermost list is counted by.
	depth, nested, top := -1, -1, [2]int{}
	var visit func(node *html.Node)
	visit = func(node *html.Node) {
		isList := node.Type == html.ElementNode && (node.Data == "ul" || node.Data == "ol")
		if isList {
			depth++
			nested++
			defer func() { depth--; nested-- }()
		}
		if node.Type == html.ElementNode && node.Data == "blockquote" {
			// A list in a quotation is as deep as it is in the quotation.
			outer := depth
			depth = -1
			defer func() { depth = outer }()
		}
		if node.Type == html.ElementNode && len(node.Attr) > 0 && (node.Data == "em" || node.Data == "strong") {
			from, to, _ := strings.Cut(getAttribute(html.Token{Attr: node.Attr}, atAttr), "-")
			a, errA := strconv.Atoi(from)
			b, errB := strconv.Atoi(to)
			if errA == nil && errB == nil && b > a {
				kind := "emphasis"
				if node.Data == "strong" {
					kind = "strong"
				}
				p.marked = append(p.marked, nlp.Inline{Scope: kind, Begin: a, End: b})
			}
		}
		if node.Type == html.ElementNode && len(node.Attr) > 0 {
			tok := html.Token{Attr: node.Attr}
			first, last, ok := strings.Cut(getAttribute(tok, srcAttr), "-")
			a, errA := strconv.Atoi(first)
			b, errB := strconv.Atoi(last)
			if ok && errA == nil && errB == nil && a >= 1 && b <= n && b >= a {
				if isList && nested == 0 {
					// From its first item to its last: a format may write a
					// list between lines of its own.
					top = [2]int{a, b}
					if first := firstItem(node); first != nil {
						if from, _, placed := writtenOn(first, n); placed {
							top[0] = from
						}
					}
					for item := node.LastChild; item != nil; item = item.PrevSibling {
						if item.Type == html.ElementNode && item.Data == "li" {
							if _, to, placed := writtenOn(item, n); placed {
								top[1] = to
							}
							break
						}
					}
				}
				if nested >= 0 {
					for i := a; i <= b; i++ {
						p.lists[i] = [3]int{depth, top[0], top[1]}
					}
				}
				if ids := getAttribute(tok, firstAttr); ids != "" {
					p.firstAt[a] = strings.TrimSpace(p.firstAt[a] + " " + ids)
				}
				o := &owner{kind: node.Data, in: getAttribute(tok, inAttr), code: node.Data == "pre", exact: true}
				if len(node.Data) == 2 && node.Data[0] == 'h' && node.Data[1] >= '1' && node.Data[1] <= '6' {
					o.heading = int(node.Data[1] - '0')
				}
				o.frontMatter = o.code && a <= 2
				o.table = node.Data == "table"
				o.fenced = slices.Contains(strings.Fields(getAttribute(tok, "class")), fencedClass)
				for i := a; i <= b; i++ {
					p.owned[i] = o
				}
				if node.Data == "li" && node.Parent != nil {
					var opens [2]int
					seen := 0
					for sib := node.Parent.FirstChild; sib != nil && seen < 2; sib = sib.NextSibling {
						if sib.Type != html.ElementNode || sib.Data != "li" {
							continue
						}
						from, _, _ := strings.Cut(getAttribute(html.Token{Attr: sib.Attr}, srcAttr), "-")
						if line, err := strconv.Atoi(from); err == nil && line >= 1 && line <= n {
							opens[seen] = line
						}
						seen++
					}
					// An item written after another's marker, as in `- - x`,
					// is as far in as its own marker.
					if k := opensBefore(node, a); k > 0 {
						p.inlineAt[a] = k
					}
					if first := firstItem(node.Parent); opens[0] > 0 && first != nil {
						if k := opensBefore(first, opens[0]); k > 0 {
							p.listInlineAt[a] = k
						}
					}
					if opens[0] > 0 {
						p.listAt[a] = opens
					}
				}
				if node.Data == "li" && node.Parent != nil && node.Parent.Data == "ol" {
					nth := 1
					for sib := node.PrevSibling; sib != nil; sib = sib.PrevSibling {
						if sib.Type == html.ElementNode && sib.Data == "li" {
							nth++
						}
					}
					p.itemAt[a] = nth
				}
				found = true
			}
		}
		if isList {
			// The list's items, and the blocks each one holds below its
			// first line: only what is written straight inside it, so a
			// list nested in an item is one block of that item.
			shape := &listShape{loose: -1}
			shape.first, shape.last, _ = writtenOn(node, n)
			// From its first item to its last: a format may write a list
			// between lines of its own.
			if first := firstItem(node); first != nil {
				if from, _, placed := writtenOn(first, n); placed {
					shape.first = from
				}
			}
			for item := node.LastChild; item != nil; item = item.PrevSibling {
				if item.Type == html.ElementNode && item.Data == "li" {
					if _, to, placed := writtenOn(item, n); placed {
						shape.last = to
					}
					break
				}
			}
			for item := node.FirstChild; item != nil; item = item.NextSibling {
				at, _, ok := writtenOn(item, n)
				if !ok || item.Data != "li" {
					continue
				}
				p.shapeAt[at] = itemShape{list: shape, nth: len(shape.items)}
				shape.items = append(shape.items, at)
				ends := false
				for part := item.LastChild; part != nil; part = part.PrevSibling {
					if part.Type == html.ElementNode {
						ends = part.Data == "ul" || part.Data == "ol"
						break
					}
				}
				shape.nested = append(shape.nested, ends)
				for part := item.FirstChild; part != nil; part = part.NextSibling {
					if from, _, placed := writtenOn(part, n); placed && from > at {
						shape.parts = append(shape.parts, from)
					}
				}
			}
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(tree)

	if !found {
		return nil
	}
	return p
}

// writtenOn is the lines an element says it was written on.
func writtenOn(node *html.Node, n int) (int, int, bool) {
	if node.Type != html.ElementNode || len(node.Attr) == 0 {
		return 0, 0, false
	}
	first, last, ok := strings.Cut(getAttribute(html.Token{Attr: node.Attr}, srcAttr), "-")
	a, errA := strconv.Atoi(first)
	b, errB := strconv.Atoi(last)
	if !ok || errA != nil || errB != nil || a < 1 || b > n || b < a {
		return 0, 0, false
	}
	return a, b, true
}

var (
	reFirstAttr = regexp.MustCompile(firstAttr + `="([^"]*)"`)
	reInAttr    = regexp.MustCompile(inAttr + `="([^"]*)"`)
)

// claimedLines is ownedLines for a format whose reader doesn't say where
// its blocks are. They are placed by their text, outermost first, and what
// is written inside one (a list's items, the code in an item) is placed
// inside its lines the same way.
func claimedLines(f *core.File, tree *html.Node) *placed {
	var raw bytes.Buffer
	if err := html.Render(&raw, tree); err != nil {
		return nil
	}
	p := &placed{owned: make([]*owner, len(f.Lines)+2), firstAt: map[int]string{}, itemAt: map[int]int{}, inlineAt: map[int]int{}, listInlineAt: map[int]int{}, listAt: map[int][2]int{}, lists: map[int][3]int{}, shapeAt: map[int]itemShape{}}

	// open is the lists the blocks being claimed are in, outermost first:
	// how each is set out, whether it is numbered, and the lines of the
	// outermost one's items.
	type openList struct {
		shape   *listShape
		ordered bool
		top     [2]int
	}
	var open []*openList

	var claim func(blocks []core.Block, base, depth int, within string)
	claim = func(blocks []core.Block, base, depth int, within string) {
		for _, b := range blocks {
			first, last := base+b.Start, base+b.End
			if len(b.Children) > 0 {
				// A container is its blocks; its own lines are delimiters.
				claim(b.Children, base, depth, within)
				continue
			}
			if first < 1 || last > len(f.Lines) || last < first || (b.HTML == "" && depth == 0) {
				continue
			}
			if b.Kind == "raw" && depth > 0 {
				// Lines nothing inside was written on stay the block's own.
				continue
			}
			// Text with no element of its own (an item's first line) is in
			// whatever the block around it is in.
			o := &owner{kind: b.Kind, in: within, code: b.Kind == "code"}
			if b.Kind == "heading" && b.Level >= 1 && b.Level <= 6 {
				o.heading = b.Level
			}
			o.table = b.Kind == "table"
			tagEnd := -1
			if strings.HasPrefix(b.HTML, "<") {
				tagEnd = strings.IndexByte(b.HTML, '>')
			}
			if tagEnd > 0 {
				if m := reInAttr.FindStringSubmatch(b.HTML[:tagEnd]); m != nil {
					o.in = m[1]
				}
				if m := reFirstAttr.FindStringSubmatch(b.HTML[:tagEnd]); m != nil {
					p.firstAt[first] = strings.TrimSpace(p.firstAt[first] + " " + m[1])
				}
			}
			if b.Kind == "code" {
				first = withDirective(f.Lines, p.owned, first)
			}
			for i := first; i <= last; i++ {
				p.owned[i] = o
			}
			var held []core.Block
			inner := innerBlocks(b.HTML, tagEnd)
			// A table is one block, as Markdown's is: its cells are not.
			if inner != "" && depth < 8 && b.Kind != "table" {
				held = docscheck.Inside([]byte(inner), f.Lines[first-1:last])
			}
			list := b.Kind == "list" && (strings.HasPrefix(b.HTML, "<ul") || strings.HasPrefix(b.HTML, "<ol"))
			if list {
				// A list is its items, wherever its own lines begin and end:
				// a format may write it between lines of its own.
				// A line that only opens or closes the list, or closes the
				// item above, is not an item's: `<ul>`, `</li>`.
				for k := range held {
					if held[k].Kind != "item" {
						continue
					}
					for held[k].End > held[k].Start && reListOnly.MatchString(f.Lines[first-2+held[k].Start]) {
						held[k].Start++
					}
					if at := first - 1 + held[k].End; at == last && held[k].End > held[k].Start && reListOnly.MatchString(f.Lines[last-1]) {
						held[k].End--
					}
				}
				shape := &listShape{loose: -1, first: first, last: last}
				end := 0
				for _, it := range held {
					if it.Kind == "item" {
						shape.items = append(shape.items, first-1+it.Start)
						end = first - 1 + it.End
					}
				}
				if len(shape.items) > 0 {
					shape.first, shape.last = shape.items[0], end
				}
				shape.nested = make([]bool, len(shape.items))
				if len(shape.items) > 0 {
					top := [2]int{shape.items[0], end}
					if len(open) > 0 {
						top = open[0].top
					}
					for i := first; i <= last; i++ {
						p.lists[i] = [3]int{len(open), top[0], top[1]}
					}
					open = append(open, &openList{shape: shape, ordered: strings.HasPrefix(b.HTML, "<ol"), top: top})
				} else {
					list = false
				}
			}
			if b.Kind == "item" && len(open) > 0 {
				in := open[len(open)-1]
				if nth := slices.Index(in.shape.items, first); nth >= 0 {
					at := [2]int{in.shape.items[0], 0}
					if len(in.shape.items) > 1 {
						at[1] = in.shape.items[1]
					}
					p.listAt[first] = at
					p.shapeAt[first] = itemShape{list: in.shape, nth: nth}
					if in.ordered {
						p.itemAt[first] = nth + 1
					}
					// What the item holds below its first line, and whether
					// it ends with a list.
					for _, part := range held {
						if part.Kind != "raw" && first-1+part.Start > first {
							in.shape.parts = append(in.shape.parts, first-1+part.Start)
						}
					}
					for k := len(held) - 1; k >= 0; k-- {
						if held[k].Kind != "raw" {
							in.shape.nested[nth] = held[k].Kind == "list"
							break
						}
					}
				}
			}
			if len(held) > 0 {
				claim(held, first-1, depth+1, o.in)
			}
			if list {
				open = open[:len(open)-1]
			}
		}
	}
	claim(docscheck.Blocks(raw.Bytes(), f.Lines, f.NormedExt), 0, 0, "")
	return p
}

// headerForms are the lines a format's front matter is written in, from
// the top of the page: AsciiDoc's attribute entries (under its title),
// reStructuredText's fields, Org's keywords, and the rules a Typst page
// sets before it begins.
var headerForms = map[string]*regexp.Regexp{
	".adoc": regexp.MustCompile(`^:!?[\w-]+!?:`),
	".rst":  regexp.MustCompile(`^:[\w -]+:`),
	".org":  regexp.MustCompile(`(?i)^#\+\w+:`),
	".typ":  regexp.MustCompile(`^#(?:set|show|import|let)\b`),
}

// frontMatterClosers is the line that closes front matter, by the line that
// opens it. A bare JSON object closes with a brace at the start of a line.
var frontMatterClosers = map[string]string{
	"---": "---", "---yaml": "---", "---toml": "---", "---json": "---",
	"+++": "+++", ";;;": ";;;", "{": "}",
}

// headerLines is where a page's front matter is written, other than
// between `---` lines, from the first line to the last; 0 for the last
// when there is none.
func headerLines(ext string, lines []string) (int, int) {
	// LaTeX's is its preamble, and an HTML page's its head.
	if closer := map[string]string{".tex": `\begin{document}`, ".html": "</head>"}[ext]; closer != "" {
		for n, line := range lines {
			if strings.Contains(line, closer) {
				return 1, n + 1
			}
		}
		return 1, 0
	}
	re := headerForms[ext]
	if re == nil || len(lines) == 0 {
		return 1, 0
	}
	start := 1
	if ext == ".adoc" && strings.HasPrefix(lines[0], "= ") {
		// The title is a heading; the entries are under it.
		start = 2
	}
	end := start - 1
	for end < len(lines) && re.MatchString(lines[end]) {
		end++
	}
	if end < start {
		return 1, 0
	}
	return start, end
}

// reListOnly is a line that opens or closes a list, or closes an item, and
// holds nothing else.
var reListOnly = regexp.MustCompile(`^\s*(?:</?[uo]l\b[^>]*>|</li\s*>|\\(?:begin|end)\{(?:itemize|enumerate|description)\}(?:\[[^\]]*\])?|\\list\b.*|\\endlist)\s*$`)

// codeClosers are the lines a block of code is closed by, in the formats
// that close it with a line of its own and not with a fence.
var codeClosers = map[string]*regexp.Regexp{
	".adoc": regexp.MustCompile(`^(?:-{4,}|\.{4,}|\+{4,})\s*$`),
	".org":  regexp.MustCompile(`(?i)^\s*#\+end_\w+`),
	".tex":  regexp.MustCompile(`\\end\{[^}]*\}\s*$`),
	".typ":  regexp.MustCompile("^\\s*`{3,}\\s*$"),
	".html": regexp.MustCompile(`(?i)</pre>\s*$`),
	".qdoc": regexp.MustCompile(`^\s*\\end\w*\s*$`),
}

// commentLines are the lines of src that hold nothing but a comment as the
// format writes one, other than Markdown's `<!-- -->`.
func commentLines(ext, src string, starts []int) []int {
	var forms []spanForm
	for _, f := range append(spanForms[ext], dialectForms[ext]...) {
		if f.scope == "comment" {
			forms = append(forms, f)
		}
	}
	if len(forms) == 0 {
		return nil
	}
	covered := make([]bool, len(src))
	for _, in := range readForms(forms, src, nil) {
		for i := in.Begin; i < in.End; i++ {
			covered[i] = true
		}
	}
	var lines []int
	for n := 1; n < len(starts); n++ {
		line, all := src[starts[n-1]:starts[n]], strings.TrimSpace(src[starts[n-1]:starts[n]]) != ""
		for i := range len(line) {
			if !covered[starts[n-1]+i] && !strings.ContainsRune(" \t\r\n", rune(line[i])) {
				all = false
				break
			}
		}
		if all {
			lines = append(lines, n)
		}
	}
	return lines
}

// reDirective opens a block of code in reStructuredText: `.. code-block:: sh`.
var reDirective = regexp.MustCompile(`^\s*\.\. [\w-]+::`)

// withDirective returns the line a code block opens on, counting the
// directive written above its text: the converter shows the text alone.
func withDirective(lines []string, owned []*owner, first int) int {
	at := first - 1
	for at >= 1 && owned[at] == nil && strings.TrimSpace(lines[at-1]) == "" {
		at--
	}
	if at >= 1 && owned[at] == nil && reDirective.MatchString(lines[at-1]) {
		return at
	}
	return first
}

// reNestedBlock is an element that opens a block inside another.
var reNestedBlock = regexp.MustCompile(`<(pre|li|ul|ol|dl|blockquote|table|p|h[1-6]|hr)[\s>/]`)

// innerBlocks returns what is inside a block's outer element, when that
// holds blocks of its own; open is where the outer element's tag ends.
func innerBlocks(outer string, open int) string {
	if open <= 0 {
		return ""
	}
	end := strings.LastIndex(outer, "</")
	if end <= open {
		return ""
	}
	inner := outer[open+1 : end]
	if !reNestedBlock.MatchString(inner) {
		return ""
	}
	return inner
}

// headingText is what a heading says, as written: without its `#`s or its
// underline, and with one space wherever it has several.
func headingText(block, ext string) string {
	switch ext {
	case ".rst":
		// The lines between the adornments.
		var kept []string
		for _, l := range strings.Split(block, "\n") {
			if t := strings.TrimSpace(l); t != "" && !isAdornment(t) {
				kept = append(kept, t)
			}
		}
		return strings.Join(strings.Fields(strings.Join(kept, " ")), " ")
	case ".adoc":
		// Past the lines above it: an anchor, its attributes.
		for _, l := range strings.Split(block, "\n") {
			if m := reAdocTitle.FindStringSubmatch(l); m != nil {
				return strings.Join(strings.Fields(m[1]), " ")
			}
		}
	}
	line, rest, _ := strings.Cut(block, "\n")
	line = strings.TrimLeft(line, " \t>")
	if strings.HasPrefix(line, "#") {
		line = strings.TrimRight(strings.TrimLeft(line, "#"), " \t")
		// Closing `#`s are set off by a space: `C#` ends in its own.
		if open := strings.TrimRight(line, "#"); open == "" || strings.HasSuffix(open, " ") || strings.HasSuffix(open, "\t") {
			line = open
		}
	} else if rest != "" {
		// Underlined: every line but the last is its text.
		lines := strings.Split(block, "\n")
		line = strings.Join(lines[:len(lines)-1], " ")
	}
	return strings.Join(strings.Fields(line), " ")
}

// reTagOpens is a line that ends a component's opening tag and nothing
// more, and reTagCloses one that is its closing tag.
var (
	reTagOpens  = regexp.MustCompile(`^[ \t>]*(?:<(?:[A-Za-z][\w.:-]*(?:\s[^<>]*)?)?|[^<>]*[^<>/\s])>\s*$`)
	reTagCloses = regexp.MustCompile(`^[ \t>]*</(?:[A-Za-z][\w.:-]*)?\s*>\s*$`)
)

// reAdocTitle is an AsciiDoc section title on one line.
var reAdocTitle = regexp.MustCompile(`^(?:=+|#+)[ \t]+(.*)$`)

// isAdornment is whether a line is one mark repeated, as reStructuredText
// writes over and under a title.
func isAdornment(line string) bool {
	if len(line) < 2 || isWordByte(line[0]) {
		return false
	}
	return strings.Trim(line, line[:1]) == ""
}

// indentOf is how far a line's text is indented. In a quotation it is
// counted from the `>`, less the one space that follows a marker.
func indentOf(line string) int {
	rest := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(rest, ">") {
		return len(line) - len(rest)
	}
	for strings.HasPrefix(rest, ">") {
		rest = strings.TrimPrefix(strings.TrimPrefix(rest, ">"), " ")
		if next := strings.TrimLeft(rest, " \t"); strings.HasPrefix(next, ">") {
			rest = next
		}
	}
	return len(rest) - len(strings.TrimLeft(rest, " \t"))
}

// reMarker is a list marker a line opens with, and the space after it.
var reMarker = regexp.MustCompile(`^[ \t]*(?:` + itemMarkers + `)[ \t]+`)

// itemMarkers are the ways an item is opened: Markdown's and Org's `-`, `*`,
// `+`, `1.` and `1)`; AsciiDoc's `**` and `..`; reStructuredText's `#.`
// and `(1)`; LaTeX's `\item` and QDoc's `\li`.
const itemMarkers = `[-*+]|[0-9]{1,9}[.)]|\*{2,5}|\.{1,5}|#\.|\([0-9]{1,9}\)|\\item\b(?:\[[^\]]*\])?|\\li\b`

// indentAfter is how far in a line's text is once k list markers have
// been read off it: where an item written after another's marker starts.
func indentAfter(line string, k int) int {
	at := 0
	for ; k > 0; k-- {
		m := reMarker.FindString(line[at:])
		if m == "" {
			return indentOf(line)
		}
		at += len(m)
	}
	if at == 0 {
		return indentOf(line)
	}
	return at
}

// opensBefore is how many items open on a line before this one does: the
// items it is inside that start on the line it starts on.
func opensBefore(item *html.Node, line int) int {
	k := 0
	for up := item.Parent; up != nil; up = up.Parent {
		if up.Type != html.ElementNode || up.Data != "li" {
			continue
		}
		from, _, _ := strings.Cut(getAttribute(html.Token{Attr: up.Attr}, srcAttr), "-")
		if at, err := strconv.Atoi(from); err != nil || at != line {
			break
		}
		k++
	}
	return k
}

// firstItem is a list's first item.
func firstItem(list *html.Node) *html.Node {
	for c := list.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "li" {
			return c
		}
	}
	return nil
}

// reLeadingNumber is the number a line opens with, after its indentation
// and any quote markers.
var reLeadingNumber = regexp.MustCompile(`^[ \t>]*\(?(\d+)`)

// numberEnd is the column the number a line opens with ends in, and
// numberWidth how many digits it is written with: 0 when it opens with none.
func numberEnd(line string) int {
	return len(reLeadingNumber.FindString(line))
}

func numberWidth(line string) int {
	if m := reLeadingNumber.FindStringSubmatch(line); m != nil {
		return len(m[1])
	}
	return 0
}

// reMarkerSpace is the space after the list marker a line opens with.
var reMarkerSpace = regexp.MustCompile(`^[ \t>]*(?:` + itemMarkers + `)([ \t]+)\S`)

// markerSpace is how many characters of space follow the list marker a
// line opens with: 0 when it opens with none, or nothing follows it.
func markerSpace(line string) int {
	if m := reMarkerSpace.FindStringSubmatch(line); m != nil {
		return len(m[1])
	}
	return 0
}

// leadingNumber is the number a line opens with, after its indentation and
// any quote markers: an ordered list item's. -1 when it opens with none.
func leadingNumber(line string) int {
	line = strings.TrimPrefix(strings.TrimLeft(line, " \t>"), "(")
	end := 0
	for end < len(line) && end < 9 && line[end] >= '0' && line[end] <= '9' {
		end++
	}
	if end == 0 || end >= len(line) || (line[end] != '.' && line[end] != ')') {
		return -1
	}
	n, _ := strconv.Atoi(line[:end])
	return n
}

// summary is the page's blocks for a rule on the whole page. A block
// that is nothing but comments is a `comment` there, and one that is
// nothing but directives a `directive`.
func (p *placed) summary(ext string) []nlp.Placed {
	comments := p.comments(ext)
	var directives [][2]int
	for _, d := range p.directives(ext) {
		directives = append(directives, [2]int{d.Begin, d.End})
	}
	out := make([]nlp.Placed, len(p.blocks))
	for i, b := range p.blocks {
		kind := b.kind
		switch kind {
		case "", "p", "paragraph", "text":
			if !b.code && whollyIn(p.src, b.offset, b.offset+len(b.text), comments) {
				kind = "comment"
			} else if !b.code && whollyIn(p.src, b.offset, b.offset+len(b.text), directives) {
				kind = "directive"
			}
		}
		out[i] = nlp.Placed{Kind: kind, Begin: b.offset, End: b.offset + len(b.text), Counts: b.layout}
	}
	return out
}

// whollyIn says whether src from begin to end is ranges and the space
// between them, and has one. ranges are in order.
func whollyIn(src string, begin, end int, ranges [][2]int) bool {
	at, found := begin, false
	for i := sort.Search(len(ranges), func(k int) bool { return ranges[k][1] > begin }); i < len(ranges) && ranges[i][0] < end; i++ {
		if strings.TrimSpace(src[at:max(at, ranges[i][0])]) != "" {
			return false
		}
		at, found = max(at, ranges[i][1]), true
	}
	return found && strings.TrimSpace(src[min(at, end):end]) == ""
}

// comments is where the page's comments are written, outside its code.
func (p *placed) comments(ext string) [][2]int {
	return p.spansOf(ext, "comment")
}

// frontMatterRange is where the page's front matter is written.
func (p *placed) frontMatterRange() *[2]int {
	if p.frontMatter == nil {
		return nil
	}
	return &[2]int{p.frontMatter.offset, p.frontMatter.offset + len(p.frontMatter.text)}
}

// allCommented says whether every line of b is a comment's.
func (p *placed) allCommented(b markupBlock) bool {
	if len(p.commented) == 0 || b.text == "" {
		return false
	}
	line := func(at int) int {
		return sort.Search(len(p.starts), func(k int) bool { return p.starts[k] > at })
	}
	for n := line(b.offset); n <= line(b.offset+len(b.text)-1); n++ {
		if n >= len(p.commented) || !p.commented[n] {
			return false
		}
	}
	return true
}

// lintMarkup lints each block as written.
func (l *Linter) lintMarkup(f *core.File, p *placed) error {
	if p == nil {
		return nil
	}
	src := p.src
	inline := make([][]nlp.Inline, len(p.blocks))
	// Every block asked every emphasis on the page whether it held it.
	inOrder := sort.SliceIsSorted(p.marked, func(i, j int) bool { return p.marked[i].Begin < p.marked[j].Begin })
	for i, b := range p.blocks {
		switch {
		case b.code:
			// Code holds no spans but what a fence says of it, and the
			// addresses written in it.
			info := fenceInfo(b.text)
			if !markdownExts[f.NormedExt] {
				info = openerInfo(f.NormedExt, b.text)
			}
			inline[i] = bareURLs(b.text, info)
		case !markdownExts[f.NormedExt]:
			// Each format writes these its own way.
			inline[i] = formatSpans(f.NormedExt, b.text)
		case p.allCommented(b):
			// A paragraph of a comment written over several: what it
			// holds is no link and no emphasis.
			inline[i] = []nlp.Inline{{Scope: "comment", Begin: 0, End: len(b.text)}}
		default:
			inline[i] = inlineSpans(b.text, b.table)
			marked := p.marked
			if inOrder {
				// Those that begin in the block, and no others.
				lo := sort.Search(len(marked), func(k int) bool { return marked[k].Begin >= b.offset })
				hi := sort.Search(len(marked), func(k int) bool { return marked[k].Begin > b.offset+len(b.text) })
				marked = marked[lo:hi]
			}
			for _, in := range marked {
				if in.Begin >= b.offset && in.End <= b.offset+len(b.text) {
					scope := in.Scope
					if wordAt(src, in.Begin-1) || wordAt(src, in.End) {
						// Part of a word: `*n*th`.
						scope += ".intraword"
					}
					inline[i] = append(inline[i], nlp.Inline{Scope: scope, Begin: in.Begin - b.offset, End: in.End - b.offset})
				}
			}
			if l.readsSpan("delimiter") {
				inline[i] = append(inline[i], delimiterSpans(b.text, inline[i], b.table)...)
			}
			if forms := dialectForms[f.NormedExt]; forms != nil {
				inline[i] = append(inline[i], readForms(forms, b.text, inline[i])...)
				sort.SliceStable(inline[i], func(j, k int) bool { return inline[i][j].Begin < inline[i][k].Begin })
			}
		}
	}
	resolveLinks(f.NormedExt, p.blocks, inline)
	if fm := p.frontMatter; fm != nil && l.readsSpan("frontmatter") {
		blk := nlp.NewLinedBlock(src, fm.text, check.RawSpan+".frontmatter"+f.RealExt, -1)
		blk.Offset = fm.offset
		blk.Layout = fm.layout
		if err := l.lintBlock(f, blk, len(f.Lines), 0, false); err != nil {
			return err
		}
	}
	if l.readsSpan("footnote") {
		for _, in := range footnoteSpans(src) {
			blk := nlp.NewLinedBlock(src, src[in.Begin:in.End], check.RawSpan+"."+in.Scope+f.RealExt, -1)
			blk.Offset = in.Begin
			if err := l.lintBlock(f, blk, len(f.Lines), 0, false); err != nil {
				return err
			}
		}
	}
	for i, b := range p.blocks {
		scope := check.RawBlock
		for _, id := range strings.Fields(b.in) {
			scope += ".in." + id
		}
		blk := nlp.NewLinedBlock(src, b.text, scope+f.RealExt, -1)
		blk.Offset = b.offset
		blk.Layout = b.layout
		blk.Inline = inline[i]
		if err := l.lintBlock(f, blk, len(f.Lines), 0, false); err != nil {
			return err
		}
		// Each thing the block holds that a rule reads on its own.
		for _, in := range blk.Inline {
			kind, _, _ := strings.Cut(in.Scope, ".")
			if !l.readsSpan(kind) {
				continue
			}
			span := nlp.NewLinedBlock(src, b.text[in.Begin:in.End], check.RawSpan+"."+in.Scope+strings.TrimPrefix(scope, check.RawBlock)+f.RealExt, -1)
			span.Offset = b.offset + in.Begin
			if err := l.lintBlock(f, span, len(f.Lines), 0, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// codeSpans is where a block as written has inline code: each span from
// its opening backticks to its closing ones, as `code`.
//
// A rule about markup means the markup, not an example of it: `<b>` in a
// code span is not HTML, and a URL there is not bare. A scope says so with
// `~code`, as a prose rule does, in place of a pattern that works out for
// itself whether it is in code.
//
// A span opens with a run of backticks that no backslash escapes, and
// closes with the next run as long. A run nothing closes is text.
func codeSpans(text string, table bool) []nlp.Inline {
	if !strings.Contains(text, "`") {
		return nil
	}
	var spans []nlp.Inline
	n := len(text)
	for i := 0; i < n; {
		switch text[i] {
		case '\\':
			i += 2
			continue
		case '`':
		default:
			i++
			continue
		}
		open := i
		for i < n && text[i] == '`' {
			i++
		}
		run := i - open
		for k := i; k < n; {
			if table && (text[k] == '\n' || text[k] == '|' && text[k-1] != '\\') {
				// A cell ends what is open in it.
				break
			}
			if text[k] != '`' {
				k++
				continue
			}
			shut := k
			for k < n && text[k] == '`' {
				k++
			}
			if k-shut == run {
				spans = append(spans, nlp.Inline{Scope: "code", Begin: open, End: k})
				i = k
				break
			}
		}
	}
	return spans
}

// delimiterSpans is where a block as written has emphasis markers that
// made no emphasis, in pairs: each from a marker to the next of its kind,
// as `delimiter.single` for `*` and `_`, `delimiter.double` for `**` and
// `__`, and `delimiter.triple` for three. They are not named for what they
// would have made: a rule that reads `emphasis` reads emphasis.
//
// A marker with space inside it opens and closes nothing, and stays in the
// text: `* like this *`. Told apart from a star that multiplies only by
// there being two, which is how a reader tells too. A rule reads the pair
// with `raw & delimiter`, and sees both ends and what is between them.
//
// held is what else the block holds. A marker is none in code, math, a
// tag, a comment, a link or an emphasis, the markers that made that one
// among them; and neither is one a backslash escapes, nor the star that
// opens a list item. In a table a pair is two markers in one cell.
func delimiterSpans(text string, held []nlp.Inline, table bool) []nlp.Inline {
	if !strings.ContainsAny(text, "*_") {
		return nil
	}
	// skips is where what is held at a place ends.
	var skips map[int]int
	for _, in := range held {
		switch kind, _, _ := strings.Cut(in.Scope, "."); kind {
		case "code", "math", "url", "html", "comment", "label", "link", "emphasis", "strong":
			if skips == nil {
				skips = make(map[int]int, len(held))
			}
			if in.End > skips[in.Begin] {
				skips[in.Begin] = in.End
			}
		}
	}

	var spans []nlp.Inline
	// open is where the first marker of a pair is, by its character and
	// how many of it there are; -1 is none.
	none := [2][3]int{{-1, -1, -1}, {-1, -1, -1}}
	open := none
	names := [3]string{"delimiter.single", "delimiter.double", "delimiter.triple"}

	n := len(text)
	for i := 0; i < n; {
		if end, ok := skips[i]; ok && end > i {
			i = end
			continue
		}
		switch c := text[i]; {
		case c == '\\':
			i += 2
		case table && (c == '\n' || c == '|'):
			// A cell ends what is open in it.
			open = none
			i++
		case c == '*' || c == '_':
			j := i
			for j < n && text[j] == c {
				j++
			}
			if run := j - i; run <= 3 && !(c == '*' && run == 1 && opensItem(text, i)) {
				kind := 0
				if c == '_' {
					kind = 1
				}
				if first := open[kind][run-1]; first >= 0 {
					spans = append(spans, nlp.Inline{Scope: names[run-1], Begin: first, End: j})
					open[kind][run-1] = -1
				} else {
					open[kind][run-1] = i
				}
			}
			i = j
		default:
			i++
		}
	}
	return spans
}

// opensItem reports whether the star at i is a list item's: followed by
// space, with nothing before it on its line but indentation, quote marks
// and the markers of the items it is in, `- * item`.
func opensItem(text string, i int) bool {
	if i+1 >= len(text) || (text[i+1] != ' ' && text[i+1] != '\t') {
		return false
	}
	start := strings.LastIndexByte(text[:i], '\n') + 1
	for k := start; k < i; {
		switch c := text[k]; {
		case c == ' ' || c == '\t' || c == '>':
			k++
		case (c == '-' || c == '+' || c == '*') && (text[k+1] == ' ' || text[k+1] == '\t'):
			k++
		case c >= '0' && c <= '9':
			for k < i && text[k] >= '0' && text[k] <= '9' {
				k++
			}
			if k+1 > i || (text[k] != '.' && text[k] != ')') || (text[k+1] != ' ' && text[k+1] != '\t') {
				return false
			}
			k++
		default:
			return false
		}
	}
	return true
}

// outsideInline is the alerts a rule found in a block as written, without
// those that start inside an inline element its scope negates. One that
// starts where the element does, or runs on into it, is kept: the rule
// matched what is written outside.
func outsideInline(alerts []core.Alert, blk nlp.Block, excluded []string) []core.Alert {
	if len(excluded) == 0 {
		return alerts
	}
	kept := alerts[:0]
	for _, a := range alerts {
		// Where the match is in the block, in characters: an alert placed
		// in the file keeps that beside where it is in the file. A script's
		// says only where it is in the file, and a script reads what it likes.
		span := a.BlockSpan
		if len(span) != 2 && !a.HasByteOffsets {
			span = a.Span
		}
		inside := false
		if len(span) == 2 {
			if at, _, ok := blk.ByteSpan(span[0], span[1]); ok {
				inside = check.StartsInExcluded(blk, at, excluded)
			}
		}
		if !inside {
			kept = append(kept, a)
		}
	}
	return kept
}

// What a block as written holds besides inline code, for a scope to leave
// out with `~comment`, `~link`, `~url`, `~html` and `~math`, as it does code.
// An address written on its own, with no link around it, is `url.bare`,
// and what a fence says of its code, `info`.
// An emphasis, `emphasis` or `strong`, is placed by the page's reader, in
// Markdown: see atAttr. One that is part of a word, `*n*th`, is also
// `.intraword`.
//
//   - comment: an HTML comment, from `<!--` to `-->`.
//   - link: anything written as a link or an image, its text and where it
//     goes: `[text](to)`, `[text][label]`, `[label]`, `[label]: to`, and
//     an address in angle brackets.
//   - url: where a link goes, of those: `(to)`, `: to`, `<to>`.
//   - html: a tag.
//   - math: what is between dollar signs, `$x$` or `$$x$$`.
//
// They are told by how they are written, not by what the page defines:
// `[text]` is a link here whether or not anything gives it somewhere to
// go, since a rule about what is written beside links means that too.
var (
	reAutolink = regexp.MustCompile(`^<(?:[A-Za-z][A-Za-z0-9+.-]{1,31}:[^\s<>]*|[^\s<>@]+@[^\s<>]+)>`)
	reHTMLTag  = regexp.MustCompile(`^</?[A-Za-z][^<>]*>`)
)

// inlineSpans is where a block as written has inline code, comments, links
// and tags.
func inlineSpans(text string, table bool) []nlp.Inline {
	bare := strings.Contains(text, "://") || strings.Contains(text, "www.") || strings.Contains(text, "@")
	if !bare && !strings.ContainsAny(text, "`[<$") {
		return nil
	}
	spans := codeSpans(text, table)
	code := slices.Clone(spans)
	math := mathSpans(text, code, table)
	if len(math) > 0 {
		// Math holds nothing but itself: a backtick, a bracket or a tag
		// between its dollar signs is part of it, as it is to a reader.
		inMath := func(at int) bool {
			for _, m := range math {
				if at > m.Begin && at < m.End {
					return true
				}
			}
			return false
		}
		spans = slices.DeleteFunc(spans, func(in nlp.Inline) bool { return inMath(in.Begin) })
		code = slices.Clone(spans)
		spans = append(spans, math...)
	}
	if !strings.ContainsAny(text, "[<") {
		if bare {
			return bareURLs(text, spans)
		}
		return spans
	}
	add := func(scope string, begin, end int) {
		spans = append(spans, nlp.Inline{Scope: scope, Begin: begin, End: end})
	}
	// past is where the code span that starts at i ends, or i.
	ends := make(map[int]int, len(code))
	for _, c := range code {
		ends[c.Begin] = c.End
	}
	for _, m := range math {
		ends[m.Begin] = m.End
	}
	past := func(i int) int {
		if text[i] != '`' && text[i] != '$' {
			return i
		}
		if end, ok := ends[i]; ok {
			return end
		}
		return i
	}
	// tails is where what follows a link's text ends, by where it starts:
	// a label or an address is part of its link, and holds none.
	tails := map[int]int{}

	n := len(text)
	for i := 0; i < n; i++ {
		if end := past(i); end > i {
			i = end - 1
			continue
		}
		if end, ok := tails[i]; ok {
			i = end - 1
			continue
		}
		switch text[i] {
		case '\\':
			i++
		case '<':
			rest := text[i:]
			switch {
			case strings.HasPrefix(rest, "<!--"):
				end := strings.Index(rest, "-->")
				if end < 0 {
					end = len(rest) - 3
				}
				add("comment", i, i+end+3)
				i += end + 2
			case reAutolink.MatchString(rest):
				end := i + len(reAutolink.FindString(rest))
				add("link.autolink", i, end)
				add("url", i, end)
				i = end - 1
			default:
				if tag := reHTMLTag.FindString(rest); tag != "" {
					add("html", i, i+len(tag))
					// A `code` element is code from its opening tag to its
					// closing one, as a span is from backticks to backticks.
					if shut, end := codeElementEnd(rest, tag, table); shut > len(tag) {
						add("code", i, i+end)
						i += shut - 1
					}
				}
			}
		case '[':
			shut := closingBracket(text, i, past)
			if shut < 0 {
				continue
			}
			end := shut + 1
			kind := "link.shortcut"
			switch {
			case end < n && text[end] == '(':
				// Where it goes, and a title: or it is not a link, and
				// what is in the parentheses is text.
				if to := linkTo(text[end+1:]); end+1+to < n && text[end+1+to] == ')' {
					add("url", end, end+to+2)
					end += to + 2
					kind = "link.inline"
				}
			case end < n && text[end] == '[':
				if label := strings.IndexByte(text[end:], ']'); label > 0 && !strings.Contains(text[end:end+label], "\n\n") {
					kind = "link.full"
					if label == 1 {
						kind = "link.collapsed"
					}
					add("label", end, end+label+1)
					end += label + 1
				}
			case end < n && text[end] == ':' && text[i+1] != '^' && strings.Trim(text[strings.LastIndexByte(text[:i], '\n')+1:i], " \t>") == "":
				// A definition, to the end of its line: unless what
				// follows its address is no title.
				line := text[end+1:]
				skip := 0
				if eol := strings.IndexByte(line, '\n'); eol >= 0 {
					if strings.TrimSpace(line[:eol]) == "" {
						// The address may be on the next line.
						skip = eol + 1
						line = line[skip:]
						eol = strings.IndexByte(line, '\n')
					}
					if eol >= 0 {
						line = line[:eol]
					}
				}
				// With nowhere to go it defines nothing: `[!NOTE]:`.
				if strings.TrimSpace(line) != "" && linkTo(line) == len(line) {
					add("label", i, shut+1)
					add("url", end+skip, end+skip+1+len(line))
					end += skip + 1 + len(line)
					kind = "link.definition"
				}
			}
			if kind == "link.shortcut" && i+1 < n && text[i+1] == '^' {
				// A footnote's reference, which is no link.
				continue
			}
			add(kind, i, end)
			if end > shut+1 {
				tails[shut+1] = end
			}
		}
	}
	if bare {
		return bareURLs(text, spans)
	}
	return spans
}

// reCodeOpen is the tag a `code` element opens with, and reCodeShut the one
// that closes it.
var (
	reCodeOpen = regexp.MustCompile(`(?i)^<code(?:\s[^<>]*)?>$`)
	reCodeShut = regexp.MustCompile(`(?i)</code\s*>`)
)

// codeElementEnd is where the `code` element that tag opens, at the start
// of rest, is closed: where its closing tag starts and ends. Both are 0
// when tag opens none, or nothing closes it in its paragraph, or in its
// cell in a table.
func codeElementEnd(rest, tag string, table bool) (int, int) {
	if !reCodeOpen.MatchString(tag) || strings.HasSuffix(tag, "/>") {
		return 0, 0
	}
	at := reCodeShut.FindStringIndex(rest[len(tag):])
	if at == nil {
		return 0, 0
	}
	held := rest[len(tag) : len(tag)+at[0]]
	if strings.Contains(held, "\n\n") {
		return 0, 0
	}
	if table {
		for k := 0; k < len(held); k++ {
			if held[k] == '\n' || held[k] == '|' && (k == 0 || held[k-1] != '\\') {
				return 0, 0
			}
		}
	}
	return len(tag) + at[0], len(tag) + at[1]
}

// wordAt reports whether the character at i is a letter, a digit or an
// underscore: what a word is made of.
func wordAt(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	if i > 0 && !utf8.RuneStart(s[i]) {
		r, _ = utf8.DecodeLastRuneInString(s[:i+1])
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// reFenceInfo is what follows the fence a block of code opens with.
var reFenceInfo = regexp.MustCompile("^[ \\t>]*(?:(?:[-*+]|\\d{1,9}[.)])[ \\t]+)*(?:`{3,}|~{3,})[ \\t]*([^\\n]*?)[ \\t]*(?:\\n|$)")

// fenceInfo is what a fence says of its code, as `info`: its language and
// whatever follows it.
func fenceInfo(text string) []nlp.Inline {
	if m := reFenceInfo.FindStringSubmatchIndex(text); m != nil && m[3] > m[2] {
		return []nlp.Inline{{Scope: "info", Begin: m[2], End: m[3]}}
	}
	return nil
}

// reBareURL is an address written on its own: a URL, a `www.` name, or an
// email address.
var reBareURL = regexp.MustCompile(`https?://\w(?:[^\s<>()]|\([^\s<>()]*\))*|www\.\w[^\s<>]*|[A-Za-z0-9._+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`)

// addresses is where reBareURL matches in text. No match holds space, and
// the pattern looks at nothing around one, so each is found in the word it
// is in, and only a word written with what an address needs is searched:
// the pattern has no literal to start from, and was tried at every
// character of every block.
func addresses(text string) [][2]int {
	var found [][2]int
	n := len(text)
	for i := 0; i < n; {
		for i < n && isSpaceByte(text[i]) {
			i++
		}
		start := i
		for i < n && !isSpaceByte(text[i]) {
			i++
		}
		word := text[start:i]
		if !strings.Contains(word, "://") && !strings.Contains(word, "www.") && strings.IndexByte(word, '@') < 0 {
			continue
		}
		found = addressesIn(word, start, found)
	}
	return found
}

// addressesIn adds where reBareURL matches in word, which holds no space
// and starts at the given offset. It is the pattern read by hand: each of
// its three forms takes all it can and has nothing after it to give way
// to, so each is one pass, and the leftmost wins as it does in the
// pattern.
func addressesIn(word string, offset int, found [][2]int) [][2]int {
	n := len(word)
	// The run of what an email's name is written with that i is in ends
	// at runEnd, and reaches an address that ends at mailEnd, or none.
	runEnd, mailEnd := 0, 0
	for i := 0; i < n; {
		c := word[i]
		end := 0
		switch {
		case c == 'h':
			end = urlEnd(word, i)
		case c == 'w':
			end = wwwEnd(word, i)
		}
		if end == 0 && isMailName(c) {
			if i >= runEnd {
				runEnd = i
				for runEnd < n && isMailName(word[runEnd]) {
					runEnd++
				}
				mailEnd = hostEnd(word, runEnd)
			}
			end = mailEnd
		}
		if end == 0 {
			i++
			continue
		}
		found = append(found, [2]int{offset + i, offset + end})
		i = end
	}
	return found
}

// urlEnd is where `https?://\w(?:[^\s<>()]|\([^\s<>()]*\))*` ends when it
// starts at i, or 0.
func urlEnd(word string, i int) int {
	rest := word[i:]
	switch {
	case strings.HasPrefix(rest, "https://"):
		i += len("https://")
	case strings.HasPrefix(rest, "http://"):
		i += len("http://")
	default:
		return 0
	}
	n := len(word)
	if i >= n || !isWordByte(word[i]) {
		return 0
	}
	i++
	for i < n {
		switch word[i] {
		case '<', '>', ')':
			return i
		case '(':
			j := i + 1
			for j < n && word[j] != '<' && word[j] != '>' && word[j] != '(' && word[j] != ')' {
				j++
			}
			if j == n || word[j] != ')' {
				return i
			}
			i = j + 1
		default:
			i++
		}
	}
	return i
}

// wwwEnd is where `www\.\w[^\s<>]*` ends when it starts at i, or 0.
func wwwEnd(word string, i int) int {
	if !strings.HasPrefix(word[i:], "www.") {
		return 0
	}
	i += len("www.")
	n := len(word)
	if i >= n || !isWordByte(word[i]) {
		return 0
	}
	for i < n && word[i] != '<' && word[i] != '>' {
		i++
	}
	return i
}

// hostEnd is where `@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+` ends when it
// starts at i, or 0.
func hostEnd(word string, i int) int {
	n := len(word)
	if i >= n || word[i] != '@' {
		return 0
	}
	label := func(j int) int {
		for j < n && isHostByte(word[j]) {
			j++
		}
		return j
	}
	at := label(i + 1)
	if at == i+1 {
		return 0
	}
	end := 0
	for at < n && word[at] == '.' {
		next := label(at + 1)
		if next == at+1 {
			break
		}
		at, end = next, next
	}
	return end
}

// isHostByte is `[A-Za-z0-9-]`.
func isHostByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-'
}

// isMailName is `[A-Za-z0-9._+-]`.
func isMailName(c byte) bool {
	return isHostByte(c) || c == '.' || c == '_' || c == '+'
}

// isSpaceByte is what `\s` matches.
func isSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

// bareURLs adds each address written on its own, outside what the block
// already holds, as `url.bare`: where a link goes, with no link around it.
func bareURLs(text string, spans []nlp.Inline) []nlp.Inline {
	if !strings.Contains(text, "://") && !strings.Contains(text, "www.") && strings.IndexByte(text, '@') < 0 {
		// Nothing an address is written with.
		return spans
	}
	held := slices.Clone(spans)
	for _, m := range addresses(text) {
		begin, end := m[0], m[1]
		if begin > 0 && !strings.Contains(text[begin:end], "@") && strings.IndexByte(" \t\n*_~([`", text[begin-1]) < 0 {
			// An address opens a line, or follows space or what opens an
			// emphasis, a parenthesis, a link's text or a code span: after
			// anything else it is text.
			continue
		}
		// What ends a sentence, or an emphasis, is not part of it.
		for end > begin && strings.IndexByte("?!.,:*_~`", text[end-1]) >= 0 {
			end--
		}
		inside := false
		for _, in := range held {
			// A link's text may be an address, and so may code: where a
			// link goes is not one on its own.
			if begin < in.End && end > in.Begin && !strings.HasPrefix(in.Scope, "link.") && in.Scope != "code" && in.Scope != "label" {
				if in.Scope == "url" && in.Begin > begin && text[in.Begin-1] == ']' {
					// A link's text is an address: it ends where the
					// text does, before where the link goes.
					end = in.Begin - 1
					continue
				}
				inside = true
				break
			}
		}
		if !inside && end > begin {
			spans = append(spans, nlp.Inline{Scope: "url.bare", Begin: begin, End: end})
		}
	}
	return spans
}

// mathSpans is where a block as written has math: from a run of dollar
// signs that no backslash escapes to the next run as long, outside code.
func mathSpans(text string, code []nlp.Inline, table bool) []nlp.Inline {
	if strings.Count(text, "$") < 2 {
		return nil
	}
	var spans []nlp.Inline
	n, next := len(text), 0
	for i := 0; i < n; {
		for next < len(code) && code[next].End <= i {
			next++
		}
		if next < len(code) && code[next].Begin == i {
			i = code[next].End
			continue
		}
		switch text[i] {
		case '\\':
			i += 2
			continue
		case '$':
		default:
			i++
			continue
		}
		open := i
		for i < n && text[i] == '$' {
			i++
		}
		run := i - open
		for k := i; k < n; {
			if table && (text[k] == '\n' || text[k] == '|' && text[k-1] != '\\') ||
				text[k] == '\n' && k+1 < n && text[k+1] == '\n' {
				// A cell or a paragraph ends what is open in it.
				break
			}
			if text[k] != '$' {
				k++
				continue
			}
			shut := k
			for k < n && text[k] == '$' {
				k++
			}
			if k-shut == run {
				spans = append(spans, nlp.Inline{Scope: "math", Begin: open, End: k})
				i = k
				break
			}
		}
	}
	return spans
}

// resolveLinks says of each link written by label whether the page defines
// its label, and of each definition whether a link uses it:
//
//   - link.full, link.collapsed, link.shortcut: `.defined` or `.undefined`.
//   - link.definition: `.used` or `.unused`, or `.duplicate` when an
//     earlier one has its label.
//
// A label is matched as a reader's is: whatever its case, with any run of
// space as one. A footnote's is not a link's, and is given neither.
func resolveLinks(ext string, blocks []markupBlock, inline [][]nlp.Inline) {
	label := func(kind, text string) string {
		switch ext {
		case ".rst":
			return rstLabel(kind, text)
		case ".adoc":
			// `:name: url`, and `{name}[text]`.
			if kind == "link.definition" || kind == "link.full" {
				name, _, _ := strings.Cut(strings.TrimLeft(text, ":{"), ":")
				name, _, _ = strings.Cut(name, "}")
				return refLabel(name)
			}
			return ""
		case ".org":
			// `#+LINK: name url`, and `[[name:tag][text]]`.
			switch kind {
			case "link.definition":
				if fields := strings.Fields(text); len(fields) > 1 {
					return refLabel(fields[1])
				}
			case "link.full":
				name, _, _ := strings.Cut(strings.TrimPrefix(text, "[["), ":")
				return refLabel(name)
			}
			return ""
		}
		if !markdownExts[ext] {
			return ""
		}
		switch kind {
		case "link.definition":
			return linkLabel(text[:strings.Index(text, "]:")+1])
		case "link.full":
			return linkLabel(text[strings.LastIndexByte(text, '['):])
		case "link.collapsed":
			return linkLabel(text[:len(text)-2])
		case "link.shortcut":
			return linkLabel(text)
		}
		return ""
	}
	// A block inside another is read twice, so a definition is known by
	// where it is: the first place a label is defined is its definition.
	defined := map[string]int{}
	used := map[string]bool{}
	each := func(do func(in *nlp.Inline, name string, at int)) {
		for i, spans := range inline {
			for j := range spans {
				in := &spans[j]
				name := label(in.Scope, blocks[i].text[in.Begin:in.End])
				if name != "" && !strings.HasPrefix(name, "^") {
					do(in, name, blocks[i].offset+in.Begin)
				}
			}
		}
	}
	each(func(in *nlp.Inline, name string, at int) {
		if in.Scope != "link.definition" {
			used[name] = true
		} else if first, seen := defined[name]; !seen || at < first {
			defined[name] = at
		}
	})
	each(func(in *nlp.Inline, name string, at int) {
		first, ok := defined[name]
		switch {
		case in.Scope != "link.definition" && ok:
			in.Scope += ".defined"
		case in.Scope != "link.definition":
			in.Scope += ".undefined"
		case at != first:
			in.Scope += ".duplicate"
		case used[name]:
			in.Scope += ".used"
		default:
			in.Scope += ".unused"
		}
	})
}

// linkLabel is a label as it is matched, from `[label]` as written.
// rstLabel is the name a reStructuredText reference or target is known by:
// `the guide`_, `text <the guide_>`_, guide_, and `.. _the guide: url`.
func rstLabel(kind, text string) string {
	switch kind {
	case "link.definition":
		name, _, _ := strings.Cut(strings.TrimPrefix(text, ".. _"), ":")
		return refLabel(strings.Trim(name, "`"))
	case "link.full":
		at := strings.LastIndexByte(text, '<')
		return refLabel(strings.TrimSuffix(text[at+1:strings.LastIndexByte(text, '>')], "_"))
	case "link.shortcut":
		return refLabel(strings.Trim(strings.TrimSuffix(text, "_"), "`"))
	}
	return ""
}

// openerInfo is what the line a block of code opens with says of it, in a
// format that writes its language there: `[source,sh]`, `#+begin_src sh`.
func openerInfo(ext, text string) []nlp.Inline {
	if fencedFormats[ext] {
		return fenceInfo(text)
	}
	line, _, _ := strings.Cut(text, "\n")
	for _, re := range openers[ext] {
		if m := re.FindStringSubmatchIndex(line); m != nil && len(m) >= 4 && m[2] >= 0 && m[3] > m[2] {
			return []nlp.Inline{{Scope: "info", Begin: m[2], End: m[3]}}
		}
	}
	return nil
}

func linkLabel(s string) string {
	s = strings.TrimPrefix(strings.TrimPrefix(s, "!"), "[")
	s = strings.TrimSuffix(s, "]")
	return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(s, ">", " ")), " "))
}

// closingBracket is where the bracket that opens at i closes, with any
// brackets inside it closed first, or -1.
func closingBracket(text string, i int, past func(int) int) int {
	depth := 0
	for k := i; k < len(text); k++ {
		if end := past(k); end > k {
			k = end - 1
			continue
		}
		switch text[k] {
		case '\\':
			k++
		case '[':
			depth++
		case ']':
			if depth--; depth == 0 {
				return k
			}
		case '\n':
			if k+1 < len(text) && text[k+1] == '\n' {
				return -1
			}
		}
	}
	return -1
}

// linkTo is how much of s is where a link goes and its title, with the
// space around them: an address in angle brackets, or one with no space in
// it and its parentheses closed, and after it a title in quotes or
// parentheses. What follows is the link's `)`, or it is not a link.
func linkTo(s string) int {
	n := len(s)
	// space passes spaces and tabs, and one line ending.
	space := func(i int) int {
		lines := 0
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n' && lines == 0) {
			if s[i] == '\n' {
				lines++
			}
			i++
		}
		return i
	}

	i := space(0)
	if i < n && s[i] == '<' {
		end := strings.IndexAny(s[i+1:], "<>\n")
		if end < 0 || s[i+1+end] != '>' {
			return i
		}
		i += end + 2
	} else {
		for depth := 0; i < n; i++ {
			c := s[i]
			if c == '\\' && i+1 < n { //nolint:gocritic // a switch would take the breaks
				i++
			} else if c == '(' {
				depth++
			} else if c == ')' {
				if depth == 0 {
					break
				}
				depth--
			} else if c <= ' ' {
				break
			}
		}
	}

	after := space(i)
	if after > i && after < n {
		shut := map[byte]byte{'"': '"', '\'': '\'', '(': ')'}[s[after]]
		if end := strings.IndexByte(s[after+1:], shut); shut != 0 && end >= 0 {
			return space(after + end + 2)
		}
	}
	return after
}

// endIndentedTables ends a table at the first of its rows written four
// columns or more in from where the table starts: that is no row, and a
// reader that takes it for one goes on taking what follows it.
func endIndentedTables(lines []string, owned []*owner) {
	indent := func(line string) int {
		n := 0
		for _, c := range line {
			switch c {
			case ' ':
				n++
			case '\t':
				n += 4 - n%4
			default:
				return n
			}
		}
		return n
	}
	for i := 1; i <= len(lines); i++ {
		o := owned[i]
		if o == nil || !o.table || owned[i-1] == o {
			continue
		}
		first := indent(lines[i-1])
		cut := false
		for j := i + 2; j <= len(lines) && owned[j] == o; j++ {
			if cut = cut || indent(lines[j-1]) >= first+4; cut {
				owned[j] = nil
			}
		}
	}
}

// isWordByte is `\w`.
func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}
