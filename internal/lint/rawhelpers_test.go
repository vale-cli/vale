package lint

import (
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
	"github.com/vale-cli/vale/v3/internal/system"
)

// Helpers shared by tests that build under every tag set.

// asPage is src as a file of format holds it: a QDoc file's document is
// what its `/*! ... */` comments hold.
func asPage(format, src string) string {
	if format == "qdoc" {
		return "/*!\n" + src + "*/\n"
	}
	return src
}

// rawBlocksOf returns what a rule scoped `raw & <terms>` is handed for src.
func rawBlocksOf(t *testing.T, format, src, terms string) []string {
	t.Helper()
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/Block.yml", []byte("extends: existence\nmessage: m\nnonword: true\nscope: 'raw & "+terms+"'\ntokens: ['zzzz']\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := check.NewScope([]string{"raw & " + terms})
	var got []string
	l.BlockHook = func(b nlp.Block) {
		if want.Matches(b) {
			got = append(got, b.Text)
		}
	}
	if _, err = l.LintStringAs(asPage(format, src), "t."+format); err != nil {
		return nil
	}
	return got
}

// linkedOf is what a script on the page is given as `links`, `anchors` and
// `definitions` for src.
func linkedOf(t *testing.T, format, src string) (*nlp.Linked, string) {
	t.Helper()
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/Links.yml", []byte("extends: script\nmessage: m\nscope: raw\nscript: |\n  n := len(links) + len(anchors) + len(definitions)\n  matches := []\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	page := asPage(format, src)
	var got *nlp.Linked
	l.BlockHook = func(b nlp.Block) {
		if strings.HasPrefix(b.Scope, "raw.") && b.Links != nil {
			got = b.Links
		}
	}
	if _, err = l.LintStringAs(page, "t."+format); err != nil {
		return nil, page
	}
	return got, page
}
