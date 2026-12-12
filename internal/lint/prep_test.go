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
	// Only a definition's label is masked, wherever its line is indented.
	src := "See [a]: here.\n\n[a]: https://x.y\n> [b]: https://x.y\n"
	masked := "See [a]: here.\n\n[*]: https://x.y\n> [*]: https://x.y\n"
	if got := prepMarkdown(src); got != masked {
		t.Errorf("prepMarkdown(%q) = %q, want %q", src, got, masked)
	}
	if got, want := maskListNumbers("1. one\n22. two\n3 no\n"), "** one\n*** two\n3 no\n"; got != want {
		t.Errorf("maskListNumbers = %q, want %q", got, want)
	}
}
