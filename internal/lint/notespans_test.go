package lint

import "testing"

func TestFootnoteSpans(t *testing.T) {
	src := "Text[^a] and `[^x]`.\n\n[^a]: one\n    more\n\nnot\n\n[^b]:\n\n```\n[^c]: code [^d]\n```\n"
	want := []struct{ scope, text string }{
		{"footnote.definition", "[^a]: one\n    more"},
		{"footnote.definition", "[^b]:"},
		{"footnote.reference", "[^a]"},
	}
	got := footnoteSpans(src)
	if len(got) != len(want) {
		t.Fatalf("got %d spans, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].Scope != w.scope || src[got[i].Begin:got[i].End] != w.text {
			t.Errorf("span %d: got %s %q, want %s %q", i, got[i].Scope, src[got[i].Begin:got[i].End], w.scope, w.text)
		}
	}
	if footnoteSpans("no notes here") != nil {
		t.Error("a page with no footnotes has no spans")
	}
}
