package lint

import (
	"bytes"
	"strings"
	"testing"

	"github.com/yuin/goldmark/text"
)

// Each block says which lines it was written on, nested ones too, with the
// lines that are only markup: a setext underline, a fence, a rule.
func TestSourceLines(t *testing.T) {
	src := []byte("Title\n=====\n\n- item\n  ```diff\n  + added\n  ```\n- next\n\n***\n\n> quote\n\n```\n```\n\n    indented\n")

	doc := goldMd.Parser().Parse(text.NewReader(src))
	markSourceLines(doc, src, string(src))
	var buf bytes.Buffer
	if err := goldMd.Renderer().Render(&buf, src, doc); err != nil {
		t.Fatal(err)
	}
	out := buf.String()

	for _, want := range []string{
		`<h1 data-vale-src="1-2">`,
		`<ul data-vale-src="4-8">`,
		`<li data-vale-src="4-7">`,
		`<pre data-vale-src="5-7" class="fenced"><code class="language-diff">`,
		`<li data-vale-src="8-8">`,
		`<hr data-vale-src="10-10">`,
		`<blockquote data-vale-src="12-12">`,
		`<pre data-vale-src="14-15" class="fenced"><code>`,
		`<pre data-vale-src="17-17"><code>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
}

// Front matter is rewritten as a fence before parsing, which adds lines:
// a block below it still says the lines the file has it on.
func TestSourceLinesAfterFrontMatter(t *testing.T) {
	written := "---\ntitle: T\n---\n\n# Title\n\nText `x`.\n"
	parsed := "\n```\ntitle: T\n```\n\n\n# Title\n\nText ``x``.\n"

	src := []byte(parsed)
	doc := goldMd.Parser().Parse(text.NewReader(src))
	markSourceLines(doc, src, written)
	var buf bytes.Buffer
	if err := goldMd.Renderer().Render(&buf, src, doc); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{`<h1 data-vale-src="5-5">`, `<p data-vale-src="7-7">`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
}

// A line a pattern rewrote in place is paired with its original, even when
// the lines after it are alike: taken for a line added, every block below
// it was placed a line off.
func TestLineMapRewrittenLine(t *testing.T) {
	written := strings.Split("a\nSelect {{< icon >}}.\n\n\nb\nc", "\n")
	parsed := strings.Split("a\nSelect `{{< icon >}}`.\n\n\nb\nc", "\n")
	to := lineMap(parsed, written)
	for i := 1; i <= len(parsed); i++ {
		if to[i] != i {
			t.Fatalf("line %d paired with %d: %v", i, to[i], to)
		}
	}

	// And front matter, which a pattern wraps in a fence of its own.
	written = strings.Split("---\ntitle: T\n---\n\n# T\n\nText.", "\n")
	parsed = strings.Split("\n```\ntitle: T\n```\n\n\n# T\n\nText.", "\n")
	to = lineMap(parsed, written)
	if to[7] != 5 || to[9] != 7 {
		t.Fatalf("after front matter: %v", to)
	}
}
