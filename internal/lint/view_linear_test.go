//go:build !vale_noviews

package lint

import (
	"strings"
	"testing"
	"time"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/system"
)

// A data file written on one line is read once for its escapes, not once
// for each value a view selects from it.
func TestOneLineDataUnderAViewIsLinear(t *testing.T) {
	fs := system.NewMemFS()
	fs.AddFile("/styles/config/views/J.yml", []byte("engine: dasel\nscopes:\n  - name: item\n    expr: items.all()\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*.json]\nView = J\nBasedOnStyles = Vale\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	src := `{"items":["` + strings.Repeat(`some words here","`, 150000) + `the last zzzzq"]}`

	// Under a second when it's linear, but a CI runner can take several.
	start := time.Now()
	files, err := l.LintStringAs(src, "t.json")
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("took %v", took)
	}
	if len(files) != 1 || len(files[0].Alerts) != 1 {
		t.Errorf("want the one misspelling, got %d files", len(files))
	}
}
