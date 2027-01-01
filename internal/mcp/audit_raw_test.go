package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func auditFindings(t *testing.T, files map[string]string) []auditFinding {
	t.Helper()

	out := call(t, system.NewMemFS(), "audit_style", obj{"files": files})
	var r struct {
		Findings []auditFinding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	return r.Findings
}

func hasFinding(findings []auditFinding, rule, class, reasonSubstr string) bool {
	for _, f := range findings {
		if f.Rule == rule && f.CostClass == class && strings.Contains(f.Reason, reasonSubstr) {
			return true
		}
	}
	return false
}

// Vale declares `raw` as []string (internal/check/existence.go). ruleShape had
// it as bool, so yaml.Unmarshal type-errored on every rule that used it and
// auditRule dropped the rule entirely -- reporting nothing for a rule nobody
// audited. A rule using raw must be audited like any other.
func TestAuditReadsRawRules(t *testing.T) {
	// A nested repeat in raw: the audit flags those, so a rule that is
	// actually being read cannot come back clean here.
	withRaw := "extends: existence\nmessage: x\nlevel: error\nscope: sentence\nraw:\n  - '(\\w+)+bar'\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Raw.yml": withRaw})
	if len(findings) == 0 {
		t.Fatalf("a rule using raw: was skipped entirely; expected it to be audited")
	}
	if !hasFinding(findings, "Acme.Raw", "pattern", "repeats inside") {
		t.Errorf("raw entries are regex and must be scanned for backtracking; got %+v", findings)
	}
	for _, f := range findings {
		if f.CostClass == "unreadable" {
			t.Errorf("a valid raw rule must parse cleanly; got %q", f.Reason)
		}
	}
}

// Vale reads a list written as one value as a list of one, so the audit
// does too: the rule is read, and checked like any other.
func TestAuditReadsAListWrittenAsOneValue(t *testing.T) {
	for _, tc := range []struct{ rule, check string }{
		{"extends: existence\nmessage: x\nscope: list\nraw: '[,;]$'\n", ""},
		{"extends: existence\nmessage: x\nnonword: true\ntokens: threat\n", "unbounded-nonword"},
	} {
		findings := auditFindings(t, map[string]string{"styles/Acme/One.yml": tc.rule})
		for _, f := range findings {
			if f.CostClass == "unreadable" {
				t.Errorf("a single value must parse cleanly; got %q", f.Reason)
			}
		}
		if tc.check != "" && !hasCheck(findings, tc.check) {
			t.Errorf("expected %s on the one token; got %+v", tc.check, findings)
		}
	}
}

// A rule the audit cannot read has to say so. Returning no findings reads as
// "clean", which is how the raw drift stayed invisible.
func TestAuditReportsUnreadableRule(t *testing.T) {
	// `tokens` as a mapping is not a shape ruleShape can decode.
	broken := "extends: existence\nmessage: x\ntokens:\n  a: 1\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Broken.yml": broken})
	if !hasFinding(findings, "Acme.Broken", "unreadable", "did not fully parse") {
		t.Fatalf("expected an unreadable finding; got %+v", findings)
	}
	if findings[0].CostClass != "unreadable" {
		t.Errorf("unreadable findings must sort first, got %q", findings[0].CostClass)
	}
}

// A type error still populates the fields that did decode, so the audit should
// report what it can rather than throwing the rule away.
func TestAuditContinuesAfterTypeError(t *testing.T) {
	// `nonword` is the wrong type; the tokens still decode, and a sequence
	// with no literal word is an inherent cost.
	partial := "extends: sequence\nmessage: x\nnonword: [1, 2]\ntokens:\n  - tag: NN\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Partial.yml": partial})
	if !hasFinding(findings, "Acme.Partial", "unreadable", "did not fully parse") {
		t.Errorf("expected the parse problem to be reported; got %+v", findings)
	}
	if !hasFinding(findings, "Acme.Partial", "inherent", "literal word") {
		t.Errorf("expected the audit to continue on the fields that decoded; got %+v", findings)
	}
}

// A scope costs what its blocks cost: sentence and paragraph splitting is
// shared by the run, and a rule reads only the blocks in its scope.
func TestAuditLeavesScopesUnflagged(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Sent.yml":  "extends: existence\nmessage: x\nscope: sentence\ntokens:\n  - very\n",
		"styles/Acme/Para.yml":  "extends: existence\nmessage: x\nscope: paragraph\ntokens:\n  - quite\n",
		"styles/Acme/Raw.yml":   "extends: existence\nmessage: x\nscope: raw\ntokens:\n  - '<br>'\n",
		"styles/Acme/None.yml":  "extends: existence\nmessage: x\ntokens:\n  - rather\n",
		"styles/Acme/Seq.yml":   "extends: sequence\nmessage: x\ntokens:\n  - pattern: hot water heater\n",
		"styles/Acme/Spell.yml": "extends: spelling\nmessage: x\n",
		"styles/Acme/Run.yml":   "extends: script\nmessage: x\nscript: |\n  matches := []\n",
	}
	for _, f := range auditStyle(nil, files, []string{"performance"}) {
		t.Errorf("unexpected: %+v", f)
	}
}

// A sequence rule with no literal word can't skip a sentence.
func TestAuditFlagsLiteralFreeSequence(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Tags.yml":   "extends: sequence\nmessage: x\ntokens:\n  - tag: DT\n  - tag: NN\n",
		"styles/Acme/Mixed.yml":  "extends: sequence\nmessage: x\ntokens:\n  - tag: DT\n  - pattern: heater\n",
		"styles/Acme/Negate.yml": "extends: sequence\nmessage: x\ntokens:\n  - tag: DT\n  - pattern: heater\n    negate: true\n",
	}
	got := map[string]bool{}
	for _, f := range auditStyle(nil, files, []string{"performance"}) {
		got[f.Rule] = true
		for _, r := range f.Rules {
			got[r] = true
		}
	}
	if !got["Acme.Tags"] || !got["Acme.Negate"] || got["Acme.Mixed"] {
		t.Errorf("got %v, want Acme.Tags and Acme.Negate only", got)
	}
}

// The advice for an unscoped rule must not send the reader to a scope that
// costs more than the default they already have.
func TestAuditUnscopedAdviceAvoidsSubDocumentScopes(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Bare.yml": "extends: existence\nmessage: x\ntokens:\n  - very\n",
	}
	for _, f := range auditFindings(t, files) {
		if f.CostClass != "scope" {
			continue
		}
		if !strings.Contains(f.Fix, "heading") {
			t.Errorf("advice should name filtering scopes; got %q", f.Fix)
		}
		if !strings.Contains(f.Fix, "Not sentence or paragraph") {
			t.Errorf("advice must warn off subdividing scopes; got %q", f.Fix)
		}
	}
}

func hasCheck(findings []auditFinding, check string) bool {
	for _, f := range findings {
		if f.Check == check {
			return true
		}
	}
	return false
}
