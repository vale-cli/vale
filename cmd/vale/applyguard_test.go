package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

// TestApplyGuards pins where a fix is not made: where it would break the
// data or the tag it is in, reword a quotation, or move a linked heading.
func TestApplyGuards(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		".vale.ini": "StylesPath = styles\nMinAlertLevel = suggestion\n\n" +
			"[*.{md,adoc,html}]\nBasedOnStyles = T\n\n[*.{yml,json,toml}]\nBasedOnStyles = T\nView = V\n",
		"styles/config/views/V.yml": "engine: dasel\nscopes:\n  - name: s\n    expr: summary\n",
		"styles/T/Short.yml": "extends: substitution\nmessage: \"Use '%s'.\"\nlevel: warning\nignorecase: true\n" +
			"matchcase: true\naction:\n  name: replace\nswap:\n  it is: it's\n  utilize: use\n",
	}
	cases := []struct{ name, in, want string }{
		{"front.md", "---\ntitle: 'What it is'\nsub: \"What it is\"\nplain: what it is\n---\n\nIt is.\n",
			"---\ntitle: 'What it is'\nsub: \"What it's\"\nplain: what it's\n---\n\nIt's.\n"},
		{"literal.md", "+++\ntitle = 'What it is'\n+++\n\nIt is.\n", "+++\ntitle = 'What it is'\n+++\n\nIt's.\n"},
		{"basic.md", "+++\ntitle = \"What it is\"\n+++\n\nIt is.\n", "+++\ntitle = \"What it's\"\n+++\n\nIt's.\n"},
		{"single.yml", "summary: 'what it is'\n", "summary: 'what it is'\n"},
		{"plain.yml", "summary: what it is\n", "summary: what it's\n"},
		{"a.json", "{\"summary\": \"what it is\"}\n", "{\"summary\": \"what it's\"}\n"},
		{"literal.toml", "summary = 'what it is'\n", "summary = 'what it is'\n"},
		{"attr.html", "<p>It is</p><img src='a' alt='it is'><img src=\"a\" alt=\"it is\">\n",
			"<p>It's</p><img src='a' alt='it is'><img src=\"a\" alt=\"it's\">\n"},
		{"quote.md", "She said \"it is here\" and it is.\n\nHe said “it is here” and it is.\n",
			"She said \"it is here\" and it's.\n\nHe said “it is here” and it's.\n"},
		{"block.md", "> It is here.\n\n> [!NOTE]\n> It is here.\n", "> It is here.\n\n> [!NOTE]\n> It's here.\n"},
		{"code.md", "The `\"` mark: it is here, and so is `\"`.\n", "The `\"` mark: it's here, and so is `\"`.\n"},
		{"heading.md", "## How it is used\n\n## How it is kept {#kept}\n\nHow it is under\n---------------\n",
			"## How it is used\n\n## How it's kept {#kept}\n\nHow it is under\n---------------\n"},
		{"heading.adoc", "= Title\n\n== How it is used\n\nIt is.\n", "= Title\n\n== How it is used\n\nIt's.\n"},
		{"crlf.md", "It is.\r\nWe utilize it.\r\n", "It's.\r\nWe use it.\r\n"},
	}
	for _, c := range cases {
		files[c.name] = c.in
	}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	flags := &core.CLIFlags{Path: filepath.Join(root, ".vale.ini"), InExt: ".txt", Glob: "*", Apply: true, All: true}
	for _, c := range cases {
		path := filepath.Join(root, c.name)
		if err := applyFixes([]string{path}, flags); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("%s:\ngot  %q\nwant %q", c.name, got, c.want)
		}
	}
}

// TestGuardData pins that one edit that breaks a file doesn't cost the rest.
func TestGuardData(t *testing.T) {
	raw := []byte("a: 'it is'\nb: it is\n")
	edit := func(at int) fixEdit { return fixEdit{begin: at, end: at + 5, text: "it's"} }
	kept, broke := guardData(raw, []fixEdit{edit(4), edit(14)}, ".yml", 0)
	if len(kept) != 1 || kept[0].begin != 14 || len(broke) != 1 {
		t.Fatalf("kept %v, broke %v", kept, broke)
	}

	// A value that becomes another kind of value reads differently too.
	raw = []byte("a: affirmative\n")
	if kept, _ = guardData(raw, []fixEdit{{begin: 3, end: 14, text: "true"}}, ".yml", 0); len(kept) != 0 {
		t.Error("a string was made a boolean")
	}

	raw = []byte("k: v\na: [")
	if kept, _ = guardData(raw, []fixEdit{{begin: 3, end: 4, text: "w"}}, ".yml", 0); len(kept) != 0 {
		t.Error("a file that doesn't parse can't be checked")
	}
}
