package mcp

import (
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

// Shapes from the library that the audit once misread.

func scriptRule(scope, body string) map[string]string {
	return map[string]string{"styles/Acme/Rule.yml": "extends: script\nscope: " + scope +
		"\nscript: |\n  text := import(\"text\")\n" + body}
}

func TestUpgradeLeavesLibraryShapesAlone(t *testing.T) {
	cases := map[string]map[string]string{
		// The script splits a scope it has rewritten, which Vale's lines aren't of.
		"own-lines": scriptRule("raw", "  scope = text.re_replace(`(?s)////.*?////`, scope, \"\")\n  lines := text.split(scope, \"\\n\")\n"),
		// `comments` is empty on a narrowed raw scope.
		"own-comments": scriptRule("'raw & ~doc(body)'", "  if text.contains(scope, \"<!--\") { matches = [] }\n"),
		// A block delimiter, not a heading.
		"own-sections": scriptRule("raw", "  if text.re_match(`^={4}$`, line) { open = !open }\n"),
		// A delimiter with optional trailing space.
		"own-sections  ": scriptRule("raw", "  r := text.re_compile(\"^={4,}[ \\\\t]*$\")\n"),
		// A commit message's comment line.
		"own-sections ": scriptRule("raw", "  if text.re_match(\"^# \", line) { skip = true }\n"),
		// Whether a list is empty, not a line against a limit.
		"scripted-line-length": scriptRule("raw", "  if len(lines) > 0 { matches = [] }\n"),
	}
	for check, files := range cases {
		if f, ok := checksOf(upgradeFindings(files))[strings.TrimSpace(check)]; ok {
			t.Errorf("%s: got %+v", check, f)
		}
	}
}

func TestOwnCountsLeavesPerFileCounts(t *testing.T) {
	tmpl := "{{- range .Files -}}\n{{- $errors := 0}}{{- $warnings := 0}}\n{{- range .Alerts}}{{if eq .Severity \"error\"}}{{$errors = add $errors 1}}{{else}}{{$warnings = add $warnings 1}}{{end}}{{end}}\n{{end}}\n"
	files := map[string]string{"styles/config/templates/t.tmpl": tmpl}
	if f, ok := checksOf(upgradeFindings(files))["own-counts"]; ok {
		t.Errorf("counts reset per file aren't the run's: %+v", f)
	}
}

// A split inside a branch runs once, if ever.
func TestRepeatedWorkCountsTopLevelCalls(t *testing.T) {
	rule := "extends: script\nscope: sentence\nscript: |\n  text := import(\"text\")\n  if len(scope) > 80 {\n    words := text.fields(scope)\n  }\n"
	files := map[string]string{"styles/Acme/A.yml": rule, "styles/Acme/B.yml": rule}
	if f, ok := checksOf(upgradeFindings(files))["repeated-work"]; ok {
		t.Errorf("got %+v", f)
	}
}

// A rule under `_shared` is a base Vale doesn't load and coverage skips.
func TestNoTestsSkipsInertBases(t *testing.T) {
	files := map[string]string{
		"styles/Acme/_shared/Base.yml": "extends: existence\nmessage: x\ntokens:\n  - a\n",
		"styles/Acme/Rule.yml":         "extends: existence\nmessage: x\ntokens:\n  - b\ntests:\n  - name: x\n    input: b\n",
	}
	for _, f := range untested(files) {
		t.Errorf("got %+v", f)
	}
}

// Selector lists in doc() shipped in 3.23.0, and an older Vale fails on one.
// doc() and raw & doc() it skips, so they leave the floor where it is.
func TestDocFeatureVersions(t *testing.T) {
	for scope, want := range map[string]string{
		"doc(p)":           "",
		"doc(p, li)":       "3.23.0",
		"doc(:is(p, li))":  "3.23.0",
		"raw & doc(p)":     "",
		"raw & doc(p, li)": "3.23.0",
	} {
		files := map[string]string{"styles/Acme/R.yml": "extends: existence\nmessage: x\nscope: '" + scope + "'\ntokens:\n  - a\n"}
		if top, _ := needed(files); top.since != want {
			t.Errorf("%s: got %s, want %s", scope, top.since, want)
		}
	}
}

// Before 3.32.0 no comment had `doc` in its scope, so a rule scoped to it
// loaded and never reported.
func TestCommentDocFeatureVersion(t *testing.T) {
	for scope, want := range map[string]string{
		"comment.doc":    "3.32.0",
		"comment.doc.go": "3.32.0",
		"comment.go":     "",
	} {
		files := map[string]string{"styles/Acme/R.yml": "extends: existence\nmessage: x\nscope: " + scope + "\ntokens:\n  - a\n"}
		if top, _ := needed(files); top.since != want {
			t.Errorf("%s: got %s, want %s", scope, top.since, want)
		}
	}
}

// `summary` is every paragraph in one block, in every version.
func TestSummaryGapIsADefect(t *testing.T) {
	files := map[string]string{
		"styles/Acme/R.yml": "extends: occurrence\nmessage: x\nscope: summary\nmax: 1\ntoken: '\\bwithout\\s+a\\s+doubt\\b'\n",
		"meta.json":         `{"vale_version": ">=3.32.0"}`,
	}
	for _, f := range auditStyle(system.NewMemFS(), files, nil) {
		if f.Check == checkCrossBlockGap {
			if f.Kind != kindCorrectness || f.Since != "" || !strings.Contains(f.Fix, `(?!\s*\n\s*\n)`) {
				t.Errorf("got %+v", f)
			}
			return
		}
	}
	t.Error("expected a cross-block-gap defect")
}

// A style that needs a file its user supplies is left out of the timing,
// not the reason the whole package goes unmeasured.
func TestMeasureLeavesOutAStyleThatWontLoad(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Word.yml": "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - obviously\n",
		"styles/Own/Spell.yml": "extends: spelling\nmessage: x\nlevel: error\ndictionaries:\n  - Missing\n",
	}
	m, err := measureStyle(system.NewMemFS(), files, "This is obviously fine.\n", "md")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range m.Rules {
		switch r.Rule {
		case "Acme.Word":
			if r.Alerts != 1 {
				t.Errorf("Acme.Word: %+v", r)
			}
		case "Own.Spell":
			if !strings.Contains(r.Error, "left out") {
				t.Errorf("Own.Spell: %+v", r)
			}
		}
	}
}

