package mcp

import (
	"strings"
	"testing"
)

const lineCursor = `extends: script
message: "Don't end a line with a space."
scope: raw
script: |
  text := import("text")
  matches := []
  for line in text.split(scope, "\n") {
    if text.has_suffix(line, " ") {
      start := text.index(scope, line)
      matches = append(matches, {begin: start, end: start + len(line)})
    }
  }
`

func checksOf(findings []auditFinding) map[string]auditFinding {
	out := map[string]auditFinding{}
	for _, f := range findings {
		if f.Check != "no-tests" { // told of every tree without cases
			out[f.Check] = f
		}
	}
	return out
}

func TestUpgradeScriptIdioms(t *testing.T) {
	cases := []struct{ check, since, script string }{
		{"own-lines", "3.30.0", `lines := text.split(scope, "\n")`},
		{"line-by-search", "3.30.0", `start := text.index(scope, line)`},
		{"own-fences", "3.30.0", "if text.has_prefix(trimmed, \"```\") { in_fence = !in_fence }"},
		{"own-comments", "3.32.0", `scope = text.re_replace("(?s)<!--.*?-->", scope, "")`},
		{"own-front-matter", "3.32.0", `if i == 0 && text.trim_space(line) == "---" { skip = true }`},
		{"own-sentences", "3.32.0", "parts := text.re_split(`[.!?]+\\s*`, prose)"},
		{"own-sections", "3.32.0", "parts := text.re_split(`(?m)^#{1,6}\\s+[^\\n]+\\n`, scope)"},
	}
	for _, c := range cases {
		rule := "extends: script\nscope: raw\nscript: |\n  text := import(\"text\")\n  " + c.script + "\n"
		got := checksOf(upgradeFindings(map[string]string{"styles/Acme/Rule.yml": rule}))
		f, ok := got[c.check]
		if !ok || len(got) != 1 {
			t.Errorf("%s: want that check alone, got %v", c.check, got)
			continue
		}
		if f.Since != c.since || f.Rule != "Acme.Rule" || f.Kind != kindUpgrade || !strings.HasPrefix(f.Link, docsRoot+"checks/script#") {
			t.Errorf("%s: got %+v", c.check, f)
		}
	}
}

func TestUpgradeSkipsWhatAlreadyChanged(t *testing.T) {
	rule := `extends: script
scope: raw
script: |
  vale := import("vale")
  // A "<!--" in the text is not ours to find.
  prose := vale.mask(scope, comments)
  matches := []
  for s in vale.sentences(prose) {
    matches = append(matches, {begin: s.begin, end: s.end})
  }
`
	if got := checksOf(upgradeFindings(map[string]string{"styles/Acme/Rule.yml": rule})); len(got) != 0 {
		t.Errorf("a script on the new names has nothing to change, got %+v", got)
	}
	plain := "extends: existence\ntokens:\n  - '<!--'\n"
	if got := checksOf(upgradeFindings(map[string]string{"styles/Acme/Rule.yml": plain})); len(got) != 0 {
		t.Errorf("only scripts are read, got %+v", got)
	}
}

func TestUpgradeReadsScriptFiles(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Rule.yml":              "extends: script\nscope: raw\nscript: Lines.tengo\n",
		"styles/config/scripts/Lines.tengo": "text := import(\"text\")\nlines := text.split(scope, \"\\n\")\n",
	}
	if got := checksOf(upgradeFindings(files)); got["own-lines"].Rule != "Acme.Rule" {
		t.Errorf("a script in config/scripts is read for its rule, got %+v", got)
	}
}

