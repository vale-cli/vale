//go:build !vale_nocode

package typst

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestConvert(t *testing.T) {
	got, err := Convert("= A naïve heading\n\nSome *strong* prose and `raw`.\n\n#let x = [kept] + 1\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<h1>A naïve heading</h1>", "<strong>strong</strong>", "<code>raw</code>", "kept",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "let") {
		t.Errorf("code mode was not dropped:\n%s", got)
	}
}

// A term list is one, and a note is a block after the paragraph it is in.
func TestConvertTermsAndNotes(t *testing.T) {
	for doc, want := range map[string]string{
		"/ Term: Its meaning.\n":                 "<dl>\n<dt>Term</dt>\n<dd>Its meaning.</dd>\n</dl>\n",
		"A claim.#footnote[The source.] More.\n": "<p>A claim. More.</p>\n<div class=\"footnote\"><p>The source.</p></div>\n",
	} {
		got, err := Convert(doc)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", doc, got, want)
		}
	}
}

func TestConvertEmptyAndMalformed(t *testing.T) {
	for _, doc := range []string{"", "#let x = (", "*unclosed", "\xff\xfe"} {
		if _, err := Convert(doc); err != nil {
			t.Errorf("%q: %v", doc, err)
		}
	}
}

// Files are linted concurrently, and an instance is single-threaded.
func TestConvertConcurrently(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			doc := strings.Repeat("= Heading\n\nProse here.\n\n", i+1)
			got, err := Convert(doc)
			if err != nil {
				t.Error(err)
			} else if n := strings.Count(got, "<h1>Heading</h1>"); n != i+1 {
				t.Errorf("want %d headings, got %d", i+1, n)
			}
		}()
	}
	wg.Wait()
}

// ConvertPlaced says where each block at the top level starts.
func TestConvertPlaced(t *testing.T) {
	doc := "= One\n\nA first paragraph\nof two lines.\n\n- an item\n\nA *second* one.\n"
	got, err := ConvertPlaced(doc)
	if err != nil {
		t.Fatal(err)
	}
	for text, tag := range map[string]string{
		"One": "<h1", "A first": "<p", "an item": "<li", "A *second*": "<p",
	} {
		at := strings.Index(doc, text)
		if tag == "<h1" || tag == "<li" {
			at = strings.LastIndex(doc[:at], "\n") + 1 // its marker's place
		}
		want := fmt.Sprintf(`%s data-vale-pos="%d">`, tag, at)
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}

	plain, err := Convert(doc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "data-vale-pos") {
		t.Errorf("Convert places blocks:\n%s", plain)
	}
}
