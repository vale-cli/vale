package lint

import (
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/system"
)

// A page's words include those in its tables: a page that is all table is
// not an empty one.
func TestMetricCountsTableWords(t *testing.T) {
	fs := system.NewMemFS()
	fs.AddFile("/styles/P/Words.yml", []byte("extends: metric\nmessage: '%s words'\nformula: words\ncondition: '> 5'\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = P\n")
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	page := "| Term | Meaning |\n|---|---|\n| One | The first of them all |\n| Two | The one after that |\n"
	files, err := l.LintStringAs(page, "t.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(files[0].Alerts) != 1 || files[0].Alerts[0].Message != "13.00 words" {
		t.Errorf("alerts = %+v, want one of 13 words", files[0].Alerts)
	}
}
