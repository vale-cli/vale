package check

import (
	"slices"
	"strings"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// outsideExcluded is the matches in a block as written that do not start
// inside an inline element the rule's scope negates: `raw & doc(p) & ~code`
// passes over what is in a code span. A block of prose has such text
// blanked before a rule reads it; a block as written is read as it is, so
// the rule's matches are what is narrowed.
//
// A rule that reports each match has its alerts narrowed after it runs. One
// that weighs its matches against each other, as `consistency` does, has to
// narrow them first, and does it here.
func outsideExcluded(blk nlp.Block, def Definition, matches [][]int) [][]int {
	if len(matches) == 0 || len(blk.Inline) == 0 || !strings.HasPrefix(blk.Scope, RawBlock) {
		return matches
	}
	excluded := NewScope(def.Scope).Excluded
	if len(excluded) == 0 {
		return matches
	}
	kept := matches[:0]
	for _, m := range matches {
		inside := false
		if at, _, ok := blk.ByteSpan(m[0], m[1]); ok {
			for _, in := range blk.Inline {
				if at > in.Begin && at < in.End && slices.Contains(excluded, inlineKind(in.Scope)) {
					inside = true
					break
				}
			}
		}
		if !inside {
			kept = append(kept, m)
		}
	}
	return kept
}

// inlineKind is what an inline element is, without what sort of one: a
// link written `[text](to)` is `link.inline`, and a `link`.
func inlineKind(scope string) string {
	kind, _, _ := strings.Cut(scope, ".")
	return kind
}
