package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
	"github.com/vale-cli/vale/v3/internal/system"
)

// styleTree writes files under a styles path and returns a config for it.
func styleTree(t *testing.T, files map[string]string) (*core.Config, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "styles")
	for name, text := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &core.Config{FS: system.Default, Paths: []string{root}}, root
}

func importing(cfg *core.Config, rule, script string) (Script, error) {
	return NewScript(cfg, baseCheck{"extends": "script", "message": "m", "script": script}, rule)
}

// A rule imports its style's own functions by their place under the
// styles path.
func TestScriptImportsItsStylesModule(t *testing.T) {
	cfg, root := styleTree(t, map[string]string{
		"House/lib/words.tengo": `
text := import("text")
export {
  long: func(s, n) {
    out := []
    for m in text.re_find("[a-z]+", s, -1) {
      if len(m[0].text) > n { out = append(out, {begin: m[0].begin, end: m[0].end}) }
    }
    return out
  }
}
`,
	})
	s, err := importing(cfg, filepath.Join(root, "House", "Long.yml"), `
words := import("House/lib/words")
matches := words.long(scope, 5)
`)
	if err != nil {
		t.Fatal(err)
	}
	alerts, err := s.Run(nlp.Block{Text: "a lengthy word"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || alerts[0].Match != "lengthy" {
		t.Errorf("alerts = %+v", alerts)
	}
}

// What a rule may not import, and what the error says of it.
func TestScriptImportRefusals(t *testing.T) {
	cfg, root := styleTree(t, map[string]string{
		"House/lib/reads.tengo": "export { n: len(scope) }\n",
		"Other/lib/x.tengo":     "export { n: 1 }\n",
		"outside.tengo":         "export { n: 1 }\n",
	})
	secret := filepath.Join(filepath.Dir(root), "secret.tengo")
	if err := os.WriteFile(secret, []byte("export { n: 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink(secret, filepath.Join(root, "House", "lib", "link.tengo")) == nil
	rule := filepath.Join(root, "House", "R.yml")

	for name, want := range map[string]string{
		"Other/lib/x":            "imports from 'House' only",
		"../secret":              "its place under the styles path",
		"House/../../secret":     "its place under the styles path",
		"House/lib/missing":      "no 'House/lib/missing.tengo'",
		"House/lib/reads":        "unresolved reference 'scope'",
		"House/lib/link":         "links out of the styles path",
		filepath.ToSlash(secret): "its place under the styles path",
	} {
		if name == "House/lib/link" && !linked {
			continue
		}
		_, err := importing(cfg, rule, `m := import("`+name+`")`+"\nmatches := []\n")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("import %q: got %v, want an error with %q", name, err, want)
		}
	}
}

// matched is what a script's rule matched in each text, in order.
func matched(t *testing.T, s Script, texts ...string) []string {
	t.Helper()
	var out []string
	for _, text := range texts {
		alerts, err := s.Run(nlp.Block{Text: text}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range alerts {
			out = append(out, a.Match)
		}
	}
	return out
}

// A module of data is read once for the style, and no rule can change it.
func TestScriptSharesAModuleOfData(t *testing.T) {
	cfg, root := styleTree(t, map[string]string{
		"House/lib/list.tengo": `
words := {a: ["cat", "dog"], n: -1}
export {words: words, more: [words, "x"]}
`,
	})
	file := filepath.Join(root, "House", "lib", "list.tengo")
	modules := newStyleModules(cfg, filepath.Join(root, "House", "R.yml"))
	first, second := modules.module("House/lib/list", file), modules.module("House/lib/list", file)
	if first != second || first.data == nil {
		t.Fatalf("the module is not shared as data: %+v", first)
	}

	s, err := importing(cfg, filepath.Join(root, "House", "R.yml"), `
text := import("text")
list := import("House/lib/list")
matches := []
for w in list.words.a {
  i := text.index(scope, w)
  if i >= 0 { matches = append(matches, {begin: i, end: i + len(w)}) }
}
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := matched(t, s, "a dog", "a cat"); strings.Join(got, ",") != "dog,cat" {
		t.Errorf("matched %v", got)
	}

	s, err = importing(cfg, filepath.Join(root, "House", "W.yml"), `
list := import("House/lib/list")
list.words.a[0] = "bird"
matches := []
`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Run(nlp.Block{Text: "a"}, nil, nil); err == nil {
		t.Error("a rule wrote to a module of data")
	}
}

// A module that computes is not one of data.
func TestModuleDataIsLiteralsOnly(t *testing.T) {
	for src, want := range map[string]bool{
		`export {a: 1, b: [1, "x", {c: true}]}`:      true,
		"a := [1, 2]\nexport {a: a}":                 true,
		`export {a: len("x")}`:                       false,
		`export {a: func() { return 1 }}`:            false,
		`text := import("text")` + "\nexport {a: 1}": false,
		`a := 1`:        false,
		`export [1, 2]`: false,
	} {
		if _, got := moduleData([]byte(src)); got != want {
			t.Errorf("moduleData(%q) = %v, want %v", src, got, want)
		}
	}
}

// A module of functions is set up once and kept from block to block, and
// two rules compiled onto it each run as their own.
func TestScriptSetsItsModuleUpOnce(t *testing.T) {
	cfg, root := styleTree(t, map[string]string{
		"House/lib/count.tengo": `
text := import("text")
n := 0
export {
  next: func() { n += 1; return n },
  find: func(s, w) {
    i := text.index(s, w)
    return i < 0 ? [] : [{begin: i, end: i + len(w)}]
  }
}
`,
	})
	s, err := importing(cfg, filepath.Join(root, "House", "N.yml"), `
count := import("House/lib/count")
matches := count.next() == 2 ? count.find(scope, "two") : []
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := matched(t, s, "one two", "one two", "one two"); strings.Join(got, ",") != "two" {
		t.Errorf("matched %v: the module was not set up once", got)
	}

	other, err := importing(cfg, filepath.Join(root, "House", "O.yml"), `
count := import("House/lib/count")
word := "one"
matches := count.find(scope, word)
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := matched(t, other, "one two"); strings.Join(got, ",") != "one" {
		t.Errorf("matched %v", got)
	}
}

// An error in a shared module still says where in the module it is.
func TestScriptErrorInASharedModuleIsPlaced(t *testing.T) {
	cfg, root := styleTree(t, map[string]string{
		"House/lib/bad.tengo": "export {\n  fail: func(s) {\n    return s.missing.field()\n  }\n}\n",
	})
	s, err := importing(cfg, filepath.Join(root, "House", "B.yml"), `
bad := import("House/lib/bad")
matches := bad.fail(scope)
`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Run(nlp.Block{Text: "a"}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "House/lib/bad:3") {
		t.Errorf("got %v, want an error at House/lib/bad:3", err)
	}
}

// A module that does not compile says so, where it is imported.
func TestScriptImportOfABrokenModule(t *testing.T) {
	cfg, root := styleTree(t, map[string]string{
		"House/lib/broken.tengo": "export { a: nothing }\n",
	})
	_, err := importing(cfg, filepath.Join(root, "House", "B.yml"), `
broken := import("House/lib/broken")
matches := []
`)
	if err == nil || !strings.Contains(err.Error(), "unresolved reference 'nothing'") {
		t.Errorf("got %v", err)
	}
}

// The text functions that take a pattern give what Tengo's own give.
func TestScriptPatternFunctionsAreTengos(t *testing.T) {
	cfg, root := styleTree(t, nil)
	s, err := importing(cfg, filepath.Join(root, "House", "P.yml"), `
text := import("text")
matches := []
found := text.re_find("[a-z]+", scope, 2)
parts := text.re_split("-", text.re_replace("o", scope, "0"))
if text.re_match("^one", scope) && len(found) == 2 && parts[1] == "tw0" {
  matches = [{begin: found[1][0].begin, end: found[1][0].end}]
}
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := matched(t, s, "one-two-three", "one-two-three"); strings.Join(got, ",") != "two,two" {
		t.Errorf("matched %v", got)
	}
}

// A script with a variable of its own by an offered name keeps it.
func TestScriptKeepsANameItDeclares(t *testing.T) {
	cfg, root := styleTree(t, nil)
	s, err := importing(cfg, filepath.Join(root, "House", "K.yml"), `
lines := [{begin: 0, end: 1}]
matches := len(scope) > 0 ? lines : []
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := matched(t, s, "abc"); strings.Join(got, ",") != "a" {
		t.Errorf("matched %v", got)
	}
}

// A module under `config/scripts` belongs to no style: any rule imports it,
// and so does a style's own module.
func TestScriptImportsASharedModule(t *testing.T) {
	cfg, root := styleTree(t, map[string]string{
		"config/scripts/words.tengo": `
text := import("text")
export {
  long: func(s, n) {
    out := []
    for m in text.re_find("[a-z]+", s, -1) {
      if len(m[0].text) > n { out = append(out, {begin: m[0].begin, end: m[0].end}) }
    }
    return out
  }
}
`,
		"config/scripts/lists/short.tengo": "export { n: 5 }\n",
		"Other/lib/find.tengo": `
words := import("config/scripts/words")
export { long: func(s) { return words.long(s, 5) } }
`,
	})
	for style, script := range map[string]string{
		"House": `
words := import("config/scripts/words")
short := import("config/scripts/lists/short")
matches := words.long(scope, short.n)
`,
		"Other": `
find := import("Other/lib/find")
matches := find.long(scope)
`,
	} {
		s, err := importing(cfg, filepath.Join(root, style, "Long.yml"), script)
		if err != nil {
			t.Fatalf("%s: %v", style, err)
		}
		alerts, err := s.Run(nlp.Block{Text: "a lengthy word"}, nil, nil)
		if err != nil {
			t.Fatalf("%s: %v", style, err)
		}
		if len(alerts) != 1 || alerts[0].Match != "lengthy" {
			t.Errorf("%s: alerts = %+v", style, alerts)
		}
	}

	for name, want := range map[string]string{
		"config/scripts/missing":   "no 'missing.tengo' in",
		"config/scripts/../../etc": "named by its place",
		"config/vocabularies/x":    "imports from 'House' only",
	} {
		_, err := importing(cfg, filepath.Join(root, "House", "Bad.yml"), `x := import("`+name+`")`+"\nmatches := []\n")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("import %q: %v, want %q", name, err, want)
		}
	}
}
