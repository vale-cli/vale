package docscheck

import (
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

func TestUniqueSlug(t *testing.T) {
	seen := map[string]int{}
	for _, tc := range []struct{ in, want string }{
		{"Install Vale", "install-vale"},
		{"What's `vale sync`?", "whats-vale-sync"},
		{"Démarrer avec Vale", "démarrer-avec-vale"},
		{"Install Vale", "install-vale-1"},
		{"Install Vale", "install-vale-2"},
		{"インストール", "インストール"},
	} {
		if got := uniqueSlug(seen, tc.in); got != tc.want {
			t.Errorf("uniqueSlug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestExplicitIDs(t *testing.T) {
	cases := []struct{ ext, src, id, text string }{
		{".md", "## Setup {#custom}\n", "custom", "Setup"},
		{".md", "## Setup {: #custom .wide}\n", "custom", "Setup"},
		{".mdoc", "## Setup {% #custom %}\n", "custom", "Setup"},
		{".md", "## Plain heading\n", "plain-heading", "Plain heading"},
		{".org", "** Setup\n:PROPERTIES:\n:CUSTOM_ID: custom\n:END:\n", "custom", "Setup"},
	}
	for _, c := range cases {
		lines := strings.SplitAfter(c.src, "\n")
		first := strings.TrimRight(lines[0], "\n")
		text := strings.TrimLeft(first, "#* ")
		set := &core.LinkSet{Anchors: []core.Anchor{{ID: slug(text), Text: text, Level: 2, Line: 1}}}
		explicitIDs(set, lines, c.ext)
		if a := set.Anchors[0]; a.ID != c.id || a.Text != c.text {
			t.Errorf("%q: got #%s %q, want #%s %q", c.src, a.ID, a.Text, c.id, c.text)
		}
	}

	// A MyST target stands alone, and not in code.
	lines := strings.SplitAfter("(custom)=\n## Setup\n\n```\n(not)=\n```\n", "\n")
	set := &core.LinkSet{Anchors: []core.Anchor{{ID: "setup", Text: "Setup", Level: 2, Line: 2}}}
	explicitIDs(set, lines, ".myst")
	if !hasID(set, "custom") || hasID(set, "not") || !hasID(set, "setup") {
		t.Errorf("got %+v", set.Anchors)
	}
}

// A reStructuredText target written on its own is an anchor on its line;
// one with an address after it is a link's.
func TestRSTTargets(t *testing.T) {
	src := "Title\n=====\n\n.. _my target:\n\nPara here.\n\n.. _docs: https://example.com\n"
	html := `<h1 id="title">Title</h1><p id="my-target">Para here.</p>`
	set := Collect([]byte(html), strings.SplitAfter(src, "\n"), ".rst")

	lines := map[string]int{}
	for _, a := range set.Anchors {
		lines[a.ID] = a.Line
	}
	if lines["my-target"] != 4 {
		t.Errorf("my-target is on line %d, want 4", lines["my-target"])
	}
	if _, found := lines["docs"]; found {
		t.Error("a target with an address is not an anchor")
	}
}

// A link with no target is placed by its text, however far past the last
// link that was placed.
func TestEmptyLinkIsPlacedByItsText(t *testing.T) {
	src := "A [first](a.md) link,\none\ntwo\nthree\nfour\nand the [`code`\nlink](b.md#c) then\nan [empty one]() here.\n"
	html := `<p>A <a href="a.md">first</a> link, one two three four and the <a href="b.md#c"><code>code</code> link</a> then an <a href="">empty one</a> here.</p>`
	set := Collect([]byte(html), strings.SplitAfter(src, "\n"), ".md")
	if len(set.Links) != 3 {
		t.Fatalf("got %d links, want 3", len(set.Links))
	}
	if got := set.Links[2]; got.Line != 8 {
		t.Errorf("the empty link is on line %d, want 8", got.Line)
	}
}

// A link written by label is placed at its label's definition, not at the
// first place its target's text is written: `#` is also a heading's mark.
func TestLabeledLinkIsPlacedAtItsDefinition(t *testing.T) {
	src := "Like the [`old` release], and [inline](#).\n\n## A heading\n\nWith [another][] and <https://a.b/#c>.\n\n[`old` release]: #\n[another]: #\n"
	html := `<p>Like the <a href="#"><code>old</code> release</a>, and <a href="#">inline</a>.</p>` +
		`<h2>A heading</h2><p>With <a href="#">another</a> and <a href="https://a.b/#c">https://a.b/#c</a>.</p>`
	set := Collect([]byte(html), strings.SplitAfter(src, "\n"), ".md")
	if len(set.Links) != 4 {
		t.Fatalf("got %d links, want 4", len(set.Links))
	}
	for i, want := range [][2]int{{7, 18}, {1, 40}, {8, 12}, {5, 23}} {
		got := set.Links[i]
		if len(got.Span) != 2 || got.Line != want[0] || got.Span[0] != want[1] {
			t.Errorf("link %d (%q) is at %d:%v, want %d:%d", i, got.Text, got.Line, got.Span, want[0], want[1])
		}
	}
}
