//go:build !vale_nocode

package code

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

func TestAppendLineNormalizesTrailingNewlines(t *testing.T) {
	tests := map[string]string{
		"":           "\n",
		"text":       "text\n",
		"text\n":     "text\n",
		"text\n\n":   "text\n",
		"  text\n\n": "text\n",
	}

	for input, expected := range tests {
		if actual := appendLine(input); actual != expected {
			t.Errorf("appendLine(%q) = %q, want %q", input, actual, expected)
		}
	}
}

var testDir = "../../../testdata/comments"
var binDir = "../../../bin"

func TestComments(t *testing.T) {
	var cleaned []fs.DirEntry

	cases, err := os.ReadDir(testDir + "/in")
	if err != nil {
		t.Error(err)
	}

	for _, f := range cases {
		if f.Name() == ".DS_Store" {
			continue
		}
		cleaned = append(cleaned, f)
	}

	for _, f := range cleaned {
		// Match each input to its output by name: the directory is read in
		// lexical order, so `10.kt` would otherwise pair with `2.json`.
		name := strings.TrimSuffix(f.Name(), filepath.Ext(f.Name()))

		b, err1 := os.ReadFile(fmt.Sprintf("%s/in/%s", testDir, f.Name()))
		if err1 != nil {
			t.Error(err1)
		}

		lang, err2 := GetLanguageFromExt(filepath.Ext(f.Name()))
		if err2 != nil {
			t.Error(err2)
		}

		comments, err3 := GetComments(b, lang)
		if err3 != nil {
			t.Error(err3)
		}

		b2, err4 := os.ReadFile(fmt.Sprintf("%s/out/%s.json", testDir, name))
		if err4 != nil {
			t.Error(err4)
		}

		markup := toJSON(comments)
		if markup != string(b2) {
			bin := filepath.Join(binDir, name+".json")
			_ = os.WriteFile(bin, []byte(markup), 0600) //nolint:gosec // a test file
			t.Errorf("%s", markup)
		}
	}
}

// TestPredicateOnlyCapture covers the underscore convention: a capture that
// exists for a predicate to test is not itself linted.
//
// Without it, testing one node and extracting another is impossible -- the
// only testable node is the one you extract -- which is what the Elixir doc
// attributes need (the attribute name decides, the heredoc is the prose).
func TestPredicateOnlyCapture(t *testing.T) {
	source := []byte("defmodule M do\n  @moduledoc \"Prose.\"\nend\n")

	lang, err := GetLanguageFromExt(".ex")
	if err != nil {
		t.Fatal(err)
	}

	comments, err := GetComments(source, lang)
	if err != nil {
		t.Fatal(err)
	}

	if len(comments) != 1 {
		t.Fatalf("got %d comments, want 1: %v", len(comments), comments)
	} else if comments[0].Text != "Prose." {
		t.Errorf("got %q, want %q", comments[0].Text, "Prose.")
	}
}

// TestDocAttributesWithoutProse covers the attributes that hold no prose:
// `@doc false` hides a function and `@doc since:` is metadata. Neither has a
// string argument, so neither is extracted.
func TestDocAttributesWithoutProse(t *testing.T) {
	source := []byte("defmodule M do\n  @doc false\n  @doc since: \"1.0.0\"\n  def f, do: :ok\nend\n")

	lang, err := GetLanguageFromExt(".ex")
	if err != nil {
		t.Fatal(err)
	}

	comments, err := GetComments(source, lang)
	if err != nil {
		t.Fatal(err)
	}

	if len(comments) != 0 {
		t.Errorf("got %d comments, want 0: %v", len(comments), comments)
	}
}

