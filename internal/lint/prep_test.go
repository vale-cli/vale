package lint

import (
	"testing"

	rx "github.com/vale-cli/vale/v3/internal/regex"
)

// Masking never changes a page's length: an alert under a line that came
// out shorter is placed that much too early.
func TestPrepMarkdownKeepsLength(t *testing.T) {
	for _, src := range []string{
		"```json\n{}\n```\n",
		"Use ```` ```{theorem}````. Now `x` and more.\n\nLater text.\n",
		"1. one\n22. two\n3 not a list\n",
		"See [a][ref] and [b].\n\n[ref]: https://example.com\n",
	} {
		if got := prepMarkdown(src); len(got) != len(src) {
			t.Errorf("prepMarkdown(%q) is %d bytes, was %d:\n%q", src, len(got), len(src), got)
		}
	}
	// Only a definition's label is masked, wherever its line is indented.
	src := "See [a]: here.\n\n[a]: https://x.y\n> [b]: https://x.y\n"
	masked := "See [a]: here.\n\n[*]: https://x.y\n> [*]: https://x.y\n"
	if got := prepMarkdown(src); got != masked {
		t.Errorf("prepMarkdown(%q) = %q, want %q", src, got, masked)
	}
	if got, want := maskListNumbers("1. one\n22. two\n3 no\n0.5 no\n4.\n5."), "** one\n*** two\n3 no\n0.5 no\n**\n**"; got != want {
		t.Errorf("maskListNumbers = %q, want %q", got, want)
	}
}

// A directive's options are dropped with it, and the page keeps its lines:
// a block is placed by the line it starts on.
func TestLiteralBlocksKeepLines(t *testing.T) {
	for _, c := range [][2]string{
		{".. code-block:: yaml\n   :caption: a.yml\n   :linenos:\n\n   k: v\n\nText.\n", "::\n\n\n\n   k: v\n\nText.\n"},
		{".. code-block:: python\n   :emphasize-lines: 2\n\n   x = 1\n", "::\n\n\n   x = 1\n"},
		{".. code-block:: html+jinja\n   :linenos:\n\n   {{ x }}\n", "::\n\n\n   {{ x }}\n"},
		{".. code:: c++\n\n   int x;\n", "::\n\n   int x;\n"},
		{".. code:: sh\n\n   ls\n", "::\n\n   ls\n"},
		// A table of contents becomes a comment, and so do its options.
		{".. contents::\n   :local:\n\nText.\n", "..\n   :local:\n\nText.\n"},
		{".. contents:: On this page\n   :depth: 2\n\nText.\n", ".. On this page\n   :depth: 2\n\nText.\n"},
		{".. contents:: :local:\n\nText.\n", ".. :local:\n\nText.\n"},
		{"It has the following contents::\n\n   x\n", "It has the following contents::\n\n   x\n"},
	} {
		if got := literalBlocks(c[0]); got != c[1] {
			t.Errorf("literalBlocks(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

// A TokenIgnores match is code in the form its place reads as code: a
// `<code>` element in a raw HTML block, backticks elsewhere, and as written
// inside an attribute's value.
func TestIgnoreTokensMD(t *testing.T) {
	pat := rx.MustCompile(`(\w+-\w+)`)
	cases := []struct{ desc, in, want string }{
		{
			"a paragraph",
			"Use the fix-it tool.\n",
			"Use the `fix-it` tool.\n",
		},
		{
			"an attribute in a paragraph",
			"See <a href='https://example.com/fix-it'>the fix-it page</a>.\n",
			"See <a href='https://example.com/fix-it'>the `fix-it` page</a>.\n",
		},
		{
			"a raw HTML block",
			"<ul>\n  <li><a href=\"/fix-it\">fix-it</a> and re-do</li>\n</ul>\n\nThen re-do it.\n",
			"<ul>\n  <li><a href=\"/fix-it\"><code>fix-it</code></a> and <code>re-do</code></li>\n</ul>\n\nThen `re-do` it.\n",
		},
		{
			"a comparison is not a tag",
			"If a < b, re-do it.\n",
			"If a < b, `re-do` it.\n",
		},
	}
	for _, c := range cases {
		got, err := ignoreTokensMD(pat, c.in)
		if err != nil || got != c.want {
			t.Errorf("%s:\n got: %q (%v)\nwant: %q", c.desc, got, err, c.want)
		}
	}
}
