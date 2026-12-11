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
	// A lookaround in raw: the audit flags lookarounds, so a rule that is
	// actually being read cannot come back clean here.
	withRaw := "extends: existence\nmessage: x\nlevel: error\nscope: sentence\nraw:\n  - '(?=foo)bar'\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Raw.yml": withRaw})
	if len(findings) == 0 {
		t.Fatalf("a rule using raw: was skipped entirely; expected it to be audited")
	}
	if !hasFinding(findings, "Acme.Raw", "pattern", "backtrack") {
		t.Errorf("raw entries are regex and must be scanned for backtracking; got %+v", findings)
	}
	if !hasFinding(findings, "Acme.Raw", "scope", "raw scope") {
		t.Errorf("the raw-scope heuristic must fire for a list-valued raw; got %+v", findings)
	}
	for _, f := range findings {
		if f.CostClass == "unreadable" {
			t.Errorf("a valid raw rule must parse cleanly; got %q", f.Reason)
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
	// `nonword` is the wrong type; `extends: spelling` still decodes, and
	// spelling carries an unconditional inherent finding.
	partial := "extends: spelling\nmessage: x\nnonword: [1, 2]\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Partial.yml": partial})
	if !hasFinding(findings, "Acme.Partial", "unreadable", "did not fully parse") {
		t.Errorf("expected the parse problem to be reported; got %+v", findings)
	}
	if !hasFinding(findings, "Acme.Partial", "inherent", "dictionary") {
		t.Errorf("expected the audit to continue on the fields that decoded; got %+v", findings)
	}
}

// A narrower scope is not automatically a cheaper one. `sentence` and
// `paragraph` subdivide the same text and switch on a global NLP pass, so the
// audit has to flag them rather than recommend them.
func TestAuditFlagsSubDocumentScopes(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Sent.yml": "extends: existence\nmessage: x\nscope: sentence\ntokens:\n  - very\n",
		"styles/Acme/Para.yml": "extends: existence\nmessage: x\nscope: paragraph\ntokens:\n  - very\n",
		"styles/Acme/Head.yml": "extends: existence\nmessage: x\nscope: heading\ntokens:\n  - very\n",
		// No `tag:` tokens, so the POS finding does not apply -- but sequence
		// is forced to sentence scope regardless, so segmentation still does.
		"styles/Acme/Seq.yml": "extends: sequence\nmessage: x\ntokens:\n  - pattern: hot water heater\n",
	}
	findings := auditFindings(t, files)

	if !hasFinding(findings, "Acme.Sent", "inherent", "punkt") {
		t.Errorf("sentence scope should be flagged as an inherent cost; got %+v", findings)
	}
	if !hasFinding(findings, "Acme.Para", "inherent", "splits every block") {
		t.Errorf("paragraph scope should be flagged; got %+v", findings)
	}
	if !hasFinding(findings, "Acme.Seq", "inherent", "forced to sentence scope") {
		t.Errorf("a pattern-only sequence still segments; got %+v", findings)
	}

	// A scope that genuinely filters must not be flagged as a cost.
	for _, f := range findings {
		if f.Rule == "Acme.Head" && f.CostClass == "inherent" {
			t.Errorf("heading scope filters and should not be an inherent cost: %s", f.Reason)
		}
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
