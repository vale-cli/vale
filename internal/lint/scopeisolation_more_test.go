//go:build !vale_nocode && !vale_noconvert

package lint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/lint/code"
)

// An isolationCase is a file beyond the markup corpus: source code, a file
// read through a View, or a page with front matter.
type isolationCase struct {
	name     string
	file     string
	text     string
	sections string
	files    map[string]string
	// grammars are loaded before the test runs; a case is skipped without them.
	grammars []string
	scopes   []string
	// prose are the scopes that must report something.
	prose []string
}

var codeScopes = []string{
	"text", "comment", "comment.line", "comment.block", "~comment.block",
	"~comment.line", "summary", "raw", "sentence", "paragraph", "heading",
	"~heading", "code", "link",
}

var codeProse = []string{"text", "comment", "summary"}

var isolationCode = []isolationCase{
	{name: "go", file: "t.go", grammars: []string{"go"}, text: `// Package demo shows comment scopes working.
package demo

/*
Block comments describe several lines here.
*/

// Greeting returns friendly words for people.
func Greeting() string {
	return "strings should stay quiet" // trailing words here
}
`},
	{name: "python", file: "t.py", grammars: []string{"python"}, text: `# Module comment explains things clearly.
"""Docstrings describe the module purpose."""


def greet():
    """Return friendly words for people."""
    return "strings stay quiet"  # trailing comment words
`},
	{name: "javascript", file: "t.js", grammars: []string{"javascript"}, text: `// Line comment explains things clearly.
/* Block comment covers several words. */

/**
 * Documentation comment describes this function.
 */
function greet() {
  return "strings stay quiet"; // trailing comment words
}
`},
	{name: "typescript", file: "t.ts", grammars: []string{"typescript"}, text: `// Line comment explains things clearly.
/* Block comment covers several words. */
export const greet = (): string => "strings stay quiet"; // trailing words
`},
	{name: "rust", file: "t.rs", grammars: []string{"rust"}, text: `//! Crate documentation explains things.

/// Return friendly words for people.
fn greet() -> &'static str {
    /* Block comment covers several words. */
    "strings stay quiet" // trailing comment words
}
`},
	{name: "ruby", file: "t.rb", grammars: []string{"ruby"}, text: `# Line comment explains things clearly.
=begin
Block comment covers several words.
=end
def greet
  "strings stay quiet" # trailing comment words
end
`},
}

var viewScopes = []string{
	"title", "body", "note", "~title", "~body", "text", "summary", "raw",
	"sentence", "paragraph", "heading", "~heading", "link", "strong", "code",
}

var viewProse = []string{"title", "body", "note", "~title", "~body", "text", "summary"}

// isolationView reads a title, a Markdown body and a list of notes.
const isolationView = `engine: dasel
scopes:
  - name: title
    expr: title
  - name: body
    expr: body
    type: md
  - name: note
    expr: items.all().note
`

const viewBody = "Read the **guide** before starting.\n\n# Setup steps\n\nRun the [installer](https://example.com) with `--quiet` now.\n"

var isolationViews = []isolationCase{
	{name: "json", file: "t.json", text: `{
  "title": "Install the service quickly",
  "body": ` + jsonString(viewBody) + `,
  "items": [{"note": "Check settings carefully"}, {"note": "Restart afterwards"}]
}
`},
	{name: "yaml", file: "t.yml", text: `title: Install the service quickly
body: |
  Read the **guide** before starting.

  # Setup steps

  Run the [installer](https://example.com) with ` + "`--quiet`" + ` now.
items:
  - note: Check settings carefully
  - note: Restart afterwards
`},
	{
		name: "tsx", file: "t.tsx", grammars: []string{"tsx"},
		files: map[string]string{"/styles/config/views/Copy.yml": "engine: tree-sitter\nscopes:\n  - name: title\n    expr: (jsx_text) @text\n    type: md\n"},
		text: `// Line comment explains things clearly.
export const Page = () => <h1>Install the service quickly</h1>;
export const Body = () => <p>Read the guide before starting.</p>;
`,
		scopes: []string{"title", "~title", "text", "summary", "raw", "sentence", "comment", "~comment", "heading", "~heading"},
		prose:  []string{"title", "text", "summary"},
	},
}

// frontScopes are the front matter's own scopes beside those of the body.
var frontScopes = []string{
	"text.frontmatter.title", "frontmatter", "~frontmatter", "raw & frontmatter",
	"text", "summary", "raw", "~heading", "heading", "paragraph",
}

