package adocgo

import (
	"strings"
	"testing"
)

// TestSourceLines holds the line each block is given to the line it starts
// on, inside a delimited block as outside one.
func TestSourceLines(t *testing.T) {
	src := "= Title\n\nPreamble para.\n\n== Section one\n\nFirst para\nsecond line.\n\n* item one\n* item two\n\n[NOTE]\n====\nInside note.\n\nSecond in note.\n====\n\n|===\n| a | b\n|===\n\nLast.\n"
	out, err := Convert([]byte(src), Options{SourceLines: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<div data-vale-line="3" class="paragraph">`,
		`<div data-vale-line="5" class="sect1">`,
		`<div data-vale-line="7" class="paragraph">`,
		`<div data-vale-line="10" class="ulist">`,
		`<div data-vale-line="15" class="paragraph">`,
		`<div data-vale-line="17" class="paragraph">`,
		`<table data-vale-line="20"`,
		`<div data-vale-line="24" class="paragraph">`,
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %s in\n%s", want, out)
		}
	}
	if plain, _ := Convert([]byte(src), Options{}); strings.Contains(string(plain), "data-vale-line") {
		t.Error("lines given without being asked for")
	}
}

// A block says the line of the title written above it, an admonition's
// content says its block's line after the label the page does not hold,
// and a paragraph a conditional directive opens or closes keeps its line.
func TestSourceLinesOfWhatIsWrittenAround(t *testing.T) {
	for src, want := range map[string][]string{
		"Before.\n\n.A title\nimage::x.png[alt]\n": {
			`<div data-vale-line="3" class="imageblock">`,
		},
		"Before.\n\nNOTE: Said aside.\n": {
			`<div data-vale-line="3" class="admonitionblock note">`,
			`<td data-vale-line="3" class="content">`,
		},
		"A.\n\nifndef::x[]\nB.\nendif::x[]\n\nC.\n": {
			`<div data-vale-line="4" class="paragraph">`,
			`<div data-vale-line="7" class="paragraph">`,
		},
		"A.\n\n[#b]\n== B\n\nC.\n": {
			`<div data-vale-line="4" class="sect1">`,
			`<div data-vale-line="6" class="paragraph">`,
		},
	} {
		out, err := Convert([]byte(src), Options{SourceLines: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range want {
			if !strings.Contains(string(out), line) {
				t.Errorf("%q: no %s in\n%s", src, line, out)
			}
		}
	}
}
