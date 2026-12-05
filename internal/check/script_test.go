package check

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// compileScript builds a rule's program the way NewScript does, without the
// config plumbing needed to read one off disk.
func compileScript(t *testing.T, src string) *program {
	t.Helper()

	compiled, err := compileProgram([]byte(src), []string{"text", "fmt", "math"}, map[string]interface{}{"scope": ""}, append([]string{scriptRowsName}, scriptLineNames...)...)
	if err != nil {
		t.Fatal(err)
	}

	return compiled
}

// A machine is run again for the next block, and by other files at once:
// each run has its own text, and nothing of the last one's.
func TestScriptRunsDoNotShareState(t *testing.T) {
	s := Script{compiled: compileScript(t, `
text := import("text")
matches := []
found := text.re_compile("x+").find(scope, -1)
if found { for m in found { matches = append(matches, {begin: m[0].begin, end: m[0].end}) } }
`)}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for n := 0; n < 200; n++ {
				want := (i + n) % 4
				alerts, err := s.Run(nlp.Block{Text: strings.Repeat("x ", want)}, nil, nil)
				if err != nil {
					t.Error(err)
					return
				}
				if len(alerts) != want {
					t.Errorf("%d alerts for %d matches", len(alerts), want)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}

// A rule that never returns is reported rather than left to run. Without the
// deadline this test does not fail, it hangs.
func TestScriptRunStopsAtTheTimeout(t *testing.T) {
	s := Script{
		compiled: compileScript(t, "matches := []\nfor { }"),
		path:     "Runaway.yml",
	}

	start := time.Now()
	_, err := s.Run(nlp.Block{Text: "some text to match against"}, nil, nil)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("a script that never returns should have been stopped")
	}
	if elapsed > tengoTimeout*3 {
		t.Errorf("took %s to give up on a %s timeout", elapsed, tengoTimeout)
	}
}

// The report has to name the rule: a file may hold several checks, and the name
// is the handle a user already has for finding and changing one.
func TestScriptRunTimeoutNamesTheRule(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Runaway.yml")

	err := os.WriteFile(path,
		[]byte("extends: script\nlevel: error\nscript: |\n  for { }\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	s := Script{compiled: compileScript(t, "matches := []\nfor { }"), path: path}
	s.Name = "Runaway.Loop"

	_, err = s.Run(nlp.Block{Text: "some text"}, nil, nil)
	if err == nil {
		t.Fatal("expected an error")
	}

	for _, want := range []string{"Runaway.Loop", "did not finish within"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error is missing %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "context deadline exceeded") {
		t.Errorf("error still reports Go's internal wording:\n%v", err)
	}
}

// A file a script runs out of time on is passed over, so the run keeps what
// every other rule finds; a rule that does so on file after file ends it.
func TestScriptTimeoutSkipsTheFile(t *testing.T) {
	s := Script{compiled: compileScript(t, "matches := []\nfor { }"), Timeout: 0.05}
	s.Name = "Slow.Loop"

	for i := range maxTimeouts {
		f := &core.File{Path: fmt.Sprintf("skipped-%d.md", i)}
		if _, err := s.Run(nlp.Block{Text: "some text"}, f, nil); err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
		if !Unfinished(f.Path) {
			t.Errorf("%s is not marked as unfinished", f.Path)
		}
	}

	_, err := s.Run(nlp.Block{Text: "some text"}, &core.File{Path: "one-too-many.md"}, nil)
	if err == nil || !strings.Contains(err.Error(), "did not finish within 50ms") {
		t.Errorf("want the run ended past %d files, got: %v", maxTimeouts, err)
	}
	if Unfinished("clean.md") {
		t.Error("a file no rule was skipped on is marked as unfinished")
	}
}

// The deadline must not cost a working rule its result.
func TestScriptRunReturnsMatchesWithinTheTimeout(t *testing.T) {
	src := `
text := import("text")

matches := []
idx := text.index(scope, "storage")
if idx >= 0 {
	matches = append(matches, {begin: idx, end: idx + 7})
}
`

	s := Script{
		compiled: compileScript(t, src),
		path:     "Storage.yml",
	}

	alerts, err := s.Run(nlp.Block{Text: "the storage layer"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(alerts) != 1 {
		t.Fatalf("got %d alerts, want 1", len(alerts))
	}
	if got := alerts[0].Match; got != "storage" {
		t.Errorf("matched %q, want %q", got, "storage")
	}
}

// A script that reads the scope's lines without declaring them is given
// them, with where each starts and which are fenced code.
func TestScriptIsGivenItsLines(t *testing.T) {
	s := Script{compiled: compileScript(t, `
matches := []
for i, line in lines {
  if line_code[i] == 0 && line == "x" { matches = append(matches, {begin: line_starts[i], end: line_starts[i] + len(line)}) }
}
for f in fences { matches = append(matches, {begin: f[0], end: f[1]}) }
`)}

	text := "x\n```\nx\n```\nx\n~~~~ sh\n```\n~~~\n~~~~\n"
	alerts, err := s.Run(nlp.Block{Text: text}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range alerts {
		got = append(got, fmt.Sprintf("%d-%d", a.Span[0], a.Span[1]))
	}
	// The two lines of text, and the two blocks of code: the second is
	// closed only by a fence as long as the one that opened it.
	if want := "0-1 12-13 2-11 14-34"; strings.Join(got, " ") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

// A script on a table that reads its rows is given them divided: where
// each pipe is shown, the spaces beside it, and the cells between.
func TestScriptIsGivenItsRows(t *testing.T) {
	s := Script{compiled: compileScript(t, `
matches := []
for row in rows {
  note := ""
  for c in row.cells { note += "[" + c + "]" }
  note += " pipes"
  for p in row.pipes { note += " " + string(p) }
  note += " gaps"
  for g in row.gaps { note += " " + string(g) }
  matches = append(matches, {begin: row.at, end: row.at + len(row.text), message: note})
}
`)}

	text := strings.Join([]string{
		"| a | bb |  ",
		"|a|  b|",
		"> | 拉取 | a \\| b |",
		"a | b",
		"",
	}, "\n")
	alerts, err := s.Run(nlp.Block{Text: text}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		// A pipe that opens a row has nothing before it, and one that
		// closes it nothing after: two gaps fewer than twice the pipes.
		"0-12 [][ a ][ bb ][] pipes 0 4 9 gaps 1 1 1 1",
		"13-20 [][a][  b][] pipes 0 2 6 gaps 0 0 2 0",
		// What quotes the row is its first cell's, a wide character is
		// two columns, and an escaped pipe divides nothing.
		"21-42 [> ][ 拉取 ][ a \\| b ][] pipes 2 9 18 gaps 1 1 1 1",
		"43-48 [a ][ b] pipes 2 gaps 1 1",
		"49-49 [] pipes gaps",
	}
	if len(alerts) != len(want) {
		t.Fatalf("got %d rows, want %d", len(alerts), len(want))
	}
	for i, a := range alerts {
		if got := fmt.Sprintf("%d-%d %s", a.Span[0], a.Span[1], a.Message); got != want[i] {
			t.Errorf("row %d:\n got %s\nwant %s", i, got, want[i])
		}
	}
}

// A script with a variable of its own by one of those names keeps it.
func TestScriptKeepsItsOwnLines(t *testing.T) {
	s := Script{compiled: compileScript(t, `
text := import("text")
matches := []
lines := text.split(scope, " ")
if len(lines) == 3 { matches = append(matches, {begin: 0, end: 1}) }
`)}
	if s.compiled.has("line_code") {
		t.Error("a name the script never reads was declared for it")
	}
	alerts, err := s.Run(nlp.Block{Text: "a b c"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 {
		t.Errorf("got %d alerts, want 1", len(alerts))
	}
}
