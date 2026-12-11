package lint

import "testing"

func TestWhollyIn(t *testing.T) {
	src := "ab cd\n\nef gh"
	for name, c := range map[string]struct {
		begin, end int
		ranges     [][2]int
		want       bool
	}{
		"all of it, with the space between": {0, 5, [][2]int{{0, 2}, {3, 5}}, true},
		"text left over":                    {0, 5, [][2]int{{0, 2}}, false},
		"text before the first":             {0, 5, [][2]int{{3, 5}}, false},
		"none in it":                        {7, 12, [][2]int{{0, 5}}, false},
		"one that runs past it":             {7, 9, [][2]int{{7, 12}}, true},
	} {
		if got := whollyIn(src, c.begin, c.end, c.ranges); got != c.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}
