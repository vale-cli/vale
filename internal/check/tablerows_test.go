package check

import (
	"reflect"
	"testing"
)

func TestTableRows(t *testing.T) {
	cases := []struct {
		name, ext, text string
		cells           []int
	}{
		{"adoc cols", "adoc", "[cols=\"3*\"]\n|===\n|A |B |C\n|1 |2\n|===", []int{3, 2}},
		{"adoc cols list", "adoc", "[cols=\"1,2\"]\n|===\n|A\n|B\n\n|1\n|2\n|===", []int{2, 2}},
		{"adoc span", "adoc", "|===\n|A |B |C\n2+|1 |2\n|3\n|===", []int{3, 3, 1}},
		{"adoc duplicated", "adoc", "|===\n|A |B\n2*|x\n|===", []int{2, 2}},
		{"rst grid", "rst", "+---+---+\n| A | B |\n+===+===+\n| 1 | 2 |\n|   |   |\n+---+---+", []int{2, 2}},
		{"rst simple", "rst", "=== ===\nA   B\n=== ===\n1   2\n    more\n3\n=== ===", []int{2, 2, 1}},
		{"org rule", "org", "| A | B |\n|---+---|\n| 1 |", []int{2, 1}},
		{"html colspan", "html", "<table><tr><th>A</th><th>B</th></tr><tr><td colspan=\"2\">1</td></tr></table>", []int{2, 2}},
		{"tex rules", "tex", "\\begin{tabular}{ll}\n\\hline\nA & B \\\\\n\\hline\n\\multicolumn{2}{c}{1} \\\\\n3 \\& 4 \\\\\n\\end{tabular}", []int{2, 2, 1}},
		{"typ column list", "typ", "#table(\n  columns: (auto, 1fr),\n  [A], [B],\n  [1],\n)", []int{2, 1}},
		{"qdoc", "qdoc", "\\table\n\\header\n\\li A\n\\li B\n\\row\n\\li 1\n\\endtable", []int{2, 1}},
	}
	for _, c := range cases {
		var got []int
		for _, r := range tableRows("rawblock."+c.ext, c.text) {
			got = append(got, r.cells)
		}
		if !reflect.DeepEqual(got, c.cells) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.cells)
		}
	}
	if rows := tableRows("rawblock.md", "| A |"); rows != nil {
		t.Errorf("markdown: got %v, want lines", rows)
	}
}
