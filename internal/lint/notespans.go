package lint

import (
	"regexp"
	"strings"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// A page's footnotes as written, which a rule reads as `footnote`:
//
//   - footnote.definition: `[^label]: text`, with the lines under it that
//     are written further in.
//   - footnote.reference: `[^label]` anywhere else.
//
// They are found in the page and not in its blocks: a definition with no
// text is no footnote to the parser, and one whose text starts on the
// line below is two blocks. Neither is looked for in fenced code, and a
// reference in a code span is none.
var (
	reNoteDefinition = regexp.MustCompile(`(?m)^[ \t>]{0,3}\[\^([^\]\s]+)\]:`)
	reNoteReference  = regexp.MustCompile(`\[\^([^\]\s]+)\]`)
)

func footnoteSpans(src string) []nlp.Inline {
	if !strings.Contains(src, "[^") {
		return nil
	}
	fences := check.FenceRanges(src)
	inCode := func(at int) bool {
		for _, f := range fences {
			if at >= f[0] && at < f[1] {
				return true
			}
		}
		return false
	}

	var spans []nlp.Inline
	// Where each definition's label ends: that `[^label]` is no reference.
	labels := map[int]bool{}
	for _, m := range reNoteDefinition.FindAllStringIndex(src, -1) {
		if inCode(m[0]) {
			continue
		}
		labels[m[1]-1] = true
		stop := len(src)
		if nl := strings.IndexByte(src[m[0]:], '\n'); nl >= 0 {
			stop = m[0] + nl
		}
		for stop < len(src) {
			next := len(src)
			if nl := strings.IndexByte(src[stop+1:], '\n'); nl >= 0 {
				next = stop + 1 + nl
			}
			line := src[stop+1 : next]
			if !(strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) || strings.TrimSpace(line) == "" {
				break
			}
			stop = next
		}
		spans = append(spans, nlp.Inline{Scope: "footnote.definition", Begin: m[0], End: stop})
	}
	for _, m := range reNoteReference.FindAllStringIndex(src, -1) {
		if labels[m[1]] || inCode(m[0]) {
			continue
		}
		// In a code span: an odd number of backticks before it on its
		// line, and one after.
		start := strings.LastIndexByte(src[:m[0]], '\n') + 1
		if strings.Count(src[start:m[0]], "`")%2 == 1 {
			rest := src[m[1]:]
			if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
				rest = rest[:nl]
			}
			if strings.Contains(rest, "`") {
				continue
			}
		}
		spans = append(spans, nlp.Inline{Scope: "footnote.reference", Begin: m[0], End: m[1]})
	}
	return spans
}
