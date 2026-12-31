package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

func TestSafeFix(t *testing.T) {
	for _, c := range []struct {
		match, text string
		want        bool
	}{
		// The words stay as they are.
		{"javascript", "JavaScript", true},
		{"locally-defined", "locally defined", true},
		{"popups", "pop-ups", true},
		{"Wow!", "Wow.", true},
		{"getName", "`getName`", true},
		{"10MB", "10 MB", true},
		{"end .", "end.", true},
		{"“so”", "\"so\"", true},

		// A "not" is contracted or written out.
		{"does not", "doesn't", true},
		{"can’t", "cannot", true},
		{"won't", "will not", true},

		// They change, or might.
		{"it is", "it's", false},
		{"rarely", "", false},
		{"utilize", "use", false},
		{"colour", "color", false},
		{"setup", "set up", false},
		{"its", "it's", false},
		{"R&D", "RD", false},
		{"-1", "1", false},
		{"-1", "–1", false},
		{"1.5", "15", false},
		{"1,000", "1.000", false},
	} {
		if got := safeFix(c.match, c.text); got != c.want {
			t.Errorf("%q -> %q: safe = %v, want %v", c.match, c.text, got, c.want)
		}
	}
}

// TestApplySafe makes the fixes that need no decision, and the rest only
// when asked to. Without `--apply`, it writes nothing.
func TestApplySafe(t *testing.T) {
	root := t.TempDir()
	swap := func(from, to string) string {
		return "extends: substitution\nmessage: \"Use '%s'.\"\nlevel: warning\nignorecase: false\n" +
			"action:\n  name: replace\nswap:\n  " + from + ": " + to + "\n"
	}
	for name, body := range map[string]string{
		".vale.ini":         "StylesPath = styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = T\n",
		"styles/T/Case.yml": swap("github", "GitHub"),
		"styles/T/Word.yml": swap("utilize", "use"),
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	const text = "We utilize github.\n"
	for _, c := range []struct {
		name       string
		apply, all bool
		want       string
	}{
		{"preview", false, false, text},
		{"preview of all", false, true, text},
		{"apply", true, false, "We utilize GitHub.\n"},
		{"apply all", true, true, "We use GitHub.\n"},
	} {
		doc := filepath.Join(root, "doc.md")
		if err := os.WriteFile(doc, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		flags := &core.CLIFlags{Path: filepath.Join(root, ".vale.ini"), InExt: ".txt", Glob: "*", Apply: c.apply, All: c.all}
		if err := fix([]string{doc}, flags); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestIsAlert(t *testing.T) {
	for s, want := range map[string]bool{
		`{"Check": "T.A", "Match": "x"}`:   true,
		`{"Action": {"Name": "remove"}}`:   true,
		`{"name": "a package", "deps": 1}`: false,
		"docs/index.md":                    false,
		"":                                 false,
	} {
		if got := isAlert(s); got != want {
			t.Errorf("isAlert(%s) = %v", strings.TrimSpace(s), got)
		}
	}
}