// TestDelimitersInsideProse covers edge-only stripping: a delimiter
// character inside a comment's prose -- the `//` of a URL, the `#` of a
// Markdown heading -- is content, and taking it out shifted every alert to
// its right by its width.
func TestDelimitersInsideProse(t *testing.T) {
	cases := []struct {
		name string
		ext  string
		src  string
		want string
	}{
		{
			"a URL in a line comment",
			".go",
			"package main\n\n// See https://example.com for details.\nfunc main() {}\n",
			"See https://example.com for details.",
		},
		{
			"a hash in a line comment",
			".py",
			"# Use the #id selector here.\n",
			"Use the #id selector here.",
		},
		{
			"a doubled marker comes off whole",
			".py",
			"## A banner-style comment.\n",
			"A banner-style comment.",
		},
		{
			"a heading in a doc attribute",
			".ex",
			"defmodule M do\n  @moduledoc \"\"\"\n  Does things.\n\n  ## Examples\n\n      M.run()\n  \"\"\"\nend\n",
			"Does things.\n\n## Examples\n\n    M.run()\n\n",
		},
		{
			"a heading in a docstring",
			".py",
			"def f():\n    \"\"\"Does things.\n\n    ## Examples\n\n    f()\n    \"\"\"\n    pass\n",
			"Does things.\n\n## Examples\n\nf()\n\n",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lang, err := GetLanguageFromExt(c.ext)
			if err != nil {
				t.Fatal(err)
			}
			comments, err := GetComments([]byte(c.src), lang)
			if err != nil {
				t.Fatal(err)
			}
			if len(comments) != 1 {
				t.Fatalf("got %d comments, want 1: %v", len(comments), comments)
			}
			got := strings.TrimRight(comments[0].Text, "\n")
			want := strings.TrimRight(c.want, "\n")
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func toJSON(comments []Comment) string {
	j, _ := json.MarshalIndent(comments, "", "    ")
	return string(j)
}

// TestTrailingCommentStartsBlock checks #1255: a comment after code starts a
// block of its own, and a comment-only line under it continues it.
func TestTrailingCommentStartsBlock(t *testing.T) {
	a := Comment{Line: 5, Offset: 22, Trailing: true}
	b := Comment{Line: 6, Offset: 22, Trailing: true}
	c := Comment{Line: 7, Offset: 22}
	if !doneMerging(b, a) {
		t.Error("aligned trailing comments were merged")
	}
	if doneMerging(c, b) {
		t.Error("a comment-only line under a trailing comment was not merged")
	}
}

// TestTrailingComments covers which comments follow code on their line. One
// that does annotates its own line, so a column of them -- the way gofmt
// aligns struct fields -- is read as one comment per line rather than one
// long sentence. A comment-only line under one, at the same column, still
// continues it, and the braces JSX writes a comment in are not code.
func TestTrailingComments(t *testing.T) {
	cases := []struct {
		name string
		ext  string
		src  string
		want []string
	}{
		{
			"aligned trailing comments",
			".go",
			"package p\n\ntype result struct {\n\tcode int   // the exit code\n\terr  error // the reason, when code is 2\n}\n",
			[]string{"the exit code", "the reason, when code is 2"},
		},
		{
			"a trailing comment on a block's opening brace",
			".go",
			"package p\n\nfunc f(x int) {\n\ty := x // the input as the caller passed it\n\t{      // a scope of its own for the shadowed name\n\t\ty := y + 1\n\t\t_ = y\n\t}\n\t_ = y\n}\n",
			[]string{"the input as the caller passed it", "a scope of its own for the shadowed name"},
		},
		{
			"a trailing comment on a block's opening brace in JavaScript",
			".js",
			"function f(x) {\n  const y = x; // the input as the caller passed it\n  {            // a scope of its own for the shadowed name\n    const y = 2;\n  }\n}\n",
			[]string{"the input as the caller passed it", "a scope of its own for the shadowed name"},
		},
		{
			"comments in braces outside JSX",
			".go",
			"package p\n\nvar tests = []struct{ n int }{\n\t{ /* the zero value */ },\n\t{ /* also zero */ },\n}\n",
			[]string{"the zero value ", "also zero "},
		},
		{
			"a doc comment over two lines",
			".go",
			"package p\n\n// Limit is the most words a line holds\n// before it wraps onto the next.\nvar Limit = 8\n",
			[]string{"Limit is the most words a line holds\nbefore it wraps onto the next."},
		},
		{
			"aligned trailing comments in Lua",
			".lua",
			"local code = 0   -- the exit code\nlocal err = nil  -- the reason, when code is 2\n",
			[]string{"the exit code", "the reason, when code is 2"},
		},
		{
			"a Lua comment on its own line after code",
			".lua",
			"local limit = 8\n-- the most words a line holds before\n-- it wraps onto the next\n",
			[]string{"the most words a line holds before\nit wraps onto the next"},
		},
		{
			"aligned trailing comments in Python",
			".py",
			"code = 0    # the exit code\nerr = None  # the reason, when code is 2\n",
			[]string{"the exit code", "the reason, when code is 2"},
		},
		{
			"a trailing comment continued on the next line",
			".py",
			"code = 0    # the exit code, which is\n            # 0, 1 or 2\nerr = None  # the reason, when code is 2\n",
			[]string{"the exit code, which is\n0, 1 or 2", "the reason, when code is 2"},
		},
		{
			"JSX comments on consecutive lines",
			".jsx",
			"const page = (\n  <div>\n    {/* the table lists every check that ran, */}\n    {/* in the order the registry holds them */}\n  </div>\n);\n",
			[]string{"the table lists every check that ran, \nin the order the registry holds them "},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lang, err := GetLanguageFromExt(c.ext)
			if err != nil {
				t.Fatal(err)
			}
			comments, err := GetComments([]byte(c.src), lang)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(comments))
			for i, comment := range comments {
				got[i] = strings.TrimRight(comment.Text, "\n")
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestTrailingCaptures covers a View that captures something other than a
// whole comment: a string, JSX text, or the prose inside a doc comment. None
// of these is a comment -- not even a string that opens with what reads as a
// comment delimiter -- so none trails what comes before it on its line, and
// each is read with the line below it.
func TestTrailingCaptures(t *testing.T) {
	cases := []struct {
		name  string
		ext   string
		query string
		src   string
		tail  string
	}{
		{
			"a string wrapped onto the next line",
			".ts",
			"(string (string_fragment) @text)",
			"const help =\n  \"Run the check, then wait for it \" +\n  \"to finish before you go on.\";\n",
			"to finish before you go on.",
		},
		{
			"a string that opens with a comment delimiter",
			".ts",
			"(string (string_fragment) @text)",
			"const help =\n  \"The assets are served from \" +\n  \"//cdn.example.com by default.\";\n",
			"by default.",
		},
		{
			"an Elixir string that opens with a comment delimiter",
			".ex",
			"(string (quoted_content) @text)",
			"message =\n  \"See the section \" <>\n  \"#configuration below.\"\n",
			"below.",
		},
		{
			"JSX text after a tag",
			".tsx",
			"(jsx_text) @text",
			"const list = (\n  <ul>\n    <li>Run the check, then wait</li>\n    <li>for it to finish.</li>\n  </ul>\n);\n",
			"for it to finish.",
		},
		{
			"a doc comment's prose after its marker",
			".rs",
			"(line_comment (doc_comment) @prose)",
			"/// Reads the record\n/// from the cache.\nfn read() {}\n",
			"from the cache.",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lang, err := GetLanguageFromExt(c.ext)
			if err != nil {
				t.Fatal(err)
			}
			lang.Queries = []core.Scope{{Expr: c.query}}

			comments, err := GetComments([]byte(c.src), lang)
			if err != nil {
				t.Fatal(err)
			}
			if len(comments) != 1 {
				t.Fatalf("got %d comments, want 1: %v", len(comments), comments)
			} else if got := strings.TrimRight(comments[0].Text, "\n"); !strings.HasSuffix(got, c.tail) {
				t.Errorf("got %q, want it to end with %q", got, c.tail)
			}
		})
	}
}

// TestTrailingCommentDocNames covers the name a Go comment is expected to open
// with. A comment after code annotates its own line, so neither it nor a line
// that continues it documents the field below; a package comment after a byte
// order mark still documents its package.
func TestTrailingCommentDocNames(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			"a field comment that opens with the next field's name",
			"package p\n\ntype S struct {\n\tA    int // the first\n\tB    int // Fast is available\n\tFast bool\n}\n",
			[]string{"", ""},
		},
		{
			"a field comment continued on the next line",
			"package p\n\ntype S struct {\n\tA    int // the first\n\tB    int // Fast is\n\t         // available\n\tFast bool\n}\n",
			[]string{"", ""},
		},
		{
			"a package comment after a byte order mark",
			"\xef\xbb\xbf// Package p keeps records.\npackage p\n",
			[]string{"Package p"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lang, err := GetLanguageFromExt(".go")
			if err != nil {
				t.Fatal(err)
			}
			comments, err := GetComments([]byte(c.src), lang)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(comments))
			for i, comment := range comments {
				got[i] = comment.Doc
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestDocstringOnItsFunctionLine covers a docstring written on the line of
// the function it documents. It is a string, not a comment after code, so it
// is still the function's documentation.
func TestDocstringOnItsFunctionLine(t *testing.T) {
	lang, err := GetLanguageFromExt(".py")
	if err != nil {
		t.Fatal(err)
	}
	src := "def ready(): \"\"\"Reports whether the cache is warm.\"\"\"\n"
	comments, err := GetComments([]byte(src), lang)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 {
		t.Fatalf("got %d comments, want 1: %v", len(comments), comments)
	}
	if !comments[0].IsDoc || comments[0].Trailing {
		t.Errorf("got IsDoc %v and Trailing %v, want true and false",
			comments[0].IsDoc, comments[0].Trailing)
	}
}
