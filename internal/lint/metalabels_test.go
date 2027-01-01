package lint

import (
	"strings"
	"testing"
)

// A page's footnotes and labeled links are read where it writes them, and
// what only looks like one is passed over.
func TestPageLabels(t *testing.T) {
	never := func(int) bool { return false }
	for _, tt := range []struct {
		ext, src, want string
	}{
		{".md", "[g] and [text](g) and [x][G].\n\n[g]: u\n", "reference:g, reference:G, definition:g"},
		{".org", "A[fn:a] and [[https://x.y][b]] [[h:p]].\n\n[fn:a] Note.\n", "footnote-reference:a, reference:h, footnote:a"},
		{".adoc", "A{nbsp}b {url}[c] and footnote:x[].\n", "reference:url, footnote-reference:x"},
		{".adoc", ":url: https://a.b\n\nfootnote:x[Text.]\n", "definition:url, footnote:x, footnote-reference:x"},
		{".rst", "See `a b`_ and cc_ and [1]_.\n\n.. _a b: https://x.y\n.. [1] Note.\n", "reference:a b, reference:cc, footnote-reference:1, definition:a b, footnote:1"},
		{".rst", "Called as `with_(x)` it has no `_sub` set, and ```Title`_`` is code. See (`a`_) `b`_.\n", "reference:a, reference:b"},
		{".tex", "\\footnote[2]{a} \\footnotemark[3] \\footnotetext[3]{b}\n", "footnote:2, footnote-reference:2, footnote-reference:3, footnote:3"},
		{".typ", "#footnote[a] <n> and #footnote(<n>)\n", "footnote:n, footnote-reference:n, footnote-reference:n"},
	} {
		var got []string
		var used, defined []string
		if tt.ext == ".md" {
			used, defined = []string{"g"}, []string{"g"}
		}
		for _, l := range pageLabels(tt.ext, tt.src, defined, used, never) {
			got = append(got, l.kind+":"+l.value)
		}
		if strings.Join(got, ", ") != tt.want {
			t.Errorf("%s %q:\n got  %s\n want %s", tt.ext, tt.src, strings.Join(got, ", "), tt.want)
		}
	}
}
