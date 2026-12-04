package rstgo

import (
	"strings"
	"testing"
)

// TestSourceLines holds the line each element is given to the line its
// text is written on: a title's is its text's, not its underline's.
func TestSourceLines(t *testing.T) {
	src := "Title\n=====\n\nFirst para\nsecond line.\n\n- item one\n- item two\n\n  para in item\n\n.. note::\n\n   Note body.\n\nSub\n---\n\nLast.\n"
	out, err := Convert([]byte(src), Options{SourceLines: true, ReportLevel: 5, HaltLevel: 5})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`data-vale-line="1">Title<`,
		`<p data-vale-line="4">First para`,
		`data-vale-line="7">item one`,
		`<p data-vale-line="10">para in item`,
		`data-vale-line="14">Note body.`,
		`data-vale-line="16">Sub<`,
		`<p data-vale-line="19">Last.`,
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %s in\n%s", want, out[strings.Index(string(out), "<body>"):])
		}
	}
	if plain, _ := Convert([]byte(src), Options{ReportLevel: 5, HaltLevel: 5}); strings.Contains(string(plain), "data-vale-line") {
		t.Error("lines given without being asked for")
	}
}
