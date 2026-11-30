package lint

import (
	"bytes"
	"regexp"
	"slices"
	"strconv"
	"strings"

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
	text   string
	offset int    // where it begins in the source
	in     string // the selections it is in
	// layout counts how the block is laid out, for `metric`.
	layout map[string]int
}

// An owner is a block written on some of the page's lines.
type owner struct {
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
}

// placed is a page's blocks as written: the source, each line's block,
// and the blocks of code.
type placed struct {
	src    string
	starts []int
	blocks []markupBlock
	code   []codeSpan
	owned  []*owner
	// firstAt is the `::first-line` selections that open on each line.
	firstAt map[int]string
	// itemAt is, for a line an ordered list's item opens on, which item of
	// its list it is, from 1.
	itemAt map[int]int
	// listAt is, for a line a list's item opens on, the lines its list's
	// first and second items open on; the second is 0 in a list of one.
	listAt map[int][2]int
	// lists is, for a line inside a list, how deep in lists it is, from 0,
	// and the first and last lines of the outermost list it is in.
	lists map[int][3]int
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

// placeBlocks returns the page's blocks as written, from the parsed
// document view. A line belongs to the innermost block written on it.
//
// Markdown's elements say which lines they are on, so its blocks are exact.
// The other formats' are placed by their text. It is called before the
// walk, which masks the lines it has read.
func placeBlocks(f *core.File, tree *html.Node) *placed {
	p := ownedLines(tree, len(f.Lines))
	if p == nil || !markdownExts[f.NormedExt] {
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
		if start := strings.Index(rest, "<!--"); start >= 0 {
			rest, open = rest[:start], true
		}
		commented[i+1] = strings.Trim(rest, "> \t\r\n") == "" && strings.TrimSpace(line) != ""
	}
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
	// `>` with nothing after it. Only code holds its own.
	skip := make([]bool, len(f.Lines)+2)
	for n := 1; n <= len(f.Lines); n++ {
		if o := owned[n]; o != nil && o.code {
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
	frontMatterEnd := 0
	if len(f.Lines) > 0 {
		if mark := strings.TrimSpace(f.Lines[0]); mark == "---" || mark == "+++" {
			for n := 2; n <= len(f.Lines) && owned[n] == nil; n++ {
				if strings.TrimSpace(f.Lines[n-1]) == mark {
					frontMatterEnd = n
					break
				}
			}
		}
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
			listIndent = indentOf(opener)
			listStart = leadingNumber(opener)
			if at[1] > 0 {
				listSecond = leadingNumber(f.Lines[at[1]-1])
			}
		}
		listDepth, listBegin, listEnd := -1, 0, 0
		if in, ok := p.lists[first]; ok {
			listDepth, listBegin, listEnd = in[0], btoi(first == in[1]), btoi(last == in[2])
		}
		mb.layout = map[string]int{
			"line": first, "lines": last - first + 1, "width": width,
			"wrap": wrap, "width_line": widthAt, "wrap_line": wrapAt,
			"item": p.itemAt[first], "number": leadingNumber(head),
			// What the list this item is in opens with: its first item's
			// indentation and number, and its second item's number.
			"list_indent": listIndent, "list_start": listStart, "list_second": listSecond,
			// How deep in lists the block is, from 0, or -1 outside one;
			// and whether it opens or ends the outermost list it is in.
			"list_depth": listDepth, "list_begin": listBegin, "list_end": listEnd,
			"indent":       indentOf(head),
			"blank_before": before, "blank_after": after,
			// What follows a block is reported where the block ends.
			"blank_after_line": last,
			"comment_before":   comments,
			// Front matter is not written on the page: what follows it is first.
			"first": btoi(first-before <= 1 || frontMatterEnd > 0 && first-before-1 == frontMatterEnd),
			"last":  btoi(last+after >= len(f.Lines)),
		}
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
		if o == nil && first <= frontMatterEnd {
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
				p.code = append(p.code, codeSpan{first: first, last: last, fenced: o.fenced, indented: o.exact && !o.fenced})
			}
		}
		mb := slice(first, last, in)
		if o != nil && o.heading > 0 {
			// A heading's level, and the level of the heading before it
			// on the page: 0 for the page's first.
			mb.layout["heading_level"], mb.layout["heading_prev"] = o.heading, prevHeading
			prevHeading = o.heading

			// How many headings above it say the same: on the page, and
			// among the ones beside it under the same heading.
			said := headingText(mb.text)
			for l := o.heading + 1; l <= 6; l++ {
				beside[l] = map[string]int{}
			}
			mb.layout["heading_seen"], mb.layout["heading_seen_beside"] = above[said], beside[o.heading][said]
			above[said]++
			beside[o.heading][said]++
		}
		if o != nil && o.fenced {
			// Whether a fence is closed by a line of its own: one left open
			// runs to the end of what holds it.
			mb.layout["fence_closed"] = btoi(last > first && reFenceMark.MatchString(strings.TrimRight(f.Lines[last-1], "\r\n")))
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
	p := &placed{owned: make([]*owner, n+2), firstAt: map[int]string{}, itemAt: map[int]int{}, listAt: map[int][2]int{}, lists: map[int][3]int{}}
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
		if node.Type == html.ElementNode && len(node.Attr) > 0 {
			tok := html.Token{Attr: node.Attr}
			first, last, ok := strings.Cut(getAttribute(tok, srcAttr), "-")
			a, errA := strconv.Atoi(first)
			b, errB := strconv.Atoi(last)
			if ok && errA == nil && errB == nil && a >= 1 && b <= n && b >= a {
				if isList && nested == 0 {
					top = [2]int{a, b}
				}
				if nested >= 0 {
					for i := a; i <= b; i++ {
						p.lists[i] = [3]int{depth, top[0], top[1]}
					}
				}
				if ids := getAttribute(tok, firstAttr); ids != "" {
					p.firstAt[a] = strings.TrimSpace(p.firstAt[a] + " " + ids)
				}
				o := &owner{in: getAttribute(tok, inAttr), code: node.Data == "pre", exact: true}
				if len(node.Data) == 2 && node.Data[0] == 'h' && node.Data[1] >= '1' && node.Data[1] <= '6' {
					o.heading = int(node.Data[1] - '0')
				}
				o.frontMatter = o.code && a <= 2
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
	p := &placed{owned: make([]*owner, len(f.Lines)+2), firstAt: map[int]string{}, itemAt: map[int]int{}}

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
			o := &owner{in: within, code: b.Kind == "code"}
			open := -1
			if strings.HasPrefix(b.HTML, "<") {
				open = strings.IndexByte(b.HTML, '>')
			}
			if open > 0 {
				if m := reInAttr.FindStringSubmatch(b.HTML[:open]); m != nil {
					o.in = m[1]
				}
				if m := reFirstAttr.FindStringSubmatch(b.HTML[:open]); m != nil {
					p.firstAt[first] = strings.TrimSpace(p.firstAt[first] + " " + m[1])
				}
			}
			if b.Kind == "code" {
				first = withDirective(f.Lines, p.owned, first)
			}
			for i := first; i <= last; i++ {
				p.owned[i] = o
			}
			if inner := innerBlocks(b.HTML, open); inner != "" && depth < 8 {
				claim(docscheck.Inside([]byte(inner), f.Lines[first-1:last]), first-1, depth+1, o.in)
			}
		}
	}
	claim(docscheck.Blocks(raw.Bytes(), f.Lines, f.NormedExt), 0, 0, "")
	return p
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
func headingText(block string) string {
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

// leadingNumber is the number a line opens with, after its indentation and
// any quote markers: an ordered list item's. -1 when it opens with none.
func leadingNumber(line string) int {
	line = strings.TrimLeft(line, " \t>")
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

// lintMarkup lints each block as written.
func (l *Linter) lintMarkup(f *core.File, p *placed) error {
	if p == nil {
		return nil
	}
	src := p.src
	for _, b := range p.blocks {
		scope := check.RawBlock
		for _, id := range strings.Fields(b.in) {
			scope += ".in." + id
		}
		blk := nlp.NewLinedBlock(src, b.text, scope+f.RealExt, -1)
		blk.Offset = b.offset
		blk.Metrics = b.layout
		if err := l.lintBlock(f, blk, len(f.Lines), 0, false); err != nil {
			return err
		}
	}
	return nil
}
