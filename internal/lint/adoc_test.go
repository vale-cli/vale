//go:build !vale_noconvert

package lint

import (
	"slices"
	"strings"
	"testing"
)

// A cross-reference without authored text renders as an empty link, whether
// or not it resolves; authored text is kept. See #1224 for the host-side
// converter that does the same.
func TestADocXrefKeepsOnlyAuthoredText(t *testing.T) {
	html, err := convertADoc("= T\n\nSee <<zorbblat>> and xref:other.adoc#x[] and xref:x[kept].\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	// The path stays in the href; it's the link text that must be gone.
	for _, generated := range []string{">[zorbblat]</a>", ">other.html</a>"} {
		if strings.Contains(html, generated) {
			t.Errorf("generated text %q survived:\n%s", generated, html)
		}
	}
	if !strings.Contains(html, ">kept</a>") {
		t.Errorf("authored text was dropped:\n%s", html)
	}
}

// Vale's own attributes hold until the configuration's `[asciidoctor]`
// section speaks, read the way the CLI read `-a`: YES sets, NO unsets, and
// the configuration's word is last.
func TestADocOptions(t *testing.T) {
	got := adocOptions(map[string]string{"experimental": "YES", "sectnums": "YES", "icons": "font", "toc": "NO"})
	for k, want := range map[string]string{
		"notitle!":          "",
		"attribute-missing": "drop",
		"experimental":      "",
		"sectnums":          "",
		"icons":             "font",
		"toc!":              "",
	} {
		if v, ok := got[k]; !ok || v != want {
			t.Errorf("attribute %q = %q, %t; want %q", k, v, ok, want)
		}
	}
	if _, ok := got["sectnums!"]; ok {
		t.Error("the configuration's sectnums = YES left Vale's sectnums! in place")
	}

	doc := "= T\n\n== One\n\nText.\n"
	html, err := convertADoc(doc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html, "1. One") {
		t.Errorf("section numbers are off by default:\n%s", html)
	}
	html, err = convertADoc(doc, map[string]string{"sectnums": "YES"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "1. One") {
		t.Errorf("the configuration's sectnums = YES should turn them on:\n%s", html)
	}
}

// A name written twice is two anchors, each where it is written.
func TestPageLinkedRepeatedAnchor(t *testing.T) {
	linked, _ := linkedOf(t, "adoc", "= Title\n\n[[setup]]Text.\n\n[[setup]]More.\n")
	if linked == nil {
		t.Fatal("no links")
	}
	var got []int
	for _, a := range linked.Anchors {
		if a.ID == "setup" {
			got = append(got, a.Line)
		}
	}
	if !slices.Equal(got, []int{2, 4}) {
		t.Errorf("got lines %v, want [2 4]", got)
	}
}

// An anchor inside a paragraph is placed where it is written.
func TestPageLinkedInlineAnchor(t *testing.T) {
	linked, page := linkedOf(t, "adoc", "= Title\n\nText.\n\nA [[one]]More.\n")
	if linked == nil {
		t.Fatal("no links")
	}
	for _, a := range linked.Anchors {
		if a.ID == "one" && page[a.Begin:a.End] != "one" {
			t.Errorf("placed on %q", page[a.Begin:a.End])
		}
	}
}