// One rule that needs a file from outside the package is left out, and the
// others of its style are still timed.
func TestMeasureLeavesOutARuleThatWontLoad(t *testing.T) {
	word := "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - obviously\n"
	for name, broken := range map[string]string{
		"a dictionary": "extends: spelling\nmessage: x\nlevel: error\ndictionaries:\n  - Missing\n",
		"a script":     "extends: script\nmessage: x\nlevel: error\nscope: raw\nscript: Missing.tengo\n",
		"a parent":     "extends: Other.Word\nlevel: warning\n",
	} {
		files := map[string]string{
			"styles/Acme/Word.yml":   word,
			"styles/Acme/Child.yml":  "extends: Acme.Word\nlevel: warning\n",
			"styles/Acme/Broken.yml": broken,
		}
		m, err := measureStyle(system.NewMemFS(), files, "This is obviously fine.\n", "md")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if m.Unloaded != 1 {
			t.Errorf("%s: unloaded = %d, want 1", name, m.Unloaded)
		}
		for _, r := range m.Rules {
			switch r.Rule {
			case "Acme.Word", "Acme.Child":
				if r.Alerts != 1 || r.Error != "" {
					t.Errorf("%s: %+v", name, r)
				}
			case "Acme.Broken":
				if !strings.Contains(r.Error, "left out") {
					t.Errorf("%s: %+v", name, r)
				}
			}
		}
	}
}

// With no rule that loads, the timing is empty and not an error.
func TestMeasureWithNoRuleThatLoads(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Spell.yml": "extends: spelling\nmessage: x\nlevel: error\ndictionaries:\n  - Missing\n",
	}
	m, err := measureStyle(system.NewMemFS(), files, "This is fine.\n", "md")
	if err != nil {
		t.Fatal(err)
	}
	if m.Unloaded != 1 || m.Measured != 0 {
		t.Errorf("got %+v", m)
	}
}

// Escapes as a script's string holds them, from Changelog and AsciiDocDITA.
func TestOwnSectionsReadsEscapedPatterns(t *testing.T) {
	for _, line := range []string{
		`  if text.re_match("^#{1,6}\\s", line) { n++ }`,
		`  r := text.re_compile("^={2,}[ \\t]\\S.*$")`,
	} {
		if _, ok := checksOf(upgradeFindings(scriptRule("raw", line+"\n")))["own-sections"]; !ok {
			t.Errorf("%s: expected own-sections", line)
		}
	}
}
