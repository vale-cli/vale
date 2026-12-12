package mcp

import (
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func overlapFinding(t *testing.T, files map[string]string) *auditFinding {
	t.Helper()

	for _, f := range auditFindings(t, files) {
		if f.Check == checkOverlappingRules {
			return &f
		}
	}
	return nil
}

// The reported case: two rules own the same pronoun, so a document draws two
// alerts for one problem. Nothing is dead — both fire — which is what makes
// this different from token shadowing.
func TestCrossRuleOverlapDetected(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Gender.yml": "extends: existence\nmessage: \"Avoid '%s'.\"\nlevel: warning\ntokens:\n  - he\n  - she\n",
		"styles/Acme/Vocab.yml":  "extends: existence\nmessage: \"Avoid '%s'.\"\nlevel: warning\ntokens:\n  - he\n",
	}

	f := overlapFinding(t, files)
	if f == nil {
		t.Fatalf("expected an overlapping-rules finding; got %+v", auditFindings(t, files))
	}
	if !strings.Contains(f.Reason, "Acme.Gender") || !strings.Contains(f.Reason, "Acme.Vocab") {
		t.Errorf("reason should name both rules; got %q", f.Reason)
	}
	if !strings.Contains(f.Reason, "`he`") {
		t.Errorf("reason should name the shared term; got %q", f.Reason)
	}
	if !strings.Contains(f.Reason, "two alerts for one problem") {
		t.Errorf("reason should state the consequence; got %q", f.Reason)
	}
	// It reports the pair rather than nominating a loser — which rule owns the
	// term is a decision, not something the audit can know.
	if !strings.Contains(f.Fix, "which rule owns") {
		t.Errorf("fix should frame it as a decision; got %q", f.Fix)
	}
	if f.Kind != kindCorrectness {
		t.Errorf("kind = %q, want correctness", f.Kind)
	}
}

// Rules covering different terms must stay silent — this is the check most at
// risk of firing on every well-organised package.
func TestCrossRuleNoFalsePositives(t *testing.T) {
	files := map[string]string{ //nolint:gosec // a rule, not a credential
		"styles/Acme/Gender.yml":  "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - he\n  - she\n",
		"styles/Acme/Wordy.yml":   "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n  - really\n",
		"styles/Acme/Passive.yml": "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - was\n",
		// Not enumerable, so it is skipped rather than guessed at.
		"styles/Acme/Fuzzy.yml": "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - '[a-z]+ly'\n",
		// A different check type with its own shape.
		"styles/Acme/Seq.yml": "extends: sequence\nmessage: x\nlevel: warning\ntokens:\n  - pattern: hot water heater\n",
	}

	if f := overlapFinding(t, files); f != nil {
		t.Errorf("false positive: %s", f.Reason)
	}
}

// A rule disabled in the project's config cannot collide with anything, so the
// engine confirmation must suppress the finding.
func TestCrossRuleRespectsConfig(t *testing.T) {
	rules := map[string]string{
		"styles/Acme/Gender.yml": "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - he\n",
		"styles/Acme/Vocab.yml":  "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - he\n",
	}

	// Without a config both are enabled and the overlap is real.
	if f := overlapFinding(t, rules); f == nil {
		t.Fatal("both rules enabled: expected an overlap")
	}

	// With one disabled, they can no longer both fire.
	withConfig := map[string]string{}
	for k, v := range rules {
		withConfig[k] = v
	}
	withConfig[".vale.ini"] = "StylesPath = styles\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = Acme\nAcme.Vocab = NO\n"

	if f := overlapFinding(t, withConfig); f != nil {
		t.Errorf("a disabled rule cannot collide; got %s", f.Reason)
	}
}

