package mcp

import (
	"fmt"
	"strings"
	"testing"
)

// The compile checks answer a question the rest of the cost model does not:
// what a style costs before it reads a byte. On a short document that is most
// of the wall clock, and it is paid whether or not the rule ever matches.

// A negated class under ignorecase makes regexp2 work out the case orbit of
// nearly the whole rune range. Measured over a 553-rule style, the same guard
// written with a negated class cost 3.6x the compile CPU of the `\s` form.
func TestAuditFlagsNegatedClassUnderIgnorecase(t *testing.T) {
	rule := "extends: substitution\nmessage: x\nlevel: error\nscope: heading\nignorecase: true\nswap:\n  \"more[^\\\\S\\\\n]*able\": \"abler\"\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Neg.yml": rule})
	if !hasFinding(findings, "Acme.Neg", "compile", "negated character class") {
		t.Errorf("a negated class under ignorecase must be flagged; got %+v", findings)
	}
}

// Without ignorecase there are no orbits to compute, so the same class is not
// worth flagging. A check that fires on every negated class would be noise.
func TestAuditIgnoresNegatedClassWithoutIgnorecase(t *testing.T) {
	rule := "extends: substitution\nmessage: x\nlevel: error\nscope: heading\nswap:\n  \"more[^\\\\S\\\\n]*able\": \"abler\"\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Plain.yml": rule})
	if hasFinding(findings, "Acme.Plain", "compile", "negated character class") {
		t.Errorf("case orbits are only computed under ignorecase; got %+v", findings)
	}
}

// A lookaround inside a lookaround is usually a guard for something the outer
// assertion already decides, and the cost repeats once per list entry.
func TestAuditFlagsNestedLookaround(t *testing.T) {
	rule := "extends: substitution\nmessage: x\nlevel: error\nscope: heading\nswap:\n  \"more able(?!(?!\\\\s*\\\\n\\\\s*\\\\n)\\\\s+than\\\\b)\": \"abler\"\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Nested.yml": rule})
	if !hasFinding(findings, "Acme.Nested", "compile", "nested inside another lookaround") {
		t.Errorf("nested lookarounds must be flagged; got %+v", findings)
	}
}

// One lookaround is ordinary; the backtracking check already has an opinion
// about it. The compile check is about nesting only.
func TestAuditIgnoresSingleLookaround(t *testing.T) {
	rule := "extends: substitution\nmessage: x\nlevel: error\nscope: heading\nswap:\n  \"more able(?!\\\\s+than\\\\b)\": \"abler\"\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Flat.yml": rule})
	if hasFinding(findings, "Acme.Flat", "compile", "nested inside another lookaround") {
		t.Errorf("a single lookaround is not nesting; got %+v", findings)
	}
}

// Escaped parens and character classes are not groups. Reading them as groups
// would report nesting in patterns that have none.
func TestNestedLookaroundSkipsEscapesAndClasses(t *testing.T) {
	for _, tt := range []struct {
		name string
		pat  string
		want bool
	}{
		{"escaped paren before a lookaround", `\(foo\)(?=bar)`, false},
		{"lookaround chars inside a class", `[(?=]+(?!x)`, false},
		{"two lookarounds in sequence", `(?=a)(?!b)`, false},
		{"genuinely nested", `(?!(?=a)b)`, true},
		{"nested one level deeper", `(?=x(?:y(?!z)))`, true},
		{"no lookaround at all", `(?:foo|bar)+`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := nestedLookaround(tt.pat); got != tt.want {
				t.Errorf("nestedLookaround(%q) = %v, want %v", tt.pat, got, tt.want)
			}
		})
	}
}

// Rules compile in parallel, one goroutine per file, so a style waits on its
// largest rule rather than on its total.
func TestAuditFlagsCriticalPathRule(t *testing.T) {
	var b strings.Builder
	b.WriteString("extends: substitution\nmessage: x\nlevel: error\nscope: heading\nswap:\n")
	for i := 0; i < 900; i++ {
		fmt.Fprintf(&b, "  \"phrase%s%d\": \"y\"\n", strings.Repeat("x", 20), i)
	}

	findings := auditFindings(t, map[string]string{"styles/Acme/Huge.yml": b.String()})
	if !hasFinding(findings, "Acme.Huge", "compile", "critical path") {
		t.Errorf("a rule large enough to set the floor must be flagged; got %+v", findings)
	}
}

// The threshold is far above bigListThreshold on purpose: a long list is a
// match-cost note, while the critical-path finding is about one rule deciding
// when the whole style is ready. A 60-entry list must not trip it.
func TestAuditKeepsCriticalPathAboveListSize(t *testing.T) {
	var b strings.Builder
	b.WriteString("extends: substitution\nmessage: x\nlevel: error\nscope: heading\nswap:\n")
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&b, "  \"phrase%d\": \"y\"\n", i)
	}

	findings := auditFindings(t, map[string]string{"styles/Acme/List.yml": b.String()})
	if hasFinding(findings, "Acme.List", "compile", "critical path") {
		t.Errorf("a merely long list is a pattern finding, not a critical-path one; got %+v", findings)
	}
	if !hasFinding(findings, "Acme.List", "pattern", "one large alternation") {
		t.Errorf("the list-size finding should still fire; got %+v", findings)
	}
}
