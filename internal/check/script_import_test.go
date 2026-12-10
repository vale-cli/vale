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