func TestUpgradeGroupsARepeatedCheck(t *testing.T) {
	files := map[string]string{}
	for _, name := range []string{"A", "B", "C", "D"} {
		files["styles/Acme/"+name+".yml"] = strings.Replace(lineCursor, "a space", name, 1)
	}
	got := checksOf(upgradeFindings(files))
	lines := got["own-lines"]
	if lines.Rule != "" || len(lines.Rules) != 4 || !strings.HasPrefix(lines.Reason, "4 rules: each splits") {
		t.Errorf("four rules with one idiom are one finding, got %+v", lines)
	}
	shared := got["shared-script"]
	if len(shared.Rules) != 4 || !strings.Contains(shared.Reason, "4 scripts repeat at least 8 lines") {
		t.Errorf("four copies of a script are told once, got %+v", shared)
	}
}

func TestUpgradeSharedAcrossStyles(t *testing.T) {
	files := map[string]string{
		"styles/Acme/A.yml":  lineCursor,
		"styles/Other/B.yml": strings.Replace(lineCursor, "a space", "B", 1),
	}
	shared := checksOf(upgradeFindings(files))["shared-script"]
	if shared.Since != "3.32.0" || !strings.Contains(shared.Fix, "config/scripts") {
		t.Errorf("what two styles share goes under config/scripts, got %+v", shared)
	}
	fence := "extends: script\nscope: raw\nscript: |\n  delim := `^----`\n"
	if got := checksOf(upgradeFindings(map[string]string{"styles/Acme/R.yml": fence})); len(got) != 0 {
		t.Errorf("a listing block's delimiter is not front matter, got %+v", got)
	}
}

func TestUpgradeTemplates(t *testing.T) {
	counts := `{{- $e := 0 -}}{{- $w := 0 -}}
{{- range .Files -}}{{- range .Alerts -}}
{{- if eq .Severity "error" -}}{{- $e = add1 $e -}}{{- else -}}{{- $w = add1 $w -}}{{- end -}}
{{- end -}}{{- end -}}
{{ $e }} errors, {{ $w }} warnings
`
	files := map[string]string{
		"styles/config/templates/count.tmpl": counts,
		"styles/config/templates/now.tmpl":   "{{ .Errors }} errors, {{ .Warnings }} warnings\n",
		"styles/config/templates/ci.tmpl":    `{"version": "2.1.0", "$schema": "https://json.schemastore.org/sarif-2.1.0.json"}`,
	}
	got := upgradeFindings(files)
	if len(got) != 2 {
		t.Fatalf("want two findings, got %+v", got)
	}
	if got[0].Rule != "templates/ci.tmpl" || got[0].Check != "packaged-format" {
		t.Errorf("a SARIF template is the package's, got %+v", got[0])
	}
	if got[1].Rule != "templates/count.tmpl" || got[1].Check != "own-counts" || got[1].Since != "3.32.0" {
		t.Errorf("a template's own counters are the run's counts, got %+v", got[1])
	}
}

func TestAuditFilesReportsTheFloor(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Rule.yml":  strings.Replace(lineCursor, "text.has_suffix(line, \" \")", "line == \"---\"", 1),
		"styles/Acme/meta.json": `{"vale_version": ">=3.0.0"}`,
	}
	res := AuditFiles(files, []string{"upgrade"})
	vale, _ := res["vale"].(obj)
	if vale["upgradesNeed"] != "3.32.0" || vale["declared"] != ">=3.0.0" {
		t.Errorf("the newest fix and the declared floor are both given, got %v", res["vale"])
	}
	for _, f := range res["findings"].([]auditFinding) {
		if f.Kind != kindUpgrade {
			t.Errorf("only upgrade findings were asked for, got %+v", f)
		}
	}
	if plain := AuditFiles(files, []string{"correctness"}); plain["vale"] != nil {
		t.Errorf("no upgrade findings, no versions; got %v", plain["vale"])
	}
}

