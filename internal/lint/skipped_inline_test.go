package lint

import (
	"reflect"
	"testing"
)

// A skipped inline element is skipped whole: a tag inside it does not
// hand the rest of its text to the rules (#1258).
func TestSkippedInlineIsSkippedWhole(t *testing.T) {
	const rule = "extends: existence\nmessage: m\ntokens: [zzzz]\n"
	cases := []struct {
		name, file, src string
		want            []string
	}{
		{"mdx pre, break first", "t.mdx", "<pre>zzzz<br />ID: 4</pre>\n", nil},
		{"mdx pre, break last", "t.mdx", "<pre>ID: 4<br />zzzz</pre>\n", nil},
		{"mdx pre in a list", "t.mdx", "- <pre>a<br />zzzz<br />zzzz</pre>\n", nil},
		{"mdx code", "t.mdx", "Run <code>a<br />zzzz</code> now.\n", nil},
		{"md code, break", "t.md", "Run <code>a<br />zzzz</code> now.\n", nil},
		{"md code, element", "t.md", "Run <code>a <b>zzzz</b> zzzz</code> now.\n", nil},
		{"md code inside code", "t.md", "Run <code>a <code>b</code> zzzz</code> now.\n", nil},
		{"md skipped class", "t.md", "A <span class=\"pre\">a <b>b</b> zzzz</span> here.\n", nil},
		{"text after it", "t.md", "Run <code>a<br />b</code> then zzzz.\n", []string{"1:P.R"}},
		{"text after it, mdx", "t.mdx", "<pre>a<br />b</pre> then zzzz.\n", []string{"1:P.R"}},
		{"next paragraph", "t.md", "Run <code>a<br />b\n\nThen zzzz.\n", []string{"3:P.R"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := alertsFor(t, rule, c.src, c.file); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}
