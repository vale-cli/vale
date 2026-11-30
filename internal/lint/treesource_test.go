package lint

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// tokens reads every token next gives, as text to compare.
func tokens(next func() (html.TokenType, html.Token)) []string {
	var out []string
	for {
		tt, tok := next()
		if tt == html.ErrorToken {
			return out
		}
		out = append(out, fmt.Sprintf("%v %q %v", tt, tok.Data, tok.Attr))
	}
}

// retokenized is the document written out and tokenized again, as the
// walker reads a page that was not parsed for it.
func retokenized(t *testing.T, doc *html.Node) []string {
	t.Helper()
	var buf bytes.Buffer
	if err := html.Render(&buf, doc); err != nil {
		t.Fatal(err)
	}
	z := html.NewTokenizer(&buf)
	return tokens(func() (html.TokenType, html.Token) {
		tt := z.Next()
		tok := z.Token()
		if tt == html.StartTagToken && proseRawText[tok.Data] {
			z.NextIsNotRawText()
		}
		return tt, tok
	})
}

// The tree is read as the tokens writing it out and tokenizing it gives.
func TestTreeSourceMatchesTokenizer(t *testing.T) {
	pages := []string{
		"<p>One <b>two</b> &amp; three<br>four</p>",
		"<pre>\n\nleading break</pre><pre>none</pre><textarea>\nx</textarea>",
		"<p>a<!-- vale off -->b<!-- vale on --></p><hr><img src=x alt='a &lt; b'>",
		"<p>Write the <title> tag, then <b>bold</b>.</p>",
		"<xmp><b>shown</b> as &amp; written</xmp><p>after</p>",
		"<noembed><i>x</i></noembed><noframes>y <u>z</u></noframes>",
		"<script>if (a < b) { x(); }</script><style>p > b { }</style><p>t</p>",
		"<svg viewBox='0 0 1 1'><foreignObject><p>in</p></foreignObject><a xlink:href='#x'>l</a></svg>",
		"<table><tr><td>cell</td></tr></table><ul><li>one<li>two</ul>",
		"<!DOCTYPE html><html><head><title>T &amp; t</title></head><body><p></p><p> </p></body></html>",
		"<p>unclosed <em>emphasis<p>next</p>",
		"<noscript><p>fallback</p></noscript><iframe><p>raw</p></iframe>",
	}

	// And real pages, rendered from Markdown.
	paths, err := filepath.Glob(filepath.Join("..", "..", "testdata", "fixtures", "*", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Fatal(rerr)
		}
		var buf bytes.Buffer
		if cerr := goldMd.Convert(src, &buf); cerr != nil {
			t.Fatal(cerr)
		}
		pages = append(pages, buf.String())
	}
	if len(pages) < 20 {
		t.Fatalf("only %d pages: the fixtures were not found", len(pages))
	}

	for _, page := range pages {
		doc, perr := html.Parse(strings.NewReader(page))
		if perr != nil {
			t.Fatal(perr)
		}
		wrapSections(doc)
		wrapQuotes(doc)

		got, want := tokens(treeSource(doc)), retokenized(t, doc)
		for i := 0; i < len(got) || i < len(want); i++ {
			var g, w string
			if i < len(got) {
				g = got[i]
			}
			if i < len(want) {
				w = want[i]
			}
			if g != w {
				t.Errorf("token %d of %.60q:\n tree: %s\n text: %s", i, page, g, w)
				break
			}
		}
	}
}
