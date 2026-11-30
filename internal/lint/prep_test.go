package lint

import "testing"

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
	if got, want := maskListNumbers("1. one\n22. two\n3 no\n"), "** one\n*** two\n3 no\n"; got != want {
		t.Errorf("maskListNumbers = %q, want %q", got, want)
	}
}
