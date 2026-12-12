package mcp

import (
	"fmt"
	"strings"
	"testing"
)

func hugeSwap(name string, entries int, ignorecase bool) map[string]string {
	var b strings.Builder
	b.WriteString("extends: substitution\nmessage: x\nlevel: error\n")
	if ignorecase {
		b.WriteString("ignorecase: true\n")
	}
	b.WriteString("swap:\n")
	for i := 0; i < entries; i++ {
		fmt.Fprintf(&b, "  \"phrase%s%d\": \"y\"\n", strings.Repeat("x", 20), i)
	}
	return map[string]string{"styles/Acme/" + name + ".yml": b.String()}
}

// Rules compile in parallel, one per file, so a style waits on its largest
// rule rather than on its total.
func TestAuditFlagsCriticalPathRule(t *testing.T) {
	findings := auditFindings(t, hugeSwap("Huge", 4000, false))
	if !hasFinding(findings, "Acme.Huge", "compile", "takes to start") {
		t.Errorf("a rule large enough to set the floor must be flagged; got %+v", findings)
	}
}

// Case folding makes the same patterns about five times as slow to compile.
func TestAuditLowersCriticalPathUnderIgnorecase(t *testing.T) {
	if f := auditFindings(t, hugeSwap("Mid", 900, false)); hasFinding(f, "Acme.Mid", "compile", "takes to start") {
		t.Errorf("27KB compiles in a few milliseconds; got %+v", f)
	}
	if f := auditFindings(t, hugeSwap("Mid", 900, true)); !hasFinding(f, "Acme.Mid", "compile", "takes to start") {
		t.Errorf("27KB under ignorecase should be flagged; got %+v", f)
	}
}

// A long list costs no more than the same entries split across rules.
func TestAuditLeavesLongListsAlone(t *testing.T) {
	findings := auditFindings(t, hugeSwap("List", 60, true))
	for _, f := range findings {
		if f.Kind == kindPerformance {
			t.Errorf("unexpected: %+v", f)
		}
	}
}

func TestNestedRepeat(t *testing.T) {
	for pat, want := range map[string]bool{
		`(\w+)+`:                               true,
		`(?:a*)*b`:                             true,
		`^[A-Z](?:\S*\s+){3,}\S*$`:             true,
		`(?:[a-z]+){2,}`:                       true,
		`(?:\.\d+)?`:                           false,
		`(?:an?\s+|the\s+)?`:                   false,
		`\b[A-Z]{4,}(?:\s+[A-Z]{4,}){2,}\b`:    false,
		`\b[A-Z][A-Z0-9]{2,}(?:_[A-Z0-9]+)+\b`: false,
		`([A-Z]+[a-z]+){2,}`:                   false,
		`(?:[^\n]+\n)*`:                        false,
		`(?=\w+)+`:                             false,
		`\(\w+\)+`:                             false,
		`[(\w+)]+`:                             false,
	} {
		if got := nestedRepeat(pat); got != want {
			t.Errorf("%s: got %v, want %v", pat, got, want)
		}
	}
}
