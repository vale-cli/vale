//go:build !vale_noconvert

package lint

import (
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// TestBlocksKeepTheirPlaceAfterMadeUpText holds each block to where it is
// written when the converter has put text before it that the page does not
// hold where it is read: a table of contents, an admonition's title. The
// search for that text ran ahead, and every block behind it lost its place.
func TestBlocksKeepTheirPlaceAfterMadeUpText(t *testing.T) {
	pages := map[string]string{
		".rst": "Title\n=====\n\n.. contents::\n\nFirst\n-----\n\nA paragraph of the first part. [1]_\n\n" +
			".. note::\n\n   The body of the note.\n\nAfter the note comes this.\n\n" +
			"Note\n----\n\nThe last part is named as the admonition is.\n\n" +
			"Last\n----\n\n.. [1] The footnote.\n\nSyntax Details and [1] again.\n",
		".adoc": "= Title\n:toc:\n\n== First\n\nA paragraph of the first part.\n\n" +
			"NOTE: The body of the note.\n\nAfter the note comes this.\n\n" +
			"== Note\n\nThe last part is named as the admonition is.\n",
	}
	for ext, page := range pages {
		linter := demoLinter(t)
		linter.Manager.Config.Flags.InExt = ext

		placed := map[string]int{}
		linter.BlockHook = func(blk nlp.Block) {
			if !strings.HasPrefix(blk.Scope, "raw") {
				placed[blk.Text] = blk.Offset
			}
		}
		if _, err := linter.LintString(page); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{
			"After the note comes this.",
			"The last part is named as the admonition is.",
		} {
			at, ok := placed[text]
			if !ok {
				t.Errorf("%s: no block %q among %v", ext, text, placed)
			} else if want := strings.Index(page, text); at != want {
				t.Errorf("%s: %q placed at %d, written at %d", ext, text, at, want)
			}
		}
	}
}

// TestAnchorBringsTheSearchBack holds the walker to the line it is given:
// once a search has run ahead, a block written before where it stopped is
// found again from its own line, and not an earlier copy of its text.
func TestAnchorBringsTheSearchBack(t *testing.T) {
	page := "one\n\nsame words\n\nthree\n\nsame words\n\nlast\n"
	w := &walker{context: []byte(page)}

	// The search for text the page holds further on has run to the end.
	w.cursor, w.srcCursor = len(page), len(page)
	if at := w.locate("three"); at != -1 {
		t.Fatalf("found %d from the end of the page", at)
	}

	w.anchor("5")
	if at, want := w.locate("three"), strings.Index(page, "three"); at != want {
		t.Errorf("after the anchor, placed at %d, written at %d", at, want)
	}
	w.anchor("7")
	if at, want := w.locate("same words"), strings.LastIndex(page, "same words"); at != want {
		t.Errorf("the second copy placed at %d, written at %d", at, want)
	}

	// A line the page does not have, or none, moves nothing.
	before := w.cursor
	w.anchor("")
	w.anchor("99")
	w.anchor("x")
	if w.cursor != before {
		t.Errorf("the cursor moved from %d to %d", before, w.cursor)
	}
}