func TestUpgradeScriptsThatNeedNoScript(t *testing.T) {
	length := "extends: script\nscope: raw\nscript: |\n  for i, line in lines {\n    if len(line) > 80 { matches = append(matches, {line: i}) }\n  }\n"
	got := checksOf(upgradeFindings(map[string]string{"styles/Acme/Long.yml": length}))
	if f := got["scripted-line-length"]; !strings.Contains(f.Fix, "formula: width") || f.Link != docsRoot+"topics/markup#layout" {
		t.Errorf("a line-length script is a metric rule, got %+v", got)
	}
	numbers := "extends: script\nscope: raw\nscript: |\n  m := text.re_find(`^(\\d+)\\.`, line)\n  n := text.atoi(m[0][1].text)\n"
	got = checksOf(upgradeFindings(map[string]string{"styles/Acme/Numbers.yml": numbers}))
	if _, ok := got["scripted-numbering"]; !ok || len(got) != 1 {
		t.Errorf("a numbering script is a metric rule, got %+v", got)
	}
}

func TestUpgradeUntested(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Own.yml":        "extends: existence\ntokens: [a]\ntests:\n  - input: a\n    want: ''\n",
		"styles/Acme/Beside.yml":     "extends: existence\ntokens: [b]\n",
		"styles/Acme/Bare.yml":       "extends: existence\ntokens: [c]\n",
		"styles/Acme/Cases.test.yml": "- name: b\n  rule: Beside.yml\n  input: b\n  contains: b\n",
	}
	var found auditFinding
	for _, f := range upgradeFindings(files) {
		if f.Check == "no-tests" {
			found = f
		}
	}
	if len(found.Rules) != 1 || found.Rules[0] != "Acme.Bare" || !strings.HasPrefix(found.Reason, "1 of 3 rules") {
		t.Errorf("only the rule no case runs is named, got %+v", found)
	}
}

func TestPackageFindings(t *testing.T) {
	rule := "extends: script\nscope: raw\nscript: |\n  vale := import(\"vale\")\n  s := vale.sentences(scope)\n"
	check := func(metaJSON string) map[string]auditFinding {
		return checksOf(packageFindings(map[string]string{"P/meta.json": metaJSON, "P/styles/Acme/S.yml": rule}))
	}

	got := check(`{"vale_version": ">=3.0.0"}`)
	low := got["floor-too-low"]
	if low.Since != "3.32.0" || len(low.Rules) != 1 || low.Rules[0] != "Acme.S" || !strings.Contains(low.Fix, ">=3.32.0") {
		t.Errorf("a floor under what the rules use is told, got %+v", got)
	}
	// A GitHub release has a feed sync finds itself, so no earlier releases
	// is no defect.
	if _, ok := got["no-fallback"]; ok {
		t.Errorf("got %+v", got)
	}

	got = check(`{"vale_version": ">=3.32.0", "feed": "https://example.com/releases.atom"}`)
	if len(got) != 0 {
		t.Errorf("a floor that fits, with a feed, has nothing to change; got %+v", got)
	}

	got = check(`{}`)
	if f := got["no-floor"]; f.Since != "3.32.0" || len(got) != 1 {
		t.Errorf("no floor at all is told with the one the rules need, got %+v", got)
	}

	if got := packageFindings(map[string]string{"styles/Acme/S.yml": rule}); len(got) != 0 {
		t.Errorf("a tree with no meta.json is not a package, got %+v", got)
	}
}

// An older Vale skips a rule on a doc() scope rather than failing, so a
// package can keep an older floor with one.
func TestPackageFloorBelowSkippedScope(t *testing.T) {
	got := checksOf(packageFindings(map[string]string{
		"P/meta.json":         `{"vale_version": ">=1.0.0", "feed": "x"}`,
		"P/styles/Acme/R.yml": "extends: existence\nscope: raw & doc(pre)\ntokens: [a]\n",
	}))
	if len(got) != 0 {
		t.Errorf("a skipped scope needs no higher floor, got %+v", got)
	}
}

