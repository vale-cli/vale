package lint

import (
	"fmt"
	"slices"
	"testing"
)

func TestPageLinked(t *testing.T) {
	src := "# Top\n\nSee [a](https://a.com), <https://b.com>, [the guide][g], [x][nope]\nand ![alt](a.png).[^1]\n\n" +
		"```md\n[c][code]\n```\n\n[g]: https://example.com/g\n[h]: <https://h.com> \"T\"\n\n[^1]: Note.\n  More.\n"
	linked, page := linkedOf(t, "md", src)
	if linked == nil {
		t.Fatal("no links")
	}
	var got []string
	for _, l := range linked.Links {
		got = append(got, fmt.Sprintf("%s %q %q %q@%d", l.Kind, l.Target, l.Text, page[l.Begin:l.End], l.Line))
	}
	for _, a := range linked.Anchors {
		got = append(got, fmt.Sprintf("%s %q %q@%d", a.Kind, a.ID, page[a.Begin:a.End], a.Line))
	}
	for _, d := range linked.Definitions {
		got = append(got, fmt.Sprintf("%s %q %q %v %q@%d %q", d.Kind, d.Label, d.Target, d.Used, page[d.Begin:d.End], d.Line, page[d.From:d.To]))
	}
	want := []string{
		`link "https://a.com" "a" "https://a.com"@2`,
		`autolink "https://b.com" "https://b.com" "https://b.com"@2`,
		`reference "https://example.com/g" "g" "g"@2`,
		`reference "" "nope" "nope"@2`,
		`image "a.png" "alt" "a.png"@3`,
		`footnote "" "1" "1"@3`,
		`heading "top" "# Top"@0`,
		`link "g" "https://example.com/g" true "g"@9 "[g]: https://example.com/g"`,
		`link "h" "https://h.com" false "h"@10 "[h]: <https://h.com> \"T\""`,
		`footnote "1" "" true "1"@12 "[^1]: Note.\n  More."`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s", fmt.Sprint(got))
		for _, g := range got {
			t.Log(g)
		}
	}
}

// A page no script reads the links of is not asked for them.
func TestPageLinkedUnasked(t *testing.T) {
	if got := rawBlocksOf(t, "md", "[a](b)\n", "doc(p)"); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
}

// A reST target written further in is a definition all the same.
func TestPageLinkedIndentedTarget(t *testing.T) {
	linked, _ := linkedOf(t, "rst", "Title\n=====\n\nSee inner_ here.\n\n  .. _inner: https://example.com/inner\n")
	if linked == nil || len(linked.Definitions) != 1 || linked.Definitions[0].Label != "inner" || !linked.Definitions[0].Used {
		t.Fatalf("got %+v", linked)
	}
}
