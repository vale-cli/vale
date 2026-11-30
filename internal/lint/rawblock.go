package lint

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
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
}

// An owner is a block written on some of the page's lines.
type owner struct {
	in   string // the selections it is in
	code bool
}

// placeBlocks returns the page's source and its blocks as written, from
// the parsed document view, whose elements say which lines they are on. A
// line belongs to the innermost element written on it. It is called before
// the walk, which masks the lines it has read.
func placeBlocks(f *core.File, tree *html.Node) (string, []markupBlock) {
	owned := ownedLines(tree, len(f.Lines))
	if owned == nil {
		return "", nil
	}

	starts := make([]int, len(f.Lines)+1)
	for i, line := range f.Lines {
		starts[i+1] = starts[i] + len(line)
	}

	// An empty line is between blocks wherever it is, as is a blockquote's
	// `>` with nothing after it. Only code holds its own.
	for n := 1; n <= len(f.Lines); n++ {
		if o := owned[n]; o != nil && o.code {
			continue
		}
		if strings.Trim(f.Lines[n-1], "> \t\r\n") == "" {
			owned[n] = &gap
		}
	}

	var blocks []markupBlock
	for first := 1; first <= len(f.Lines); {
		o := owned[first]
		if o == &gap {
			first++
			continue
		}
		last := first
		for last < len(f.Lines) && owned[last+1] == o {
			last++
		}
		in := ""
		if o != nil {
			in = o.in
		}
		text := strings.Join(f.Lines[first-1:last], "")
		blocks = append(blocks, markupBlock{
			text: strings.TrimRight(text, "\r\n"), offset: starts[first-1], in: in})
		first = last + 1
	}
	return strings.Join(f.Lines, ""), blocks
}

// gap owns the lines that separate blocks.
var gap owner

// ownedLines returns, for each line (1-based), the innermost element
// written on it, or nil when no element says where it is.
func ownedLines(tree *html.Node, n int) []*owner {
	owned := make([]*owner, n+2)
	found := false

	// Elements are visited outermost first, so the last to claim a line is
	// the innermost on it.
	var visit func(node *html.Node)
	visit = func(node *html.Node) {
		if node.Type == html.ElementNode && len(node.Attr) > 0 {
			tok := html.Token{Attr: node.Attr}
			first, last, ok := strings.Cut(getAttribute(tok, srcAttr), "-")
			a, errA := strconv.Atoi(first)
			b, errB := strconv.Atoi(last)
			if ok && errA == nil && errB == nil && a >= 1 && b <= n && b >= a {
				o := &owner{in: getAttribute(tok, inAttr), code: node.Data == "pre"}
				for i := a; i <= b; i++ {
					owned[i] = o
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
	return owned
}

// lintMarkup lints each block as written.
func (l *Linter) lintMarkup(f *core.File, src string, blocks []markupBlock) error {
	for _, b := range blocks {
		scope := check.RawBlock
		for _, id := range strings.Fields(b.in) {
			scope += ".in." + id
		}
		blk := nlp.NewLinedBlock(src, b.text, scope+f.RealExt, -1)
		blk.Offset = b.offset
		if err := l.lintBlock(f, blk, len(f.Lines), 0, false); err != nil {
			return err
		}
	}
	return nil
}
