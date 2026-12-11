package mcp

import (
	"strings"
	"testing"
)

// Running over every block is what a prose rule is *for*, so the scopeless
// finding describes the normal case. One per rule buries everything else: a
// style of eleven ordinary rules reported eleven copies of it, and the two
// findings worth acting on sat underneath.
func TestNoScopeCollapsesToOneFinding(t *testing.T) {
	rule := func(tok string) string {
		return "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - " + tok + "\n"
	}
	findings := auditFindings(t, map[string]string{
		"styles/Acme/One.yml":   rule("utilize"),
		"styles/Acme/Two.yml":   rule("leverage"),
		"styles/Acme/Three.yml": rule("simply"),
	})

	var scoped []auditFinding
	for _, f := range findings {
		if f.CostClass == "scope" {
			scoped = append(scoped, f)
		}
	}
	if len(scoped) != 1 {
		t.Fatalf("got %d scope findings, want 1: %+v", len(scoped), scoped)
	}
	for _, name := range []string{"Acme.One", "Acme.Two", "Acme.Three"} {
		if !strings.Contains(scoped[0].Reason, name) {
			t.Errorf("collapsed finding does not name %s: %q", name, scoped[0].Reason)
		}
	}
}

// Collapsing must not cost the reader the rule name when there is only one.
func TestSingleNoScopeKeepsItsRuleName(t *testing.T) {
	findings := auditFindings(t, map[string]string{
		"styles/Acme/Only.yml": "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - utilize\n",
	})

	for _, f := range findings {
		if f.CostClass == "scope" {
			if f.Rule != "Acme.Only" {
				t.Errorf("rule = %q, want Acme.Only", f.Rule)
			}
			return
		}
	}
	t.Error("the scopeless finding disappeared entirely")
}

// Only the scopeless finding collapses; a rule with other defects keeps them.
func TestCollapseLeavesOtherFindingsAlone(t *testing.T) {
	findings := auditFindings(t, map[string]string{
		"styles/Acme/Wide.yml": "extends: existence\nmessage: x\nlevel: warning\nnonword: true\ntokens:\n  - utilize\n",
	})

	if !hasFinding(findings, "Acme.Wide", "pattern", "nonword") {
		t.Errorf("the nonword finding was lost in the collapse; got %+v", findings)
	}
}
