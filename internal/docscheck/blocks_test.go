package docscheck

import (
	"strings"
	"testing"
)

type want struct {
	kind       string
	start, end int
}

func blocksOf(t *testing.T, html, src string) []want {
	t.Helper()
	var got []want
	for _, b := range Blocks([]byte(html), strings.SplitAfter(src, "\n"), ".md") {
		got = append(got, want{b.Kind, b.Start, b.End})
	}
	return got
}

func check(t *testing.T, got, exp []want) {
	t.Helper()
	if len(got) != len(exp) {
		t.Fatalf("got %v, want %v", got, exp)
	}
	for i := range exp {
		if got[i] != exp[i] {
			t.Errorf("block %d: got %v, want %v", i, got[i], exp[i])
		}
	}
}

func TestBlocksKeepMarkupWithTheirBlock(t *testing.T) {
	src := "---\ntitle: x\n---\n\n# Intro\n\n```go\nfunc main() {}\n```\n\n[![A cat][c]][c]\n\nText after.\n\n[c]: https://x.io/c.png\n"
	html := `<h1>Intro</h1><pre><code>func main() {}</code></pre>` +
		`<p><a href="https://x.io/c.png"><img src="https://x.io/c.png" alt="A cat"></a></p><p>Text after.</p>`
	// The fence lines go with the code; a reference-style image is placed
	// by its alt text, not by the URL in its definition further down.
	check(t, blocksOf(t, html, src), []want{
		{"frontmatter", 1, 3}, {"heading", 5, 5}, {"code", 7, 9},
		{"paragraph", 11, 11}, {"paragraph", 13, 13}, {"raw", 15, 15},
	})
}

// Code written right under a paragraph, with no blank line between them,
// keeps the line that opens it.
func TestCodeKeepsItsOpenerUnderAParagraph(t *testing.T) {
	src := "Run this:\n[source,sh]\n----\nvale sync\n----\n\nThen this:\n```sh\nvale docs\n```\n"
	html := `<p>Run this:</p><pre><code>vale sync</code></pre><p>Then this:</p><pre><code>vale docs</code></pre>`
	check(t, blocksOf(t, html, src), []want{
		{"paragraph", 1, 1}, {"code", 2, 5}, {"paragraph", 7, 7}, {"code", 8, 10},
	})
}

func TestBlocksDontSwallowTheNextOne(t *testing.T) {
	// The table's last word is also the image's alt text: the table ends
	// with its rows, and the emphasis in `_XXX_` is still the word XXX.
	src := "FIXME _XXX_\n\n|===\n|A |XXX\n\n|B, TODO\n|===\n\nimage:logo.png[TODO]\n"
	html := `<p>FIXME <em>XXX</em></p><table><tr><th>A</th><th>XXX</th></tr><tr><td>B, TODO</td></tr></table>` +
		`<p><img src="logo.png" alt="TODO"></p>`
	check(t, blocksOf(t, html, src), []want{{"paragraph", 1, 1}, {"table", 3, 7}, {"image", 9, 9}})
}

func TestBlocksOfPlainText(t *testing.T) {
	got := Blocks(nil, strings.SplitAfter("One\ntwo.\n\n\nThree.\n", "\n"), ".txt")
	if len(got) != 2 || got[0].Start != 1 || got[0].End != 2 || got[1].Start != 5 || !got[1].Prose {
		t.Errorf("got %+v", got)
	}
}

func TestBlocksGroupContainers(t *testing.T) {
	// A MyST note and the tab set after it: each one block, fences and all,
	// and the opening fence of the next isn't the first one's close.
	src := "```{note}\n:class: dropdown\n\nOne.\n\nTwo.\n```\n\n::::{tab-set}\n:::{tab-item} A\nThree.\n:::\n::::\n"
	html := `<div class="admonition note"><p class="admonition-title">Note</p><p>One.</p><p>Two.</p></div>` +
		`<div class="tab-set"><div class="tab-item"><p>Three.</p></div></div>`
	got := Blocks([]byte(html), strings.SplitAfter(src, "\n"), ".md")
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got[0].Kind != "container" || got[0].Start != 1 || got[0].End != 7 || len(got[0].Children) < 2 {
		t.Errorf("note: %+v", got[0])
	}
	if got[1].Kind != "container" || got[1].Start != 9 || got[1].End != 13 || !got[1].Prose {
		t.Errorf("tab set: %+v", got[1])
	}
	if !strings.Contains(got[0].HTML, "admonition note") {
		t.Errorf("the note's HTML is its own: %q", got[0].HTML)
	}
}

func TestClosingFences(t *testing.T) {
	for line, want := range map[string]bool{
		"```": true, ":::": true, "----": true, "```{toctree}": false,
		"::::{tab-set}": false, "-": false, "text": false,
	} {
		if closing(line) != want {
			t.Errorf("closing(%q) = %v", line, !want)
		}
	}
}

// A block the reader gives a line is looked for from that line, and the
// one above it ends before it.
func TestBlocksStartOnTheReadersLine(t *testing.T) {
	src := "== header\n\n----\nheader:\n  footer: x\n----\n\n== footer\n\n----\nfooter:\n  header: y\n----\n"
	html := `<div data-vale-line="1"><h2>header</h2><pre data-vale-line="3">header:
  footer: x</pre></div>` +
		`<div data-vale-line="8"><h2>footer</h2><pre data-vale-line="10">footer:
  header: y</pre></div>`
	check(t, blocksOf(t, html, src), []want{{"heading", 1, 1}, {"code", 3, 6}, {"heading", 8, 8}, {"code", 10, 13}})
}

// A title that is not written as it is shown is on the line its reader
// gave it, and not wherever its last word is next written.
func TestBlocksKeepTheReadersLineWhenTheTextIsNotFound(t *testing.T) {
	src := "Caching and ``QuerySet``\\s\n==========================\n\nText.\n\nMore on QuerySets here.\n"
	html := `<h2 data-vale-line="1">Caching and <tt>QuerySet</tt>s</h2><p data-vale-line="4">Text.</p>` +
		`<p data-vale-line="6">More on QuerySets here.</p>`
	got := blocksOf(t, html, src)
	if len(got) == 0 || got[0].kind != "heading" || got[0].start != 1 {
		t.Fatalf("got %v", got)
	}
	if last := got[len(got)-1]; last.kind != "paragraph" || last.start != 6 {
		t.Errorf("got %v", got)
	}
}

// An image's alternative text is among a block's words, so it does not
// carry the block's end to the same text further down.
func TestBlocksEndBeforeLaterAltText(t *testing.T) {
	src := "One image:a.svg[gear icon] here.\n\nTwo is longer.\n\nThree image:a.svg[gear icon] here.\n"
	html := `<p>One <img src="a.svg" alt="gear icon"/> here.</p><p>Two is longer.</p>` +
		`<p>Three <img src="a.svg" alt="gear icon"/> here.</p>`
	got := blocksOf(t, html, src)
	if len(got) != 3 || got[0].end != 1 || got[1].start != 3 || got[2].start != 5 {
		t.Fatalf("got %v", got)
	}
}

// Markup between a word and its punctuation does not hide the word.
func TestBlocksFindAWordApartFromItsPunctuation(t *testing.T) {
	held := Inside([]byte(`<p><strong>Test result</strong>:</p><ul><li><p>Failure stops it.</p></li></ul>`), []string{"* **Test result**:\n", "** Failure stops it.\n"})
	if len(held) < 2 || held[0].Kind != "paragraph" || held[0].Start != 1 || held[0].End != 1 {
		t.Fatalf("got %+v", held)
	}
}
