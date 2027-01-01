package nlp

import (
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/jdkato/prose/v3/summarize"
)

type segmenter func(string) []string

// maxOffsetScan bounds the work resolveOffset will do to place a block whose
// offset was not recorded.
const maxOffsetScan = 8 << 10

// A Block represents a section of text.
type Block struct {
	Context string // parent content - e.g., sentence -> paragraph
	Line    int    // line of the block
	Scope   string // section selector
	Parent  string // parent (fully-qualfied) selector
	Text    string // text content

	// Metrics counts the elements the block holds -- headings by level, list
	// items, and so on -- for a `metric` rule measuring it. The summary
	// carries the file's counts and a selection carries its own; a block
	// that is a single element carries none.
	Metrics map[string]int

	// Layout is how the block is laid out, where it is one of the page
	// as written: nil for any other.
	Layout *Layout

	// Lower is Text lower-cased, for the literal prefilter that decides
	// whether a rule's pattern can match at all. Computed once per block
	// because every rule would otherwise repeat it.
	Lower string

	// Offset is where Text begins within Context, or -1 when that is not
	// known.
	//
	// Checks that can report byte offsets need this to place a match: without
	// it, a match has to be located by searching Context for its text, which
	// finds the first occurrence rather than the one that matched. A sentence
	// repeated in a document is the common case.
	Offset int

	// Anchor is where the first part of a joined block begins in Context, when
	// it is greater than zero. A `doc()` selection joins several blocks, so
	// its Text is not in Context as a whole; the anchor only tells the search
	// where to start, and makes no promise about the bytes after it.
	Anchor int

	// Runs maps pieces of Text back to the source they were read from, for a
	// block that has no Offset of its own.
	//
	// Extraction drops inline markup, so `has <b>has</b>` arrives as `has has`
	// and the block is nowhere in Context as a whole. Its pieces are, though,
	// and each was placed as it was read. See #502.
	Runs []Run

	// Inline is where the inline elements Text holds begin and end, by the
	// scope each carries, such as `link`, so a rule can leave one out.
	Inline []Inline
	// Gaps are the places in Text where a link or an image stood that put
	// no words there: the words on either side are not neighbors.
	Gaps []int
	// Blocks is the page's blocks as written, on the block that is the
	// whole page, when a rule asks for them.
	Blocks []Placed
	// Comments is where the page's comments are written, and FrontMatter
	// where its front matter is, on the block that is the whole page, when
	// a script asks for them.
	Comments    [][2]int
	FrontMatter *[2]int
	Directives  []Directive
	// Links is the page's links, anchors and definitions as written, on
	// the block that is the whole page, when a script asks for them.
	Links *Linked

	// runes converts positions in Text from runes to bytes; see ByteSpan.
	runes *runeIndex

	// summary is the block's document statistics, shared by its copies.
	summary *summaryCache

	// spans finds the inline elements around a place; see InlineAround.
	spans *inlineIndex
}

// A Placed is a block of the page as written: what it is (`p`, `h2`, `li`,
// `pre`, `table`; empty for lines no block claims), where it is in the
// page, and its counts.
type Placed struct {
	Kind       string
	Begin, End int
	Counts     *Layout
}

// A Directive is a line the page's toolchain reads and its reader does
// not: an `include`, a `conditional`, a `definition`, an `import` or a
// `tag`, with the name it gives where it has one.
type Directive struct {
	Kind, Name string
	Begin, End int
}

// Linked is a page's links, anchors and definitions, each where the page
// writes it.
type Linked struct {
	Links       []PageLink
	Anchors     []PageAnchor
	Definitions []PageDefinition
}

// A PageLink is a link as written. Kind is `link`, `image`, `autolink`,
// `reference` or `footnote`; Text is a reference's or a footnote's label.
// Begin and End are its target's place, or its label's. Line is from 0.
type PageLink struct {
	Kind, Target, Text string
	Begin, End, Line   int
}

// A PageAnchor is an id a link can point at. Kind is `heading` or
// `anchor`. An id the reader made is placed on the line of what it names.
type PageAnchor struct {
	Kind, ID         string
	Begin, End, Line int
}

// A PageDefinition is a label the page defines: a link's (Kind `link`) or
// a footnote's (`footnote`). Begin and End are the label's place; From
// and To, the lines the definition is written on.
type PageDefinition struct {
	Kind, Label, Target string
	Begin, End, Line    int
	From, To            int
	Used                bool
}

// An Inline is a run of a block's Text that an inline element holds.
type Inline struct {
	Scope      string
	Begin, End int
}

// withInline carries over the parent's inline runs that fall inside the
// piece of its text starting at start.
func (b Block) withInline(parent []Inline, start int) Block {
	for _, in := range parent {
		if in.Begin >= start && in.End <= start+len(b.Text) {
			b.Inline = append(b.Inline, Inline{in.Scope, in.Begin - start, in.End - start})
		}
	}
	return b
}

