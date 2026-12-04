package nlp

import "testing"

// A count is read by its name, a block has only the counts it was given,
// and a block with no layout has none.
func TestLayout(t *testing.T) {
	l := &Layout{}
	l.Put(LayoutLines, 3)
	l.Put(LayoutIndent, 0)

	if n, ok := l.Get("lines"); !ok || n != 3 {
		t.Errorf("lines = %d, %v", n, ok)
	}
	if n, ok := l.Get("indent"); !ok || n != 0 {
		t.Errorf("indent = %d, %v: a count of 0 is still a count", n, ok)
	}
	if _, ok := l.Get("heading_level"); ok {
		t.Error("heading_level was never set")
	}
	if _, ok := l.Get("words"); ok {
		t.Error("words is no layout count")
	}
	if got := l.Map(); len(got) != 2 || got["lines"] != 3 {
		t.Errorf("Map = %v", got)
	}
	for key, name := range layoutNames {
		if layoutKey(name) != key {
			t.Errorf("%q is count %d, read as %d", name, key, layoutKey(name))
		}
	}

	var none *Layout
	if _, ok := none.Get("lines"); ok || none.At(LayoutLines) != 0 || none.Map() != nil {
		t.Error("a block with no layout has a count")
	}
}
