package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func TestAuditStyleFlagsCosts(t *testing.T) {
	fs := system.NewMemFS()
	files := map[string]string{
		// sequence with no literal word → no sentence can be skipped (inherent).
		"styles/Acme/Redundant.yml": "extends: sequence\nmessage: \"redundant\"\ntokens:\n  - tag: DT\n  - tag: NN\n",
		// existence with a nested unbounded repeat → backtracking risk (pattern).
		"styles/Acme/Wordy.yml": "extends: existence\nmessage: \"avoid\"\ntokens:\n  - '(\\w+)+'\n",
	}
	out := call(t, fs, "audit_style", obj{"files": files})

	var r struct {
		Findings []auditFinding `json:"findings"`
		Count    int            `json:"count"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}

	find := func(rule, class string, reasonSubstr string) bool {
		for _, f := range r.Findings {
			if f.Rule == rule && f.CostClass == class && strings.Contains(f.Reason, reasonSubstr) {
				return true
			}
		}
		return false
	}
	if !find("Acme.Redundant", "inherent", "literal word") {
		t.Errorf("expected literal-free sequence finding; got %+v", r.Findings)
	}
	if !find("Acme.Wordy", "pattern", "repeats inside") {
		t.Errorf("expected backtracking finding; got %+v", r.Findings)
	}
	// Inherent findings must sort ahead of pattern ones.
	if len(r.Findings) > 0 && r.Findings[0].CostClass != "inherent" {
		t.Errorf("expected inherent finding first, got %q", r.Findings[0].CostClass)
	}
}
