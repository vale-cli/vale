//go:build !vale_noviews

package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// v2Dir is read before another test changes the working directory.
var v2Dir, _ = filepath.Abs(filepath.Join("..", "..", "testdata", "views-v2"))

// A selector written for dasel v2 selects what v2.8.1 did; see
// testdata/views-v2.
func TestV2SelectorsSelectWhatTheyDid(t *testing.T) {
	dir := v2Dir
	golden, err := os.ReadFile(filepath.Join(dir, "golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Doc, Expr string
		Want      []string
	}
	if err = json.Unmarshal(golden, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 800 {
		t.Fatalf("%d cases", len(cases))
	}

	docs := map[string]DaselValue{}
	for _, c := range cases {
		value, ok := docs[c.Doc]
		if !ok {
			content, rerr := os.ReadFile(filepath.Join(dir, c.Doc))
			if rerr != nil {
				t.Fatal(rerr)
			}
			if value, _, err = fileToValue(&File{Content: string(content), RealExt: ".yml"}); err != nil {
				t.Fatal(err)
			}
			docs[c.Doc] = value
		}

		items, serr := selectValuesV2(value, c.Expr)
		if (serr != nil) != (c.Want == nil) {
			t.Errorf("%s, %q: error %v, want values %v", c.Doc, c.Expr, serr, c.Want)
			continue
		}
		got := make([]string, 0, len(items))
		for _, item := range items {
			b, merr := json.Marshal(item)
			if merr != nil {
				t.Fatal(merr)
			}
			got = append(got, string(b))
		}
		// Each side as Go writes it, so only the values are compared.
		want := make([]string, 0, len(c.Want))
		for _, w := range c.Want {
			var v any
			if err = json.Unmarshal([]byte(w), &v); err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(v)
			want = append(want, string(b))
		}
		slices.Sort(got)
		slices.Sort(want)
		if serr == nil && !slices.Equal(got, want) {
			t.Errorf("%s, %q: got %v, want %v", c.Doc, c.Expr, got, want)
		}
	}
}
