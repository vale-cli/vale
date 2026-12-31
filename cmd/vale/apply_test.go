package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

// writeApplyFixture builds a config, three action-carrying rules, and the
// documents the tests rewrite.
func writeApplyFixture(t *testing.T, root string) {
	t.Helper()

	files := map[string]string{
		".vale.ini": "StylesPath = styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = T\n",
		"styles/T/Swap.yml": "extends: substitution\nmessage: \"Use '%s'.\"\nlevel: warning\n" +
			"action:\n  name: replace\nswap:\n  utilize: use\n  leverage: exploit\n",
		"styles/T/Multi.yml": "extends: existence\nmessage: \"Vague: '%s'.\"\nlevel: warning\n" +
			"action:\n  name: replace\n  params:\n    - alpha\n    - beta\ntokens:\n  - vagueterm\n",
		"styles/T/OverA.yml": "extends: substitution\nmessage: \"Use '%s'.\"\nlevel: warning\n" +
			"action:\n  name: replace\nswap:\n  quite bad: poor\n",
		"styles/T/OverB.yml": "extends: substitution\nmessage: \"Use '%s'.\"\nlevel: warning\n" +
			"action:\n  name: replace\nswap:\n  bad outcome: failure\n",
	}

	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestApplyFixes is the acceptance test for `fix --apply`: the two
// unambiguous swaps are written, the multi-suggestion alert and the
// overlapping pair are reported rather than guessed at, and a file with no
// action-carrying alerts comes back byte-identical.
func TestApplyFixes(t *testing.T) {
	root := t.TempDir()
	writeApplyFixture(t, root)

	doc := filepath.Join(root, "doc.md")
	body := "We should utilize the API and leverage the cache.\n\n" +
		"This vagueterm stays, and this was a quite bad outcome.\n"
	if err := os.WriteFile(doc, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	clean := filepath.Join(root, "clean.md")
	cleanBody := "Nothing actionable here at all.\n"
	if err := os.WriteFile(clean, []byte(cleanBody), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanInfo, err := os.Stat(clean)
	if err != nil {
		t.Fatal(err)
	}

	flags := &core.CLIFlags{
		Path:  filepath.Join(root, ".vale.ini"),
		InExt: ".txt",
		Glob:  "*",
		Apply: true, All: true,
	}
	if err = applyFixes([]string{doc, clean}, flags); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	want := "We should use the API and exploit the cache.\n\n" +
		"This vagueterm stays, and this was a quite bad outcome.\n"
	if string(got) != want {
		t.Errorf("applied content:\n%q\nwant:\n%q", got, want)
	}

	after, err := os.ReadFile(clean)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != cleanBody {
		t.Error("a file with no action-carrying alerts was rewritten")
	}
	if info, sErr := os.Stat(clean); sErr == nil &&
		info.ModTime() != cleanInfo.ModTime() {
		t.Error("a file with no action-carrying alerts was touched")
	}
}

// TestResolveEdits pins the conflict policy: exact duplicates collapse into
// one applied edit, and every member of an overlapping cluster is skipped.
func TestResolveEdits(t *testing.T) {
	report := fixedFile{}
	kept := resolveEdits([]fixEdit{
		{begin: 40, end: 50, text: "x", check: "T.C", line: 2, col: 1},
		{begin: 0, end: 5, text: "a", check: "T.A", line: 1, col: 1},
		{begin: 0, end: 5, text: "a", check: "T.B", line: 1, col: 1},
		{begin: 44, end: 60, text: "y", check: "T.D", line: 2, col: 5},
	}, &report)

	if len(kept) != 1 || kept[0].check != "T.A" {
		t.Errorf("kept = %v, want the deduplicated T.A edit alone", kept)
	}
	if len(report.Skipped) != 2 {
		t.Fatalf("skipped = %v, want the overlapping pair", report.Skipped)
	}
	if report.Skipped[0].Reason != "overlaps T.D" ||
		report.Skipped[1].Reason != "overlaps T.C" {
		t.Errorf("reasons = %v", report.Skipped)
	}
}

// TestByteSpan pins the line/column-to-byte mapping, including multi-byte
// characters and the match-equality guard.
func TestByteSpan(t *testing.T) {
	raw := []byte("naïve café here\nsecond line\n")
	starts := lineOffsets(raw)

	// "café" is characters 7-10 of line one.
	b, e, ok := byteSpan(raw, starts, core.Alert{
		Line: 1, Span: []int{7, 10}, Match: "café"})
	if !ok || string(raw[b:e]) != "café" {
		t.Errorf("byteSpan = %d, %d, %v", b, e, ok)
	}

	if _, _, ok = byteSpan(raw, starts, core.Alert{
		Line: 1, Span: []int{7, 10}, Match: "cafe"}); ok {
		t.Error("mapped a span whose bytes are not the match")
	}
	if _, _, ok = byteSpan(raw, starts, core.Alert{
		Line: 2, Span: []int{1, 99}, Match: "second"}); ok {
		t.Error("mapped a span past the end of its line")
	}
}

// TestApplyRemoveTakesASpace pins that deleting a word does not leave two
// spaces behind: the space after the match goes with it, or the one before
// when the match ends the line.
func TestApplyRemoveTakesASpace(t *testing.T) {
	root := t.TempDir()
	writeApplyFixture(t, root)

	rule := filepath.Join(root, "styles", "T", "Drop.yml")
	body := "extends: existence\nmessage: \"Drop '%s'.\"\nlevel: warning\n" +
		"action:\n  name: remove\ntokens:\n  - very\n"
	if err := os.WriteFile(rule, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	doc := filepath.Join(root, "doc.md")
	text := "This is very good.\n\nIt is fine, very\n"
	if err := os.WriteFile(doc, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	flags := &core.CLIFlags{
		Path:  filepath.Join(root, ".vale.ini"),
		InExt: ".txt",
		Glob:  "*",
		Apply: true, All: true,
	}
	if err := applyFixes([]string{doc}, flags); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	want := "This is good.\n\nIt is fine,\n"
	if string(got) != want {
		t.Errorf("applied content:\n%q\nwant:\n%q", got, want)
	}
}

func TestWidenRemoval(t *testing.T) {
	raw := []byte("a very good one")
	cases := []struct{ begin, end, wantBegin, wantEnd int }{
		{2, 6, 2, 7},     // "very " -- the space after
		{12, 15, 11, 15}, // " one" -- the space before, at the end
		{0, 1, 0, 2},     // "a " -- at the start
	}
	for _, tc := range cases {
		b, e := widenRemoval(raw, tc.begin, tc.end)
		if b != tc.wantBegin || e != tc.wantEnd {
			t.Errorf("[%d:%d] -> [%d:%d], want [%d:%d]", tc.begin, tc.end, b, e, tc.wantBegin, tc.wantEnd)
		}
	}
	if b, e := widenRemoval([]byte("x-y"), 0, 1); b != 0 || e != 1 {
		t.Errorf("no space: [%d:%d]", b, e)
	}
}

func TestWidenRemovalKeepsWordsApart(t *testing.T) {
	for _, tc := range []struct{ text, match, want string }{
		{"Wait... what", "...", "Wait what"},
		{"*Wait*... what", "...", "*Wait* what"},
		{"Wait ...what", "...", "Wait what"},
		{"a very good one", "very", "a good one"},
		{"Very good", "Very", "good"},
		{"(very good)", "very", "(good)"},
		{"is *very good*", "very", "is *good*"},
		{"is good, very.", "very", "is good,."},
		{"is good very", "very", "is good"},
	} {
		at := strings.Index(tc.text, tc.match)
		b, e := widenRemoval([]byte(tc.text), at, at+len(tc.match))
		if got := tc.text[:b] + tc.text[e:]; got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.text, got, tc.want)
		}
	}
}

// TestApplyRemoveOpensSentence pins that the word after a removed opener
// takes its capital, and that a fix to that word is still made.
func TestApplyRemoveOpensSentence(t *testing.T) {
	root := t.TempDir()
	writeApplyFixture(t, root)

	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("styles/T/Drop.yml", "extends: existence\nmessage: \"Drop '%s'.\"\nlevel: warning\nignorecase: true\n"+
		"action:\n  name: remove\ntokens:\n  - actually\n  - please\n")
	write("styles/T/Plain.yml", "extends: substitution\nmessage: \"Use '%s', not '%s'.\"\nlevel: warning\nignorecase: true\n"+
		"capitalize: true\naction:\n  name: replace\nswap:\n  utilize: use\n")

	for _, tc := range []struct{ in, want string }{
		{"Please open it. Please close it.\n", "Open it. Close it.\n"},
		{"Actually, it works.\n", "It works.\n"},
		{"- Please run it.\n", "- Run it.\n"},
		{"1. Please run it.\n", "1. Run it.\n"},
		{"Please utilize it.\n", "Use it.\n"},
		{"To stop, please wait.\n", "To stop, wait.\n"},
		{"Please iOS users wait.\n", "iOS users wait.\n"},
		{"Please élargir it.\n", "Élargir it.\n"},
	} {
		write("doc.md", tc.in)
		doc := filepath.Join(root, "doc.md")
		flags := &core.CLIFlags{
			Path: filepath.Join(root, ".vale.ini"), InExt: ".txt", Glob: "*", Apply: true, All: true}
		if err := applyFixes([]string{doc}, flags); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("%q: got %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestApplyMarkupFixes is the acceptance test for a fix to the page as
// written, from a rule scoped to `raw`. What such a rule suggests is used
// as it is: space is kept, a removal takes none with it, a match may run
// over a line ending, and each alert's groups are its own. A rule that
// counts has the line it counted on to fix, so one that wants a blank line
// above a heading and one that wants a blank line below the line above it
// ask for the same line, which is added once; and a heading that wants one
// on both sides gets both.
func TestApplyMarkupFixes(t *testing.T) {
	root := t.TempDir()
	rule := func(name, body string) {
		path := filepath.Join(root, "styles", "T", name+".yml")
		if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".vale.ini"),
		[]byte("StylesPath = styles\nMinAlertLevel = suggestion\n\n[*.md]\nBasedOnStyles = T\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	head := "level: warning\nnonword: true\nscope: raw\n"
	rule("Groups", "extends: existence\nmessage: g\n"+head+
		"tokens:\n  - '(a|b)x(?!<)'\naction:\n  name: edit\n  params:\n    - [suffix, '<$1>']\n")
	rule("Tab", "extends: existence\nmessage: t\n"+head+
		"tokens:\n  - 'TAB'\naction:\n  name: replace\n  params:\n    - '    '\n")
	rule("Hash", "extends: existence\nmessage: h\n"+head+
		"tokens:\n  - '#(?= #)'\naction:\n  name: remove\n")
	rule("Join", "extends: existence\nmessage: j\n"+head+
		"tokens:\n  - 'one\\ntwo'\naction:\n  name: replace\n  params:\n    - 'one two'\n")
	rule("Above", "extends: metric\nmessage: a\nlevel: warning\nscope: 'raw & doc(h2)'\n"+
		"formula: blank_before\nmin: 1\naction:\n  name: edit\n  params:\n    - [prefix, \"\\n\"]\n")
	rule("Below", "extends: metric\nmessage: b\nlevel: warning\nscope: 'raw & doc(h2, p)'\n"+
		"formula: blank_after < 1 && last == 0\naction:\n  name: edit\n  params:\n    - [suffix, \"\\n\"]\n")

	doc := filepath.Join(root, "doc.md")
	body := "ax bx\n\nTABcode\n\n# # heading\n\none\ntwo\n## First\n## Second\nText.\n"
	if err := os.WriteFile(doc, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	flags := &core.CLIFlags{Path: filepath.Join(root, ".vale.ini"), InExt: ".txt", Glob: "*", Apply: true, All: true}
	if err := applyFixes([]string{doc}, flags); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	want := "ax<a> bx<b>\n\n    code\n\n # heading\n\none two\n\n## First\n\n## Second\n\nText.\n"
	if string(got) != want {
		t.Errorf("applied content:\n%q\nwant:\n%q", got, want)
	}
}

// TestApplyTakesBackWhatDoesNotStand pins that a fix is checked by linting
// the page again. One that leaves another rule something new to report,
// which nothing will fix, is taken back and reported; so is one that
// leaves its own rule reporting what it did before, which would be made
// again on every pass. The fixes beside them stand.
func TestApplyTakesBackWhatDoesNotStand(t *testing.T) {
	root := t.TempDir()
	rule := func(name, body string) {
		path := filepath.Join(root, "styles", "T", name+".yml")
		if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".vale.ini"),
		[]byte("StylesPath = styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = T\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rule("Drop", "extends: existence\nmessage: \"Drop '%s'.\"\nlevel: warning\n"+
		"action:\n  name: remove\ntokens:\n  - very\n")
	rule("Empty", "extends: existence\nmessage: \"Nothing is in these brackets.\"\nlevel: error\n"+
		"nonword: true\ntokens:\n  - '\\(\\)'\n")
	rule("Again", "extends: existence\nmessage: \"Mark '%s'.\"\nlevel: warning\n"+
		"action:\n  name: edit\n  params:\n    - [suffix, '!']\ntokens:\n  - marked\n")

	doc := filepath.Join(root, "doc.md")
	if err := os.WriteFile(doc, []byte("A very good one (very), and marked.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	flags := &core.CLIFlags{Path: filepath.Join(root, ".vale.ini"), InExt: ".txt", Glob: "*", Apply: true, All: true}
	if err := applyFixes([]string{doc}, flags); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	if want := "A good one (very), and marked.\n"; string(got) != want {
		t.Errorf("applied content:\n%q\nwant:\n%q", got, want)
	}
}

// TestApplyKeptAndGap pins two fixes a rule could not ask for. A
// `consistency` rule's fix is to write a thing the way the file keeps, read
// in its action as `$kept` from how each option says it is written. And a
// `metric` rule that finds a blank line too many removes what
// `blank_before` counted, and is reported on the blank line.
func TestApplyKeptAndGap(t *testing.T) {
	root := t.TempDir()
	rule := func(name, body string) {
		path := filepath.Join(root, "styles", "T", name+".yml")
		if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".vale.ini"),
		[]byte("StylesPath = styles\nMinAlertLevel = suggestion\n\n[*.md]\nBasedOnStyles = T\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rule("Marker", "extends: consistency\nmessage: m\nlevel: warning\nnonword: true\nscope: 'raw & doc(ul)'\n"+
		"options:\n  dash: '^-(?= )'\n  star: '^\\*(?= )'\nas:\n  dash: '-'\n  star: '*'\n"+
		"action:\n  name: replace\n  params:\n    - '$kept'\n")
	rule("Gap", "extends: metric\nmessage: g\nlevel: warning\nscope: 'raw & doc(li::first-line)'\n"+
		"formula: list_item > 1 && blank_before > 0 && list_loose <= list_tight\n"+
		"action:\n  name: remove\n  params:\n    - blank_before\n")

	doc := filepath.Join(root, "doc.md")
	if err := os.WriteFile(doc, []byte("* one\n* two\n\n* three\n\nText.\n\n- four\n- five\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	flags := &core.CLIFlags{Path: filepath.Join(root, ".vale.ini"), InExt: ".txt", Glob: "*", Apply: true, All: true}
	if err := applyFixes([]string{doc}, flags); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	if want := "* one\n* two\n* three\n\nText.\n\n* four\n* five\n"; string(got) != want {
		t.Errorf("applied content:\n%q\nwant:\n%q", got, want)
	}
}

// TestApplyResult pins that a `metric` rule's fix reads what its formula
// came to as `$result`: a rule whose formula is the number a list item
// should have writes that number where another is.
func TestApplyResult(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "styles", "T", "Number.yml")
	if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
		t.Fatal(err)
	}
	body := "extends: metric\nmessage: n\nlevel: warning\nscope: 'raw & doc(ol > li::first-line)'\n" +
		"formula: item\ncondition: \"!= number\"\n" +
		"action:\n  name: edit\n  params:\n    - [regex, '^\\d+', '$result']\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".vale.ini"),
		[]byte("StylesPath = styles\nMinAlertLevel = suggestion\n\n[*.md]\nBasedOnStyles = T\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	doc := filepath.Join(root, "doc.md")
	if err := os.WriteFile(doc, []byte("1. one\n3. two\n7. three\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	flags := &core.CLIFlags{Path: filepath.Join(root, ".vale.ini"), InExt: ".txt", Glob: "*", Apply: true, All: true}
	if err := applyFixes([]string{doc}, flags); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	if want := "1. one\n2. two\n3. three\n"; string(got) != want {
		t.Errorf("applied content:\n%q\nwant:\n%q", got, want)
	}
}

// TestApplyScriptFix pins that a script's match may say what it should be:
// its `fix` is the alert's one suggestion, used as it is written.
func TestApplyScriptFix(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "styles", "T", "Shout.yml")
	if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
		t.Fatal(err)
	}
	body := "extends: script\nmessage: s\nlevel: warning\nscope: raw\nscript: |\n" +
		"  text := import(\"text\")\n  matches := []\n" +
		"  for i, line in lines {\n" +
		"    if text.has_prefix(line, \"!\") {\n" +
		"      matches = append(matches, {begin: line_starts[i], end: line_starts[i] + len(line), fix: \"  $1 \" + text.to_upper(line[1:])})\n" +
		"    }\n  }\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".vale.ini"),
		[]byte("StylesPath = styles\nMinAlertLevel = suggestion\n\n[*.md]\nBasedOnStyles = T\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	doc := filepath.Join(root, "doc.md")
	if err := os.WriteFile(doc, []byte("one\n!two\nthree\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	flags := &core.CLIFlags{Path: filepath.Join(root, ".vale.ini"), InExt: ".txt", Glob: "*", Apply: true, All: true}
	if err := applyFixes([]string{doc}, flags); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	if want := "one\n  $1 TWO\nthree\n"; string(got) != want {
		t.Errorf("applied content:\n%q\nwant:\n%q", got, want)
	}
}

// TestApplyRemoveLine pins `remove` of `line`: a rule that reads the page
// as written takes out the whole of the lines its match is on, where a
// plain `remove` would leave an empty line behind.
func TestApplyRemoveLine(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "styles", "T", "Unused.yml")
	if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("extends: existence\nmessage: m\nlevel: warning\nnonword: true\n"+
		"scope: 'raw & link.definition.unused'\ntokens:\n  - '\\A\\[[^\\]]+\\]'\n"+
		"action:\n  name: remove\n  params:\n    - line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".vale.ini"),
		[]byte("StylesPath = styles\nMinAlertLevel = suggestion\n\n[*.md]\nBasedOnStyles = T\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	doc := filepath.Join(root, "doc.md")
	if err := os.WriteFile(doc, []byte("A [used] link.\n\n[unused]: a.md\n[used]: b.md\n[gone]: c.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	flags := &core.CLIFlags{Path: filepath.Join(root, ".vale.ini"), InExt: ".txt", Glob: "*", Apply: true, All: true}
	if err := applyFixes([]string{doc}, flags); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	if want := "A [used] link.\n\n[used]: b.md\n"; string(got) != want {
		t.Errorf("applied content:\n%q\nwant:\n%q", got, want)
	}
}

// TestApplyDefined pins a `conditional` rule's fix across scopes: a value
// the other scope has in another case is written as that scope has it,
// read in the action as `$defined`, and one it doesn't have is left. With
// `ignorecase` the first is not reported at all.
func TestApplyDefined(t *testing.T) {
	root := t.TempDir()
	rule := func(name, body string) {
		path := filepath.Join(root, "styles", "T", name+".yml")
		if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const base = "extends: conditional\nmessage: \"No heading is '%s'.\"\nlevel: warning\nscope: meta.class.url\n" +
		"first: '(?<=^#).+$'\nsecond: '^(.+)$'\nin: meta.class.anchor\n"
	rule("Fragment", base+"action:\n  name: replace\n  params:\n    - '$defined'\n")
	rule("Loose", base+"ignorecase: true\n")
	if err := os.WriteFile(filepath.Join(root, ".vale.ini"),
		[]byte("StylesPath = styles\nMinAlertLevel = suggestion\n\n[*.md]\nBasedOnStyles = T\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	doc := filepath.Join(root, "doc.md")
	if err := os.WriteFile(doc, []byte("# Heading One\n\nSee [this](#Heading-One) and [that](#nowhere).\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	flags := &core.CLIFlags{Path: filepath.Join(root, ".vale.ini"), InExt: ".txt", Glob: "*", Apply: true, All: true}
	if err := applyFixes([]string{doc}, flags); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	if want := "# Heading One\n\nSee [this](#heading-one) and [that](#nowhere).\n"; string(got) != want {
		t.Errorf("applied content:\n%q\nwant:\n%q", got, want)
	}
}
