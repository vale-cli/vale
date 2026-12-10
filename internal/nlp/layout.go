package nlp

// A Layout is how a block is laid out on the page as written: the counts a
// `metric` formula and a script read by name. A block has most of them and
// not all: a heading's level is no paragraph's.
//
// It was a map, built for every block and read by every rule on it, and
// that was a twentieth of a run. The names are fixed, so it is an array.
type Layout struct {
	has uint64
	n   [layoutSize]int
}

// The counts of a Layout.
const (
	LayoutLine = iota
	LayoutLines
	LayoutWidth
	LayoutWrap
	LayoutWidthLine
	LayoutWrapLine
	LayoutItem
	LayoutNumber
	LayoutListIndent
	LayoutListStart
	LayoutListSecond
	LayoutListDepth
	LayoutListBegin
	LayoutListEnd
	LayoutListItem
	LayoutListLoose
	LayoutListTight
	LayoutListSplit
	LayoutListAligned
	LayoutNumberWidth
	LayoutListSingle
	LayoutMarkerSpace
	LayoutListAfterList
	LayoutFrontMatter
	LayoutIndent
	LayoutBlankBefore
	LayoutBlankAfter
	LayoutBlankAfterLine
	LayoutCommentBefore
	LayoutFirst
	LayoutLast
	LayoutAfterFrontMatter
	LayoutHeadingLevel
	LayoutHeadingPrev
	LayoutHeadingSeen
	LayoutHeadingSeenBeside
	LayoutFenceClosed
	layoutSize
)

// layoutNames is each count's name, as a rule writes it.
var layoutNames = [layoutSize]string{
	LayoutLine:              "line",
	LayoutLines:             "lines",
	LayoutWidth:             "width",
	LayoutWrap:              "wrap",
	LayoutWidthLine:         "width_line",
	LayoutWrapLine:          "wrap_line",
	LayoutItem:              "item",
	LayoutNumber:            "number",
	LayoutListIndent:        "list_indent",
	LayoutListStart:         "list_start",
	LayoutListSecond:        "list_second",
	LayoutListDepth:         "list_depth",
	LayoutListBegin:         "list_begin",
	LayoutListEnd:           "list_end",
	LayoutListItem:          "list_item",
	LayoutListLoose:         "list_loose",
	LayoutListTight:         "list_tight",
	LayoutListSplit:         "list_split",
	LayoutListAligned:       "list_aligned",
	LayoutNumberWidth:       "number_width",
	LayoutListSingle:        "list_single",
	LayoutMarkerSpace:       "marker_space",
	LayoutListAfterList:     "list_after_list",
	LayoutFrontMatter:       "front_matter",
	LayoutIndent:            "indent",
	LayoutBlankBefore:       "blank_before",
	LayoutBlankAfter:        "blank_after",
	LayoutBlankAfterLine:    "blank_after_line",
	LayoutCommentBefore:     "comment_before",
	LayoutFirst:             "first",
	LayoutLast:              "last",
	LayoutAfterFrontMatter:  "after_front_matter",
	LayoutHeadingLevel:      "heading_level",
	LayoutHeadingPrev:       "heading_prev",
	LayoutHeadingSeen:       "heading_seen",
	LayoutHeadingSeenBeside: "heading_seen_beside",
	LayoutFenceClosed:       "fence_closed",
}

// layoutKey is the count a name is, or -1.
func layoutKey(name string) int {
	switch name {
	case "line":
		return LayoutLine
	case "lines":
		return LayoutLines
	case "width":
		return LayoutWidth
	case "wrap":
		return LayoutWrap
	case "width_line":
		return LayoutWidthLine
	case "wrap_line":
		return LayoutWrapLine
	case "item":
		return LayoutItem
	case "number":
		return LayoutNumber
	case "list_indent":
		return LayoutListIndent
	case "list_start":
		return LayoutListStart
	case "list_second":
		return LayoutListSecond
	case "list_depth":
		return LayoutListDepth
	case "list_begin":
		return LayoutListBegin
	case "list_end":
		return LayoutListEnd
	case "list_item":
		return LayoutListItem
	case "list_loose":
		return LayoutListLoose
	case "list_tight":
		return LayoutListTight
	case "list_split":
		return LayoutListSplit
	case "list_aligned":
		return LayoutListAligned
	case "number_width":
		return LayoutNumberWidth
	case "list_single":
		return LayoutListSingle
	case "marker_space":
		return LayoutMarkerSpace
	case "list_after_list":
		return LayoutListAfterList
	case "front_matter":
		return LayoutFrontMatter
	case "indent":
		return LayoutIndent
	case "blank_before":
		return LayoutBlankBefore
	case "blank_after":
		return LayoutBlankAfter
	case "blank_after_line":
		return LayoutBlankAfterLine
	case "comment_before":
		return LayoutCommentBefore
	case "first":
		return LayoutFirst
	case "last":
		return LayoutLast
	case "after_front_matter":
		return LayoutAfterFrontMatter
	case "heading_level":
		return LayoutHeadingLevel
	case "heading_prev":
		return LayoutHeadingPrev
	case "heading_seen":
		return LayoutHeadingSeen
	case "heading_seen_beside":
		return LayoutHeadingSeenBeside
	case "fence_closed":
		return LayoutFenceClosed
	}
	return -1
}

// Put sets a count.
func (l *Layout) Put(key, n int) {
	l.has |= 1 << key
	l.n[key] = n
}

// At is a count, and 0 for one the block hasn't.
func (l *Layout) At(key int) int {
	if l == nil {
		return 0
	}
	return l.n[key]
}

// Get is a count by its name, and whether the block has it.
func (l *Layout) Get(name string) (int, bool) {
	if l == nil {
		return 0, false
	}
	key := layoutKey(name)
	if key < 0 || l.has&(1<<key) == 0 {
		return 0, false
	}
	return l.n[key], true
}

// Each calls fn with every count the block has.
func (l *Layout) Each(fn func(name string, n int)) {
	if l == nil {
		return
	}
	for key, name := range layoutNames {
		if l.has&(1<<key) != 0 {
			fn(name, l.n[key])
		}
	}
}

// EachOrZero is Each over every count there is, with 0 for one the
// block hasn't.
func (l *Layout) EachOrZero(fn func(name string, n int)) {
	if l == nil {
		return
	}
	for key, name := range layoutNames {
		fn(name, l.n[key])
	}
}

// Map is the counts by name, for a reader that wants them all.
func (l *Layout) Map() map[string]int {
	if l == nil {
		return nil
	}
	out := make(map[string]int, layoutSize)
	l.Each(func(name string, n int) { out[name] = n })
	return out
}
