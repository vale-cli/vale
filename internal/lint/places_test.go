//go:build !vale_noconvert

package lint

import (
	"strconv"
	"strings"
	"testing"

	org "github.com/vale-cli/vale/v3/internal/goorg"
)

// placesOf reads, from converted HTML, where each element of the given tags
// was said to start.
func placesOf(t *testing.T, html, attr string) []int {
	t.Helper()
	var at []int
	for _, part := range strings.Split(html, attr+`="`)[1:] {
		n, err := strconv.Atoi(part[:strings.IndexByte(part, '"')])
		if err != nil {
			t.Fatal(err)
		}
		at = append(at, n)
	}
	return at
}

// An HTML page's blocks say where they are written, and nothing else of the
// page is changed.
func TestMarkHTMLBlocks(t *testing.T) {
	src := "<!doctype html>\n<h1 id=\"a\">One</h1><p>Two <em>and</em> a half</p>\n" +
		"<script>if (a < b) { p = \"<p>no</p>\" }</script>\n<UL>\n<li>Three</li>\n</UL>\n<p>Unclosed"
	got := markHTMLBlocks(src)

	if back := strings.NewReplacer().Replace(got); strings.Contains(back, "<em "+posAttr) {
		t.Errorf("an inline element was placed:\n%s", got)
	}
	plain := got
	for _, at := range placesOf(t, got, posAttr) {
		plain = strings.Replace(plain, ` `+posAttr+`="`+strconv.Itoa(at)+`"`, "", 1)
		if src[at] != '<' {
			t.Errorf("%d is not where a tag opens: %q", at, src[at:min(len(src), at+12)])
		}
	}
	if plain != src {
		t.Errorf("more than the attribute changed:\n%s", plain)
	}
	for _, tag := range []string{"<h1", "<p", "<UL", "<li"} {
		want := tag + ` ` + posAttr + `="` + strconv.Itoa(strings.Index(src, tag)) + `"`
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"<p `+posAttr) {
		t.Errorf("a script's text was read as markup:\n%s", got)
	}
}

// A LaTeX heading, paragraph and item say where they start, at or before
// their text and after what came before them.
func TestTeXPlaces(t *testing.T) {
	src := "\\documentclass{article}\n\\begin{document}\n\\section{One}\n\nA first paragraph\nof two lines.\n\n" +
		"\\begin{itemize}\n\\item An item here\n\\end{itemize}\n\nA \\emph{second} one.\n\\end{document}\n"

	if got := texToHTML(src); strings.Contains(got, posAttr) {
		t.Errorf("places were written unasked:\n%s", got)
	}

	got := texToHTML(src, true)
	for text, tag := range map[string]string{
		"One": "<h", "first": "<p", "An item": "<li", "second": "<p",
	} {
		i := strings.Index(got, text)
		open := strings.LastIndex(got[:i], tag)
		if open < 0 {
			t.Fatalf("no %s before %q in:\n%s", tag, text, got)
		}
		places := placesOf(t, got[open:i], posAttr)
		if len(places) == 0 {
			t.Errorf("%q has no place in:\n%s", text, got)
			continue
		}
		at, want := places[0], strings.Index(src, text)
		if at > want || want-at > 40 {
			t.Errorf("%q is at %d, said to start at %d", text, want, at)
		}
	}
}

// An Org paragraph, headline and list item keep the line they start on.
func TestOrgLines(t *testing.T) {
	src := "* One\n\nA first paragraph\nof two lines.\n\n- an item\n\n  with a second paragraph\n\n** Two\nLast.\n"
	writer := org.NewHTMLWriter()
	writer.LineAttr = func(line int) string { return ` ` + lineAttr + `="` + strconv.Itoa(line) + `"` }
	doc := org.New().ParseLines(strings.NewReader(src), "")
	doc.Outline.Children = nil // no table of contents, as when linting
	got, err := doc.Write(writer)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(src, "\n")
	for _, text := range []string{"One", "A first", "an item", "Two", "Last."} {
		line := 0
		for i, l := range lines {
			if strings.Contains(l, text) {
				line = i + 1
			}
		}
		i := strings.Index(got, text)
		open := strings.LastIndex(got[:i], lineAttr)
		if open < 0 || len(placesOf(t, got[open:i], lineAttr)) == 0 || placesOf(t, got[open:i], lineAttr)[0] != line {
			t.Errorf("%q is on line %d; the HTML before it:\n%s", text, line, got[:i])
		}
	}

	plain, err := org.New().Parse(strings.NewReader(src), "").Write(org.NewHTMLWriter())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, lineAttr) {
		t.Errorf("lines were written unasked:\n%s", plain)
	}
}

// A QDoc paragraph, heading and item say the line they start on.
func TestQDocLines(t *testing.T) {
	src := "/*!\n    \\page a.html\n    \\title One\n\n    A first paragraph\n    of two lines.\n\n" +
		"    \\section1 Two\n    \\list\n    \\li An item\n    \\endlist\n\n    Last.\n*/\n"

	if got := qdocToHTML(src); strings.Contains(got, lineAttr) {
		t.Errorf("lines were written unasked:\n%s", got)
	}

	got := qdocConvert(src, false, true)
	lines := strings.Split(src, "\n")
	for _, text := range []string{"One", "A first", "Two", "An item", "Last."} {
		line := 0
		for i, l := range lines {
			if strings.Contains(l, text) {
				line = i + 1
			}
		}
		i := strings.Index(got, text)
		open := strings.LastIndex(got[:i], lineAttr)
		if open < 0 || placesOf(t, got[open:i], lineAttr)[0] != line {
			t.Errorf("%q is on line %d; the HTML:\n%s", text, line, got)
		}
	}
}