// Substitution keys are a term list too, so a swap colliding with an existence
// token is the same defect.
func TestCrossRuleCoversSubstitutionKeys(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Ban.yml":  "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - utilise\n",
		"styles/Acme/Swap.yml": "extends: substitution\nmessage: x\nlevel: warning\nswap:\n  utilise: use\n",
	}
	f := overlapFinding(t, files)
	if f == nil {
		t.Fatalf("expected an overlap between the token and the swap key; got %+v", auditFindings(t, files))
	}
	if !strings.Contains(f.Reason, "utilise") {
		t.Errorf("reason should name the shared term; got %q", f.Reason)
	}
}

// Cross-rule findings are correctness findings, so `checks` must filter them.
func TestCrossRuleHonoursChecksFilter(t *testing.T) {
	files := map[string]string{
		"styles/Acme/A.yml": "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - he\n",
		"styles/Acme/B.yml": "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - he\n",
	}
	for _, f := range auditStyle(system.NewMemFS(), files, []string{"performance"}) {
		if f.Check == checkOverlappingRules {
			t.Errorf("correctness was filtered out but the overlap survived: %s", f.Reason)
		}
	}
}

// Two styles of one package may never be on together, so a term they share
// is not known to draw two alerts.
func TestCrossRuleOverlapAcrossStylesIgnored(t *testing.T) {
	files := map[string]string{
		"styles/HowTo/Why.yml":    "extends: existence\nmessage: \"Avoid '%s'.\"\nlevel: warning\ntokens:\n  - in theory\n",
		"styles/Tutorial/Why.yml": "extends: existence\nmessage: \"Avoid '%s'.\"\nlevel: warning\ntokens:\n  - in theory\n",
	}
	if f := overlapFinding(t, files); f != nil {
		t.Errorf("rules of different styles must not be paired; got %+v", f)
	}
}

// A package keeps its styles one level down. The probe has to find them
// there, or nothing is confirmed and the package reads as clean.
func TestSynthConfigFindsStyles(t *testing.T) {
	for name, c := range map[string]struct {
		paths []string
		want  string
	}{
		"project":  {[]string{"styles/Acme/A.yml", "styles/Acme/B.yml"}, "StylesPath = styles\n"},
		"bare":     {[]string{"Acme/A.yml"}, "StylesPath = .\n"},
		"package":  {[]string{"Pkg/Acme/A.yml", "Pkg/Acme/B.yml"}, "StylesPath = Pkg\n"},
		"with dir": {[]string{"Pkg/styles/Acme/A.yml", "Pkg/styles/Other/B.yml"}, "StylesPath = Pkg/styles\n"},
	} {
		files := map[string]string{}
		for _, p := range c.paths {
			files[p] = "extends: existence\nmessage: x\ntokens:\n  - a\n"
		}
		if got := synthConfig(files); !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: synthConfig = %q, want it to start %q", name, got, c.want)
		}
	}
}

// The probe turns on the two rules alone, so what the package's own config
// needs to load, such as a dependency it names, doesn't hide an overlap.
func TestCrossRuleIgnoresPackageSetup(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Gender.yml": "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - he\n",
		"styles/Acme/Vocab.yml":  "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - he\n",
		".vale.ini":              "StylesPath = styles\nPackages = Missing\n\n[COMMIT_EDITMSG]\nBasedOnStyles = Acme\nView = Commit\n",
	}
	for _, f := range auditStyle(system.NewMemFS(), files, nil) {
		if f.Check == checkOverlappingRules {
			return
		}
	}
	t.Error("expected an overlap")
}

// A rule that won't load is reported, never read as no overlap.
func TestCrossRuleReportsLoadFailure(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Gender.yml": "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - he\n",
		"styles/Acme/Vocab.yml":  "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - he\n  - '(?<'\n",
	}
	for _, f := range auditStyle(system.NewMemFS(), files, []string{"correctness"}) {
		if f.Kind == kindAudit && strings.Contains(f.Reason, "overlap check could not lint") {
			return
		}
	}
	t.Errorf("expected the failure to be reported; got %+v", auditStyle(system.NewMemFS(), files, []string{"correctness"}))
}
