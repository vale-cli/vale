package mcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func measuredOf(t *testing.T, files map[string]string, sample obj) measuredResult {
	t.Helper()

	out := call(t, system.NewMemFS(), "audit_style", obj{"files": files, "sample": sample})
	var r struct {
		Measured measuredResult `json:"measured"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return r.Measured
}

// The compile floor is the number the static `compile` cost class had no
// measured counterpart for: the whole style over no text at all.
func TestMeasuredReportsCompileFloorAndRanking(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Cheap.yml": "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - obviously\n",
		"styles/Acme/Wide.yml":  "extends: existence\nmessage: x\nlevel: error\nignorecase: true\ntokens:\n  - '[a-z]+ly'\n",
	}
	got := measuredOf(t, files, obj{"text": strings.Repeat("This is obviously a wordy and clearly padded sentence. ", 40), "format": "md"})

	if got.CompileFloorMs <= 0 {
		t.Error("the compile floor must be measured, not assumed")
	}
	if got.Measured != 2 {
		t.Fatalf("measured %d rules, want 2", got.Measured)
	}
	for _, r := range got.Rules {
		if r.Error != "" {
			t.Fatalf("%s: %s", r.Rule, r.Error)
		}
	}
	if got.Rules[0].LintMs < got.Rules[1].LintMs {
		t.Error("rules must be ranked slowest first")
	}
	if !strings.Contains(got.Note, "compilation") || !strings.Contains(got.Note, "paid once") {
		t.Errorf("the note must state the floor and that shared setup is not double-counted; got %q", got.Note)
	}
	if got.LintMs <= 0 {
		t.Error("the whole-run lint time must be reported beside the per-rule figures")
	}
}

// alertsPerMs is what separates "expensive" from "expensive and pointless".
func TestMeasuredReportsAlertsPerMs(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Fires.yml": "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - obviously\n",
	}
	got := measuredOf(t, files, obj{"text": "This is obviously wrong. It is obviously bad."})

	if len(got.Rules) != 1 {
		t.Fatalf("got %d rules, want 1", len(got.Rules))
	}
	if got.Rules[0].Alerts != 2 {
		t.Errorf("alerts = %d, want 2", got.Rules[0].Alerts)
	}
	if got.Rules[0].AlertsPerMs <= 0 {
		t.Error("a rule that fires must report a positive alertsPerMs")
	}
}

// Static findings still come back: measured mode is an addition, not a mode
// switch that hides the audit.
func TestMeasuredKeepsStaticFindings(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Neg.yml": "extends: substitution\nmessage: x\nlevel: error\nignorecase: true\nswap:\n  \"more[^\\\\S\\\\n]*able\": \"abler\"\n",
	}
	out := call(t, system.NewMemFS(), "audit_style", obj{"files": files, "sample": obj{"text": "more able"}})

	var r struct {
		Findings []auditFinding `json:"findings"`
		Measured measuredResult `json:"measured"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Findings) == 0 {
		t.Error("the static findings must survive measured mode")
	}
	if r.Measured.CompileFloorMs <= 0 {
		t.Error("and the measurement must be there too")
	}
}

// Without a sample there is no measurement and no cost.
func TestAuditWithoutSampleDoesNotMeasure(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Cheap.yml": "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - obviously\n",
	}
	out := call(t, system.NewMemFS(), "audit_style", obj{"files": files})

	if strings.Contains(out, "compileFloorMs") {
		t.Errorf("measured mode must be opt-in; got %s", out)
	}
}

// Per-rule times are attributed inside one run, so they must add up to less
// than the run itself -- the property the isolation harness could not offer,
// where every rule paid for the tagger separately.
func TestMeasuredRuleTimesFitInsideTheRun(t *testing.T) {
	files := map[string]string{
		"styles/Acme/One.yml":   "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - obviously\n",
		"styles/Acme/Two.yml":   "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - clearly\n",
		"styles/Acme/Three.yml": "extends: existence\nmessage: x\nlevel: error\nignorecase: true\ntokens:\n  - '[a-z]+ly'\n",
	}
	got := measuredOf(t, files, obj{"text": strings.Repeat("This is obviously and clearly padded. ", 60)})

	var sum float64
	for _, r := range got.Rules {
		sum += r.LintMs
	}
	if sum > got.LintMs {
		t.Errorf("per-rule total %.3f ms exceeds the whole run %.3f ms — the times are not attributed inside it", sum, got.LintMs)
	}
}

// A rule the sample never exercises is reported at 0 ms with a note. Dropping
// it would read as a rule that cost nothing to run.
func TestMeasuredReportsRulesThatNeverRan(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Prose.yml":   "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - obviously\n",
		"styles/Acme/Heading.yml": "extends: existence\nmessage: x\nlevel: error\nscope: heading\ntokens:\n  - obviously\n",
	}
	got := measuredOf(t, files, obj{"text": "This is obviously plain prose with no heading.\n"})

	if got.Idle == 0 {
		t.Fatalf("the heading rule has no heading to run on; got idle=%d rules=%+v", got.Idle, got.Rules)
	}
	var noted bool
	for _, r := range got.Rules {
		if r.Rule == "Acme.Heading" {
			if r.LintMs != 0 {
				t.Errorf("a rule that never ran must read 0 ms; got %v", r.LintMs)
			}
			noted = r.Note != ""
		}
	}
	if !noted {
		t.Error("a rule that never ran must say so rather than look free")
	}
	if !strings.Contains(got.Note, "never ran") {
		t.Errorf("the summary must mention them; got %q", got.Note)
	}
}

