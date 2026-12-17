//go:build !vale_nocode && !vale_noconvert

package lint

import (
	"strings"
	"testing"
)

// A line longer than a scanner's 64 KB is read like any other.
func TestLongLinesAreRead(t *testing.T) {
	const rule = "extends: existence\nmessage: m\ntokens: [zzzz]\n"
	long := strings.Repeat("word ", 20000)
	for file, src := range map[string]string{
		"t.org": long + "zzzz\n",
		"t.py":  "x = \"" + long + "\"\n# zzzz\n",
	} {
		if got := alertsFor(t, rule, src, file); len(got) != 1 {
			t.Errorf("%s: %v, want one alert", file, got)
		}
	}
}