// withGaps carries over the parent's gaps that fall inside the piece of
// its text starting at start.
func (b Block) withGaps(parent []int, start int) Block {
	for _, at := range parent {
		if at >= start && at <= start+len(b.Text) {
			b.Gaps = append(b.Gaps, at-start)
		}
	}
	return b
}

// HasGap reports whether a gap lies in the bytes [from, to] of Text.
func (b Block) HasGap(from, to int) bool {
	for _, at := range b.Gaps {
		if at >= from && at <= to {
			return true
		}
	}
	return false
}

// Without returns the block with the text of the inline elements carrying
// any of the scopes blanked, rune for rune, so positions still hold.
func (b Block) Without(scopes []string) Block {
	text := []byte(b.Text)
	changed := false
	for _, in := range b.Inline {
		if !inlineIn(in.Scope, scopes) || in.End > len(text) {
			continue
		}
		changed = true
		copy(text[in.Begin:in.End], blankRunes(b.Text[in.Begin:in.End]))
	}
	if !changed {
		return b
	}
	b.Text = string(text)
	b.Lower = strings.ToLower(b.Text)
	b.runes = nil
	return b
}

func inlineIn(scope string, scopes []string) bool {
	for _, s := range scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// BlankRunes is s with every rune replaced by a space of the same width
// in bytes, so that neither byte nor rune positions after it move.
func BlankRunes(s string) string {
	return string(blankRunes(s))
}

// blankRunes is s with every rune replaced by a space of the same width
// in bytes, so that neither byte nor rune positions after it move.
func blankRunes(s string) []byte {
	var out []byte
	for _, r := range s {
		switch utf8.RuneLen(r) {
		case 1:
			out = append(out, ' ')
		case 2:
			out = append(out, "\u00a0"...)
		case 3:
			out = append(out, "\u3000"...)
		default:
			out = append(out, "\U000e0020"...)
		}
	}
	return out
}

// summaryCache builds a block's summarize.Document once.
type summaryCache struct {
	once sync.Once
	doc  *summarize.Document
}

// Summarize returns the block's document statistics, computed once and
// shared by every rule that reads them. Safe to call concurrently.
func (b *Block) Summarize() *summarize.Document {
	if b.summary == nil {
		// Built without NewBlock, so there is nowhere to keep it.
		return summarize.NewDocument(unmasked(b.Text))
	}
	b.summary.once.Do(func() {
		b.summary.doc = summarize.NewDocument(unmasked(b.Text))
	})
	return b.summary.doc
}

// unmasked is text without the runs of `*` that stand for what was masked,
// code or a converter's mark, which are no words or sentences.
func unmasked(text string) string {
	if !strings.Contains(text, "*") {
		return text
	}
	b := []byte(text)
	for i := 0; i < len(b); {
		if b[i] != '*' || (i > 0 && !isSpace(b[i-1]) && !(i > 1 && b[i-2] == 0xc2 && b[i-1] == 0xa0)) {
			i++
			continue
		}
		j := i
		for j < len(b) && b[j] == '*' {
			j++
		}
		if j == len(b) || isSpace(b[j]) {
			for k := i; k < j; k++ {
				b[k] = ' '
			}
		}
		i = j
	}
	return string(b)
}

func isSpace(c byte) bool { return c == ' ' || c == '\n' || c == '\t' }

// A Run is a piece of a block's text and where it came from: At indexes the
// block, Src the source, and N is how long both are.
type Run struct {
	At, Src, N int
}

// SourceOffset returns where index i of Text sits in Context, or -1 if that
// part of the block was never mapped.
func (b *Block) SourceOffset(i int) int {
	if b.Offset >= 0 {
		return b.Offset + i
	}
	for _, r := range b.Runs {
		if i >= r.At && i < r.At+r.N {
			return r.Src + (i - r.At)
		}
	}
	return -1
}

// withRuns returns a copy of b carrying the runs of `parent` that fall within
// [start, start+len(b.Text)), rebased onto b's own text.
func (b Block) withRuns(parent []Run, start int) Block {
	if start < 0 || len(parent) == 0 {
		return b
	}

	end := start + len(b.Text)
	for _, r := range parent {
		lo, hi := max(r.At, start), min(r.At+r.N, end)
		if lo >= hi {
			continue
		}
		b.Runs = append(b.Runs, Run{At: lo - start, Src: r.Src + (lo - r.At), N: hi - lo})
	}
	return b
}

// NewBlock makes a new Block with prepared text and a Selector.
func NewBlock(ctx, txt, sel string) Block {
	return NewLinedBlock(ctx, txt, sel, -1)
}

// NewLinedBlock creates a Block with an already-known location.
//
// The block's offset is 0 when it *is* its own context, and otherwise unknown;
// callers that carve a block out of a larger one should set Offset themselves.
func NewLinedBlock(ctx, txt, sel string, line int) Block {
	offset := -1
	if ctx == "" {
		ctx = txt
		offset = 0
	}

	return Block{
		Context: ctx,
		Text:    txt,
		Lower:   strings.ToLower(txt),
		Scope:   sel,
		Parent:  sel,
		Line:    line,
		Offset:  offset,
		runes:   &runeIndex{text: txt},
		summary: &summaryCache{},
		spans:   &inlineIndex{}}
}

// at returns a copy of blk positioned at the given offset within its context.
func (b Block) at(offset int) Block {
	b.Offset = offset
	return b
}

// resolveOffset returns where Text sits within Context.
//
// Blocks built from markup are handed a context they were carved out of but
// not told where, so their offset starts out unknown. It can still be
// recovered when Text occurs exactly once -- and only then: with several
// occurrences there is no way to tell which one this block is, and guessing
// would reintroduce the mislocation this is meant to prevent.
func (b *Block) resolveOffset() int {
	if b.Offset >= 0 {
		return b.Offset
	}
	if b.Text == b.Context {
		return 0
	}
	if len(b.Runs) > 0 {
		// Placed by its runs: a single copy found by search is another block.
		return -1
	}

	// Recovering the offset means scanning the context, once per block. On a
	// large document that is quadratic, so give up past a threshold and let
	// the caller fall back to locating alerts by search. Blocks carved out of
	// markup have contexts of a paragraph or so; a context this large means
	// the offset was not threaded through, which is the real fix.
	if len(b.Context) > maxOffsetScan {
		return -1
	}

	// Find the first occurrence, then look for a second starting just past it.
	// strings.Count would scan the whole context to completion; this stops at
	// the second hit, and skips the search entirely once it is clear there is
	// no first one.
	first := strings.Index(b.Context, b.Text)
	if first < 0 {
		return -1
	}
	if strings.Contains(b.Context[first+len(b.Text):], b.Text) {
		return -1
	}
	return first
}

// Info handles NLP-related tasks.
//
// Assigning this on a per-file basis allows us to handle multi-language
// projects -- one file might be `en` while another is `ja`, for example.
type Info struct {
	Lang         string // Language of the file.
	Scope        string // The file's ext scope.
	Tagging      bool   // Does the file need POS tagging?
	Segmentation bool   // Does the file need sentence segmentation?
	Splitting    bool   // Does the file need paragraph splitting?
}

// An NLP provider is a library to implements part-of-speech tagging, sentence
// segmentation, and word tokenization.
//
// The default implementation is the pure-Go prose library, but the goal is to
// allow (fairly) seamless integration with non-Go libraries too (such as
// spaCy).
//
// split says whether block holds paragraphs: only then does splitting apply.
// Headings, list items, and table cells are segmented into sentences like any
// other prose, but they are not paragraphs, and a rule scoped to `paragraph`
// must not reach them. See #1132.
func (n *Info) Compute(block *Block, split bool) ([]Block, error) {
	seg := func(text string) []string { return Segment(n.Lang, text) }
	return n.doNLP(block, seg, split)
}

// offsetOf locates piece within blk.Text and returns its offset in blk's
// context, or -1 if it cannot be placed.
//
// cursor advances past each piece so that repeated text resolves to successive
// occurrences rather than always the first -- which is the whole point of
// tracking offsets instead of searching for them later.
func offsetOf(blk *Block, base int, piece string, cursor *int) (int, int) {
	if *cursor > len(blk.Text) {
		return -1, -1
	}

	i := strings.Index(blk.Text[*cursor:], piece)
	if i < 0 {
		// A segmenter that rewrites text can return something that is not a
		// substring of the input.
		return -1, -1
	}

	start := *cursor + i
	*cursor = start + len(piece)

	if base < 0 {
		// The piece is placed within the block, which is itself unplaced; the
		// runs it inherits are what will locate it.
		return start, -1
	}
	return start, base + start
}

func (n *Info) doNLP(blk *Block, seg segmenter, split bool) ([]Block, error) {
	blks := []Block{}

	ctx := blk.Context
	idx := blk.Line
	base := blk.resolveOffset()

	if n.Splitting && split {
		cursor := 0
		for _, p := range strings.SplitAfter(blk.Text, "\n\n") {
			b := NewLinedBlock(ctx, p, "paragraph."+blk.Scope, idx)
			start, off := offsetOf(blk, base, p, &cursor)
			blks = append(blks, b.at(off).withRuns(blk.Runs, start).withInline(blk.Inline, start).withGaps(blk.Gaps, start))
		}
	}

	if n.Segmentation {
		cursor := 0
		for _, s := range seg(blk.Text) {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			b := NewLinedBlock(ctx, s, "sentence."+blk.Scope, idx)
			start, off := offsetOf(blk, base, s, &cursor)
			blks = append(blks, b.at(off).withRuns(blk.Runs, start).withInline(blk.Inline, start).withGaps(blk.Gaps, start))
		}
	}

	// The block itself, which is what most rules run against. It needs the
	// offset as much as its children do.
	blks = append(
		blks, NewLinedBlock(ctx, blk.Text, blk.Scope, idx).at(base).withRuns(blk.Runs, 0).withInline(blk.Inline, 0).withGaps(blk.Gaps, 0))

	return blks, nil
}