// A project's filters, templates and scripts sit under config/ beside its
// styles; they aren't styles, and every style that is one is measured.
func TestStyleOfNamesOnlyStyles(t *testing.T) {
	files := map[string]string{
		"styles/config/filters/Errors.expr":       ".Level == \"error\"\n",
		"styles/config/templates/out.tmpl":        "x\n",
		"styles/Team/Very.yml":                    "extends: existence\nmessage: \"Avoid '%s'.\"\ntokens: [very]\n",
		"styles/Team/Very.test.yml":               "- name: a\n  input: very\n",
		"styles/Acme/Wordy.yml":                   "extends: existence\nmessage: \"Avoid '%s'.\"\ntokens: [wordy]\n",
		"styles/config/vocabularies/A/accept.txt": "Vale\n",
	}
	if got := styleOf(files); got != "Acme, Team" {
		t.Errorf("styleOf = %q, want the two styles", got)
	}
	if _, err := measureStyle(system.NewMemFS(), files, "A very wordy line.\n", "md"); err != nil {
		t.Errorf("measuring a project with a filter and a template: %v", err)
	}
	if got := styleOf(map[string]string{"notes.txt": "x"}); got != "MCP" {
		t.Errorf("styleOf with no rules = %q", got)
	}
}

// A project's styles needn't be under `styles/`: Docker keeps them in `_vale`,
// GitLab in `doc/.vale`. The measured audit used to assume the name and fail.
func TestMeasureStyleUnderAnyStylesPath(t *testing.T) {
	rule := "extends: existence\nmessage: \"Don't use '%s'.\"\nlevel: warning\ntokens:\n  - utilize\n"
	for _, dir := range []string{"styles", "_vale", "doc/.vale", ".github/styles"} {
		files := map[string]string{dir + "/Acme/Plain.yml": rule}
		if got := rulesStylesPath(files); got != dir {
			t.Fatalf("rulesStylesPath(%s/…) = %q", dir, got)
		}
		m, err := measureStyle(system.NewMemFS(), files, "We utilize it.\n", "md")
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if len(m.Rules) != 1 || m.Rules[0].Alerts != 1 {
			t.Fatalf("%s: the rule should have run and found one alert: %+v", dir, m.Rules)
		}
	}
	if got := rulesStylesPath(map[string]string{"Acme/Plain.yml": rule}); got != "." {
		t.Fatalf("rules with no folder before the style: %q", got)
	}
}

// A rule in a subfolder of its style is Style.sub.Rule to the engine; read
// as a style of its own, it stopped the run.
func TestMeasuredNamesRulesInSubfolders(t *testing.T) {
	files := map[string]string{
		"Acme/One.yml":       "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - obviously\n",
		"Acme/Two.yml":       "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - clearly\n",
		"Acme/extra/Sub.yml": "extends: existence\nmessage: x\nlevel: error\ntokens:\n  - wordy\n",
	}
	m, err := measureStyle(system.NewMemFS(), files, "This is obviously wordy.\n", "md")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range m.Rules {
		names = append(names, r.Rule)
		if r.Rule == "Acme.extra.Sub" && r.Alerts != 1 {
			t.Errorf("Acme.extra.Sub: %d alerts, want 1", r.Alerts)
		}
	}
	if !slices.Contains(names, "Acme.extra.Sub") {
		t.Errorf("got %v, want Acme.extra.Sub among them", names)
	}
}

func TestRulesStylesPathWithSubfolders(t *testing.T) {
	files := map[string]string{
		"pkg/styles/Acme/One.yml":     "extends: existence\n",
		"pkg/styles/Acme/a/Two.yml":   "extends: existence\n",
		"pkg/styles/Acme/a/Three.yml": "extends: existence\n",
		"pkg/styles/Acme/b/Four.yml":  "extends: existence\n",
	}
	if got := rulesStylesPath(files); got != "pkg/styles" {
		t.Errorf("got %q, want pkg/styles", got)
	}
}

// A sequence rule's model is read through the configuration's filesystem,
// so a package held in memory loads it.
func TestModelLoadsFromMemory(t *testing.T) {
	files := map[string]string{
		"styles/config/dictionaries/memtest.dict": "zorble\tVB\n",
		"styles/Acme/Verb.yml": "extends: sequence\nmessage: x\nlevel: error\nmodel: memtest\ntokens:\n" +
			"  - pattern: to\n  - tag: VB\n    pattern: zorble\n",
	}
	got, err := alertsForStyle(system.NewMemFS(), files, "", map[string]string{"t.md": "I want to zorble it.\n"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got["t.md"]) != 1 {
		t.Errorf("got %+v, want one alert", got)
	}
}
