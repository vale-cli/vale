package lint

import (
	"strings"
	"testing"
	"time"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/system"
)

// A file's time grows with its length and not with how deep its markup
// nests: each of these took many seconds when every level was read again
// for each one inside it.
func TestDeepNestingIsLinear(t *testing.T) {
	const rule = "extends: existence\nmessage: m\ntokens: [zzzz]\n"
	cases := []struct{ name, file, src string }{
		{"html div", "t.html", strings.Repeat("<div>", 40000)},
		{"markdown div", "t.md", strings.Repeat("<div>", 40000)},
		{"markdown quote", "t.md", strings.Repeat(">", 40000) + " a\n"},
		{"mdx element", "t.mdx", strings.Repeat("<A>", 20000)},
		{"tex group", "t.tex", strings.Repeat(`\textbf{`, 40000)},
		{"tex closed group", "t.tex", strings.Repeat(`\textbf{`, 40000) + "x" + strings.Repeat("}", 40000)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			alertsFor(t, rule, c.src, c.file)
			if took := time.Since(start); took > 4*time.Second {
				t.Errorf("took %v", took)
			}
		})
	}
}

// The brace table gives what reading to the brace gave.
func TestTeXBracesMatchTheScan(t *testing.T) {
	for _, src := range []string{
		`\textbf{a {b} c} d`, `\textbf{a \} b} c`, `\textbf{open`, `} \emph{x}`, `\{ \textbf{y}`,
	} {
		table, scan := &texConv{src: src}, &texConv{src: src, pairs: make([]int32, len(src)+1)}
		for at := range src {
			if got, want := table.match(at, len(src), '{', '}'), scan.match(at, len(src), '{', '}'); got != want {
				t.Errorf("%q at %d: %d, want %d", src, at, got, want)
			}
		}
	}
}

// A line longer than a scanner's 64 KB is read like any other.
func TestLongLinesAreRead(t *testing.T) {
	const rule = "extends: existence\nmessage: m\ntokens: [zzzz]\n"
	long := strings.Repeat("word ", 20000)
	for file, src := range map[string]string{
		"t.org": long + "zzzz\n",
		"t.py":  "x = \"" + long + "\"\n# zzzz\n",
	} {
		if got := alertsFor(t, rule, src, file); len(got) != 1 {
			t.Errorf("%s: %v, want one alert", file, got)
		}
	}
}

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

	start := time.Now()
	files, err := l.LintStringAs(src, "t.json")
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("took %v", took)
	}
	if len(files) != 1 || len(files[0].Alerts) != 1 {
		t.Errorf("want the one misspelling, got %d files", len(files))
	}
}