func TestAuditSplitsByTheFloor(t *testing.T) {
	files := map[string]string{
		"Pkg/meta.json":            `{"vale_version": ">=3.30.0", "feed": "x"}`,
		"Pkg/styles/Acme/Rule.yml": strings.Replace(lineCursor, "text.has_suffix(line, \" \")", "line == \"---\"", 1),
		"pkg/meta.json":            `{"vale_version": ">=3.30.0", "feed": "x"}`,
		"pkg/styles/Acme/Rule.yml": "extends: existence\ntokens: [twin]\n",
	}
	res := AuditFiles(files, []string{"upgrade"})
	if res["rulesAudited"] != 1 {
		t.Fatalf("an archive's lowercase copy is not a second package, got %v rules", res["rulesAudited"])
	}
	vale, _ := res["vale"].(obj)
	if vale["withinFloor"] != 3 || vale["raiseFloor"] != 1 {
		t.Errorf("want three fixes within the floor and one above it, got %v", vale)
	}
	findings, _ := res["findings"].([]auditFinding)
	raising, tests := findings[len(findings)-2], findings[len(findings)-1]
	if raising.Check != "own-front-matter" || !raising.Raises || tests.Check != "no-tests" {
		t.Errorf("what raises the floor follows what doesn't, and says so; got %+v then %+v", raising, tests)
	}
}

func TestUpgradeSpeed(t *testing.T) {
	slow := `extends: script
message: "'%s' has a shorter form."
scope: text
script: |
  text := import("text")
  short := {
    "in order to": "to"
  }
  matches := []
  for part in text.split(scope, ";") {
    for long, unused in short {
      if text.re_match("(?i)" + long, part) {
        matches = append(matches, {begin: 0, end: len(part)})
      }
    }
  }
`
	got := checksOf(upgradeFindings(map[string]string{"styles/Acme/Short.yml": slow}))
	if f := got["no-setup"]; f.Since != "3.31.0" || f.Link != docsRoot+"checks/script#setup" {
		t.Errorf("a table rebuilt on every block belongs in setup, got %+v", got)
	}
	// text.re_compile is Tengo's own, so the fix needs no newer Vale.
	if f, ok := got["recompiled-regex"]; !ok || f.Since != "" || !strings.Contains(f.Fix, "text.re_compile") {
		t.Errorf("a pattern compiled in a loop is told, got %+v", got)
	}

	// On `raw` a script runs once, and one pattern in one loop costs little.
	once := `extends: script
scope: raw
script: |
  text := import("text")
  words := {
    "a": 1
  }
  matches := []
  for line in lines {
    if text.re_match("^a", line) { matches = append(matches, {begin: 0, end: 1}) }
  }
`
	got = checksOf(upgradeFindings(map[string]string{"styles/Acme/Short.yml": once}))
	if len(got) != 0 {
		t.Errorf("nothing here is worth moving, got %+v", got)
	}
}

func TestUpgradeRepeatedWork(t *testing.T) {
	rule := "extends: script\nscope: sentence\nscript: |\n  vale := import(\"vale\")\n  words := vale.words(scope)\n  matches := []\n"
	files := map[string]string{
		"styles/Acme/A.yml": rule,
		"styles/Acme/B.yml": rule + "  n := len(words)\n",
		"styles/Acme/C.yml": strings.Replace(rule, "words := vale.words(scope)", "words := vale.kept(\"w\", scope)", 1),
	}
	f := checksOf(upgradeFindings(files))["repeated-work"]
	if len(f.Rules) != 2 || !strings.Contains(f.Reason, "`vale.words(scope)` on the `sentence` scope") {
		t.Errorf("two rules splitting one block the same way are told, got %+v", f)
	}
}

func TestAuditGroupsASharedCost(t *testing.T) {
	files := map[string]string{}
	for _, name := range []string{"A", "B", "C", "D"} {
		files["styles/Acme/"+name+".yml"] = "extends: sequence\nmessage: " + name + "\ntokens:\n  - tag: DT\n  - tag: NN\n"
	}
	var inherent []auditFinding
	for _, f := range auditStyle(nil, files, []string{"performance"}) {
		if f.CostClass == "inherent" {
			inherent = append(inherent, f)
		}
	}
	if len(inherent) != 1 || len(inherent[0].Rules) != 4 || !strings.HasPrefix(inherent[0].Reason, "4 rules: no token names") {
		t.Errorf("four rules pay one cost, told once; got %+v", inherent)
	}
}

