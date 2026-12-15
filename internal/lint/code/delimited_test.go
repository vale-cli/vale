//go:build !vale_nocode

package code

import (
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

// TestDelimitedMatchesGrammar checks #1253: comments found by their
// delimiters, as when a grammar isn't installed, are the grammar's own.
func TestDelimitedMatchesGrammar(t *testing.T) {
	sources := map[string]string{
		".rs": "/// Simply call `lint`.\n/// Then simply **wait**.\npub fn lint() {} // a trailing note\n\n/* A block that\n   spans lines. */\nfn x() { /* inline */ }\n",
		".py": "#!/usr/bin/env python\n# Simply call `lint`.\n# Then wait.\ndef f():\n    return 1  # simply trailing\n",
		".go": "// Package p is a demo.\npackage p\n\ntype r struct {\n\ta int // the first\n\tb int // the second\n}\n",
	}
	for ext, src := range sources {
		lang, err := GetLanguageFromExt(ext)
		if err != nil {
			t.Fatal(err)
		}
		want, err := GetComments([]byte(src), lang)
		if err != nil {
			t.Fatal(err)
		}
		got := DelimitedComments([]byte(src), lang, core.CommentsByNormedExt[ext])
		if len(got) != len(want) {
			t.Errorf("%s: %d comments, want %d:\n%+v", ext, len(got), len(want), got)
			continue
		}
		for i := range want {
			g, w := got[i], want[i]
			if g.Line != w.Line || g.Offset != w.Offset || g.Text != w.Text || g.Scope != w.Scope {
				t.Errorf("%s comment %d: got %d:%d %s %q, want %d:%d %s %q",
					ext, i, g.Line, g.Offset, g.Scope, g.Text, w.Line, w.Offset, w.Scope, w.Text)
			}
		}
	}
}
