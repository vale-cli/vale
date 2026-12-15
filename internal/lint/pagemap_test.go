package lint

import (
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// TestPageDataTake moves a value's page data to the file: here the value
// sits two lines down and four columns in, as an indented block does.
func TestPageDataTake(t *testing.T) {
	text := "## Setup\n\nSee [a](#b).\n"
	file := "x: 1\nbody:\n    ## Setup\n\n    See [a](#b).\n"
	shift := func(a []core.Alert) []core.Alert {
		for i := range a {
			a[i].Line += 2
			a[i].Span = []int{a[i].Span[0] + 4, a[i].Span[1] + 4}
		}
		return a
	}
	lay := &nlp.Layout{}
	lay.Put(nlp.LayoutLine, 1)
	f := &core.File{
		Placed: []nlp.Placed{{Kind: "h2", Begin: 0, End: 8, Counts: lay}},
		Linked: &nlp.Linked{Links: []nlp.PageLink{{Kind: "link", Target: "#b", Begin: 18, End: 20, Line: 2}}},
	}
	var d pageData
	d.take(f, text, file, shift)
	d.apply(f)

	if p := f.Placed[0]; file[p.Begin:p.End] != "## Setup" || p.Counts.At(nlp.LayoutLine) != 3 {
		t.Errorf("block: %q on line %d", file[p.Begin:p.End], p.Counts.At(nlp.LayoutLine))
	}
	if l := f.Linked.Links[0]; file[l.Begin:l.End] != "#b" || l.Line != 4 {
		t.Errorf("link: %q on line %d", file[l.Begin:l.End], l.Line)
	}
	if lay.At(nlp.LayoutLine) != 1 {
		t.Error("the value's own layout was changed")
	}
}