var frontProse = []string{"text.frontmatter.title", "frontmatter", "~frontmatter", "text", "summary"}

// frontMatters are the forms front matter is written in.
var frontMatters = map[string]string{
	"yaml":     "---\ntitle: Install the service quickly\ndescription: Steps for every platform\n---\n\n",
	"yamltag":  "---yaml\ntitle: Install the service quickly\ndescription: Steps for every platform\n---\n\n",
	"toml":     "+++\ntitle = \"Install the service quickly\"\ndescription = \"Steps for every platform\"\n+++\n\n",
	"tomltag":  "---toml\ntitle = \"Install the service quickly\"\ndescription = \"Steps for every platform\"\n---\n\n",
	"json":     "{\n  \"title\": \"Install the service quickly\",\n  \"description\": \"Steps for every platform\"\n}\n\n",
	"jsontag":  "---json\n{\n  \"title\": \"Install the service quickly\",\n  \"description\": \"Steps for every platform\"\n}\n---\n\n",
	"jsonsemi": ";;;\n{\n  \"title\": \"Install the service quickly\",\n  \"description\": \"Steps for every platform\"\n}\n;;;\n\n",
}

func jsonString(s string) string {
	b, _ := json.Marshal(s) //nolint:errchkjson // a string always marshals
	return string(b)
}

// TestScopeIsolationBeyondMarkup is TestScopeIsolation for source code read
// with its grammar, for files read through a View, and for pages with front
// matter.
func TestScopeIsolationBeyondMarkup(t *testing.T) {
	// Grammars are compiled once per process, through a loader each linter
	// replaces, so they are loaded here, before any test runs beside this one.
	built := map[string]bool{}
	code.Loader = func(name string) ([]byte, error) {
		return os.ReadFile(filepath.Join("..", "..", "grammars", "dist", name+".wasm"))
	}
	for _, c := range slices.Concat(isolationCode, isolationViews) {
		for _, g := range c.grammars {
			_, gerr := code.Grammar(g)
			built[g] = gerr == nil
		}
	}
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "conformance", "corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var list []conformanceCase
	if err = json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}

	var cases []isolationCase
	for _, c := range isolationCode {
		c.name = "code/" + c.name
		c.scopes, c.prose = codeScopes, codeProse
		cases = append(cases, c)
	}
	for _, c := range isolationViews {
		c.name = "view/" + c.name
		if c.files == nil {
			c.files = map[string]string{"/styles/config/views/Copy.yml": isolationView}
		}
		if c.scopes == nil {
			c.scopes, c.prose = viewScopes, viewProse
		}
		c.sections = "[*." + strings.TrimPrefix(filepath.Ext(c.file), ".") + "]\nBasedOnStyles = P\nView = Copy\n"
		cases = append(cases, c)
	}
	for _, format := range []string{"md", "mdx", "myst", "qmd", "Rmd", "adoc", "rst", "org", "typ", "qdoc"} {
		var page strings.Builder
		for _, c := range list {
			if src, ok := c.Sources[format]; ok {
				page.WriteString(strings.TrimRight(src, "\n") + "\n\n" + paritySep[format] + "\n\n")
			}
		}
		kinds := []string{"yaml", "json"}
		if format == "md" {
			kinds = []string{"yaml", "yamltag", "toml", "tomltag", "json", "jsontag", "jsonsemi"}
		}
		for _, k := range kinds {
			cases = append(cases, isolationCase{
				name:   "frontmatter/" + format + "-" + k,
				file:   "t." + format,
				text:   frontMatters[k] + asPage(format, page.String()),
				scopes: frontScopes,
				prose:  frontProse,
			})
		}
	}

	for _, c := range cases {
		files := map[string][]byte{}
		for path, body := range c.files {
			files[path] = []byte(body)
		}
		missing := slices.ContainsFunc(c.grammars, func(g string) bool { return !built[g] })
		sections := c.sections
		if sections == "" {
			sections = "[*]\nBasedOnStyles = P\n"
		}
		t.Run(c.name, func(t *testing.T) {
			if missing {
				t.Skip("grammar not built; run grammars/build.sh")
			}
			t.Parallel()
			for _, kind := range isolationKinds {
				for _, scope := range c.scopes {
					prose := slices.Contains(everyWord, kind) && slices.Contains(c.prose, scope)
					checkIsolation(t, kind, scope, prose, func(with []string) ([]string, error) {
						return probeFiles(files, sections, c.text, c.file, kind, scope, with)
					})
				}
			}
		})
	}
}
