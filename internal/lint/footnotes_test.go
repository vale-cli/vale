package lint

import (
	"bytes"
	"strings"
	"testing"

	"github.com/yuin/goldmark/text"
)

// A footnote is written where the page defines it, so the text after it
// isn't looked for inside it.
func TestFootnotesInPlace(t *testing.T) {
	src := []byte("One[^b] two[^a].\n\n[^a]: First **note**.\n\nMiddle.\n\n[^b]: Second note.\n\nLast.\n")

	var buf bytes.Buffer
	doc := goldMd.Parser().Parse(text.NewReader(src))
	if err := goldMd.Renderer().Render(&buf, src, doc); err != nil {
		t.Fatal(err)
	}
	out := buf.String()

	last := -1
	for _, want := range []string{"One", "First <strong>note</strong>", "Middle.", "Second note.", "Last."} {
		at := strings.Index(out, want)
		if at < last {
			t.Fatalf("%q is out of order in:\n%s", want, out)
		}
		last = at
	}
	if strings.Contains(out, `class="footnotes"`) {
		t.Errorf("an empty footnote list was left behind:\n%s", out)
	}
}
