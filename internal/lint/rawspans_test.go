package lint

import (
	"slices"
	"testing"
)

// Each format's own way of writing what a block holds is found, and what
// only looks like one is not: a list's marker, a path, a name with
// underscores, a product of numbers.
func TestFormatSpans(t *testing.T) {
	for _, tt := range []struct {
		ext, text string
		want      []string
	}{
		{".adoc", "Use `code`, *bold* and _lean_ text.", []string{"code:`code`", "strong:*bold*", "emphasis:_lean_"}},
		{".adoc", "* an item with 2 * 3 * 4 and snake_case_name", nil},
		{".adoc", "See xref:guide.adoc[the *full* guide] and <<setup>>.", []string{"link.inline:xref:guide.adoc[the *full* guide]", "url:guide.adoc", "strong:*full*", "link.inline:<<setup>>"}},
		{".adoc", "A `*literal*` is code.", []string{"code:`*literal*`"}},
		{".rst", "Use ``code``, **bold** and *lean* text.", []string{"code:``code``", "strong:**bold**", "emphasis:*lean*"}},
		{".rst", "See `the guide <https://example.com>`_ and `setup`_.", []string{"link.inline:`the guide <https://example.com>`_", "url:https://example.com", "link.shortcut:`setup`_"}},
		{".rst", "Pass *args and **kwargs to :ref:`target`.", nil},
		{".org", "Use ~code~, =verbatim=, *bold* and /lean/ text.", []string{"code:~code~", "code:=verbatim=", "strong:*bold*", "emphasis:/lean/"}},
		{".org", "* A heading with /usr/bin/env in it", nil},
		{".org", "See [[https://example.com][the guide]].", []string{"link.inline:[[https://example.com][the guide]]", "url:https://example.com"}},
		{".html", `<p>Use <code>x</code>, <b>bold</b> and <a href="a.html">a link</a>.</p>`, []string{"code:<code>x</code>", "strong:<b>bold</b>", "link.inline:<a href=\"a.html\">a link</a>", "url:a.html"}},
		{".typ", "Use `code`, *bold* and _lean_ text.", []string{"code:`code`", "strong:*bold*", "emphasis:_lean_"}},
		{".tex", `Use \texttt{code}, \textbf{bold} and \emph{lean} text.`, []string{`code:\texttt{code}`, `strong:\textbf{bold}`, `emphasis:\emph{lean}`}},
		{".adoc", "Go to https://example.com/a for more.", []string{"url.bare:https://example.com/a"}},
	} {
		var got []string
		for _, in := range formatSpans(tt.ext, tt.text) {
			got = append(got, in.Scope+":"+tt.text[in.Begin:in.End])
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s %q:\n got %q\nwant %q", tt.ext, tt.text, got, tt.want)
		}
	}
}