func TestMeasureFiles(t *testing.T) {
	files := map[string]string{
		"/Pkg/styles/Acme/Very.yml": "extends: existence\nmessage: \"'%s'\"\ntokens:\n  - very\n",
	}
	res := AuditFiles(files, []string{"upgrade"})
	if err := MeasureFiles(res, files, "A very good day.\n", "md"); err != nil {
		t.Fatal(err)
	}
	m, _ := res["measured"].(measuredResult)
	if len(m.Rules) != 1 || m.Rules[0].Rule != "Acme.Very" || m.Rules[0].Alerts != 1 {
		t.Errorf("a package is measured where it stands, got %+v", m)
	}

	after := map[string]string{"/Pkg/styles/Acme/Very.yml": strings.Replace(files["/Pkg/styles/Acme/Very.yml"], "very", "good", 1)}
	after["/Pkg/styles/Acme/New.yml"] = files["/Pkg/styles/Acme/Very.yml"]
	c, err := CompareFiles(files, after, "A very, very good day.\n", "md")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Rules) != 1 || c.Rules[0].Same || c.Rules[0].BeforeLines != 4 {
		t.Errorf("a rule that says something else is not the same, got %+v", c)
	}
	if same, _ := CompareFiles(files, files, "A very good day.\n", "md"); len(same.Rules) != 1 || !same.Rules[0].Same {
		t.Errorf("a style compared with itself says the same, got %+v", same)
	}
	if len(c.Rules) != 1 || c.Rules[0].Rule != "Acme.Very" || c.Rules[0].BeforeAlerts != 2 || c.Rules[0].AfterAlerts != 1 {
		t.Errorf("the rule both versions have is paired, with its alerts in each; got %+v", c)
	}
}

func TestWithCost(t *testing.T) {
	res := obj{"findings": []auditFinding{
		{Rule: "A.Slow", Kind: kindUpgrade, Check: "no-setup"},
		{Rules: []string{"A.Slow", "A.Other"}, Kind: kindUpgrade, Check: "no-tests"},
	}}
	withCost(res, measuredResult{Rules: []measuredRule{{Rule: "A.Slow", LintMs: 4}, {Rule: "A.Other", LintMs: 1.5}}})
	findings, _ := res["findings"].([]auditFinding)
	m, _ := res["measured"].(measuredResult)
	if findings[0].CostMs != 4 || findings[1].CostMs != 0 || m.FixableMs != 4 {
		t.Errorf("a finding carries its rules' time, and only a speed fix counts as fixable; got %+v, %v", findings, m.FixableMs)
	}
}

func TestByVersion(t *testing.T) {
	got := byVersion([]auditFinding{
		{Rule: "A.One", Kind: kindUpgrade, Since: "3.30.0"},
		{Rules: []string{"A.One", "A.Two"}, Kind: kindUpgrade, Since: "3.32.0"},
		{Rule: "A.Two", Kind: kindUpgrade, Since: "3.32.0"},
		{Rule: "meta.json", Extends: "package", Kind: kindUpgrade, Since: "3.32.0"},
		{Rule: "A.Three", Kind: kindCorrectness},
	})
	want := []release{{"3.32.0", 3, 2}, {"3.30.0", 1, 1}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("want %v, got %v", want, got)
	}
}

func TestAuditReadsAnOrderedSwap(t *testing.T) {
	rule := "extends: substitution\nmessage: m\nswap:\n  - 'GitLab [Ss]elf-managed': GitLab Self-Managed\n  - GitLab dedicated: GitLab Dedicated\n"
	for _, f := range auditRule(nil, "Acme.Swap", rule, nil) {
		if f.Kind == kindAudit {
			t.Errorf("a swap written as a list is read, got %+v", f)
		}
	}
}
