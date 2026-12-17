package check

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

// A script's error is placed at the line of the script it names.
func TestScriptErrorIsPlaced(t *testing.T) {
	dir := t.TempDir()
	rule := filepath.Join(dir, "R.yml")
	tengo := filepath.Join(dir, "r.tengo")
	src := "extends: script\nsetup: |\n  a := 1\n  b := 2\nscript: |\n  matches := []\n  x := nope\n"
	if err := os.WriteFile(rule, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tengo, []byte("matches := []\n\nx := nope\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setup := "a := 1\nb := 2\n"

	cases := []struct {
		name string
		s    Script
		at   string // Tengo's position
		path string
		line int
	}{
		{"block script", Script{path: rule}, "2:6", rule, 7},
		{"script after a setup", Script{path: rule, Setup: setup}, "5:6", rule, 7},
		{"setup", Script{path: rule, Setup: setup}, "2:1", rule, 4},
		{"script file", Script{path: rule, file: tengo}, "3:6", tengo, 3},
		{"script file after a setup", Script{path: rule, file: tengo, Setup: setup}, "6:6", tengo, 3},
	}
	for _, c := range cases {
		err := c.s.scriptError("Compile Error: unresolved reference 'nope'\n\tat (main):" + c.at)

		var ve *core.Error
		if !errors.As(err, &ve) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if ve.Path != c.path || ve.Line != c.line {
			t.Errorf("%s: placed at %s:%d, want %s:%d", c.name, filepath.Base(ve.Path), ve.Line, filepath.Base(c.path), c.line)
		}
		if ve.Msg != "Compile Error: unresolved reference 'nope'" {
			t.Errorf("%s: message %q", c.name, ve.Msg)
		}
	}
}
