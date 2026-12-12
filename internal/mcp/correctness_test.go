package mcp

import (
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func TestStraddlingRanges(t *testing.T) {
	cases := []struct {
		pat  string
		want []string
	}{
		// The typo itself: A-z admits [ \ ] ^ _ ` between the alphabets.
		{`[a-zA-z]`, []string{"A-z"}},
		{`[A-z]`, []string{"A-z"}},
		{`\b[A-z]+\b`, []string{"A-z"}},
		{`[B-y]`, []string{"B-y"}},

		// Correct spellings must stay silent.
		{`[A-Za-z]`, nil},
		{`[a-z]`, nil},
		{`[A-Z]`, nil},
		{`(?i)[a-z]+`, nil},

		// Not a character class at all.
		{`\[A-z\]`, nil},
		{`A-z`, nil},

		// A `-` that is a literal, not a range operator.
		{`[-a-z]`, nil},
		{`[a-z-]`, nil},
		{`[\w-]`, nil},

		// A leading `]` is a literal and does not close the class.
		{`[]A-z]`, []string{"A-z"}},
		// Negated classes are still classes.
		{`[^A-z]`, []string{"A-z"}},
	}

	for _, c := range cases {
		got := straddlingRanges(c.pat)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("straddlingRanges(%q) = %v, want %v", c.pat, got, c.want)
		}
	}
}

func TestNoOpGroups(t *testing.T) {
	cases := []struct {
		pat  string
		want []string
	}{
		// The dropped `?`: the group cannot change what the pattern matches.
		{`Apr(?:il)`, []string{"(?:il)"}},
		{`Jun(?:e)`, []string{"(?:e)"}},
		{`Apr(?:il)|Jun(?:e)`, []string{"(?:il)", "(?:e)"}},

		// Doing work — quantified or alternating.
		{`Jan(?:uary)?`, nil},
		{`(?:foo|bar)`, nil},
		{`(?:ab)*`, nil},
		{`(?:ab)+`, nil},
		{`(?:ab){2}`, nil},

		// Inline flags and capturing groups are not non-capturing groups.
		{`(?i)test`, nil},
		{`(foo)`, nil},
		{`(\w+)+`, nil},

		// A group standing on its own is a wrapper, not a dropped `?`.
		{`(?:a(?:b|c))`, nil},
		{`(?:ergo)`, nil},
		{`in (?:vitro) studies`, nil},
		{`(?:un)necessary`, []string{"(?:un)"}},

		// Degenerate input must not panic or claim anything.
		{`(?:`, nil},
		{`(?:)`, nil},
		{`\(?:x\)`, nil},
	}

	for _, c := range cases {
		got := noOpGroups(c.pat)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("noOpGroups(%q) = %v, want %v", c.pat, got, c.want)
		}
	}
}

func TestMaxLiteralRun(t *testing.T) {
	cases := []struct {
		pat  string
		want int
	}{
		{`[a-zA-Z]+\s`, 0}, // matches any word — no literal of its own
		{`\w+\s+\w+`, 0},
		{`.*`, 0},
		{`very`, 4},
		{`\b(foo|bar)\b`, 3},
		{`the [a-z]+ thing`, 6}, // " thing"
		{`ab?`, 1},              // the `b` is optional, so only `a` is guaranteed
	}

	for _, c := range cases {
		if got := maxLiteralRun(c.pat); got != c.want {
			t.Errorf("maxLiteralRun(%q) = %d, want %d", c.pat, got, c.want)
		}
	}
}

// The three smells, end to end through the tool.
func TestAuditReportsCorrectnessSmells(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Range.yml":  "extends: existence\nmessage: x\nscope: sentence\ntokens:\n  - '[a-zA-z]+ Corp'\n",
		"styles/Acme/Months.yml": "extends: existence\nmessage: x\nscope: sentence\ntokens:\n  - 'Jan(?:uary)?'\n  - 'Apr(?:il)'\n",
		"styles/Acme/Units.yml":  "extends: existence\nmessage: x\nscope: sentence\nraw:\n  - '[a-zA-Z]+\\s'\n",
	}
	findings := auditFindings(t, files)

	check := func(rule, check string) *auditFinding {
		for i := range findings {
			if findings[i].Rule == rule && findings[i].Check == check {
				return &findings[i]
			}
		}
		t.Errorf("no %s finding for %s; got %+v", check, rule, findings)
		return nil
	}

	if f := check("Acme.Range", checkStraddlingRange); f != nil {
		if f.Kind != kindCorrectness {
			t.Errorf("kind = %q, want correctness", f.Kind)
		}
		if !strings.Contains(f.Fix, "A-Za-z") {
			t.Errorf("fix should name the correct spelling; got %q", f.Fix)
		}
	}

	// The sibling `Jan(?:uary)?` is evidence the author knows the idiom, so the
	// finding for Apr should say so.
	if f := check("Acme.Months", checkNoOpGroup); f != nil {
		if !strings.Contains(f.Reason, "(?:il)") {
			t.Errorf("reason should name the offending group; got %q", f.Reason)
		}
		if !strings.Contains(f.Reason, "dropped") {
			t.Errorf("sibling evidence should be reported; got %q", f.Reason)
		}
	}

	check("Acme.Units", checkUnboundedRaw)
}

// A rule written correctly must produce no correctness findings at all —
// a linter that cries wolf on good rules is worse than none.
func TestAuditCorrectnessNoFalsePositives(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Clean.yml": "extends: existence\nmessage: x\nscope: sentence\ntokens:\n" +
			"  - '[A-Za-z]+ Corp'\n  - 'Jan(?:uary)?'\n  - '(?:foo|bar) baz'\n  - '(?i)acme'\n",
		"styles/Acme/Swap.yml": "extends: substitution\nmessage: x\nscope: sentence\nswap:\n  'utilise': utilize\n",
		"styles/Acme/Raw.yml":  "extends: existence\nmessage: x\nscope: sentence\nraw:\n  - '\\b(foo|bar)\\b'\n",
	}

	for _, f := range auditFindings(t, files) {
		if f.Kind == kindCorrectness {
			t.Errorf("false positive on %s: [%s] %s", f.Rule, f.Check, f.Reason)
		}
	}
}

// `checks` selects kinds; an unreadable rule is reported whatever it says.
func TestAuditChecksFilter(t *testing.T) {
	files := map[string]string{
		// Straddling range (correctness).
		"styles/Acme/Both.yml": "extends: existence\nmessage: x\ntokens:\n  - '[A-z]+'\n",
		// Nested repeat (performance).
		"styles/Acme/Slow.yml": "extends: existence\nmessage: x\ntokens:\n  - '(\\w+)+'\n",
		"styles/Acme/Bad.yml":  "extends: existence\nmessage: x\ntokens:\n  a: 1\n",
	}

	kinds := func(checks []string) map[string]int {
		out := map[string]int{}
		for _, f := range auditStyle(system.NewMemFS(), files, checks) {
			out[f.Kind]++
		}
		return out
	}

	both := kinds(nil)
	if both[kindPerformance] == 0 || both[kindCorrectness] == 0 {
		t.Errorf("default should run both kinds; got %v", both)
	}

	only := kinds([]string{"correctness"})
	if only[kindPerformance] != 0 {
		t.Errorf("performance findings should be filtered out; got %v", only)
	}
	if only[kindCorrectness] == 0 {
		t.Errorf("correctness findings should survive; got %v", only)
	}
	if only[kindAudit] == 0 {
		t.Errorf("an unreadable rule must be reported whatever checks asks for; got %v", only)
	}
}

// Correctness outranks cost: a wrong rule matters more than a slow one.
func TestAuditCorrectnessSortsAboveCost(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Slow.yml": "extends: spelling\nmessage: x\n",
		"styles/Acme/Wrong.yml": "extends: existence\nmessage: x\nscope: sentence\ntokens:\n" +
			"  - '[A-z]+'\n",
	}

	findings := auditFindings(t, files)
	if len(findings) < 2 {
		t.Fatalf("want findings of both kinds; got %+v", findings)
	}
	if findings[0].Kind != kindCorrectness {
		t.Errorf("correctness should sort first; got %q (%s)", findings[0].Kind, findings[0].Reason)
	}
}

func TestHasQuantifiedGroup(t *testing.T) {
	cases := []struct {
		pat  string
		want bool
	}{
		{`Jan(?:uary)?`, true},
		{`(?:ab)*`, true},
		{`(\w+)+`, true},
		// The corroborating `?` is on an inner group; the outer one has none.
		{`\d{1,2} (?:Jan(?:uary)?|Apr(?:il)) \d{4}`, true},
		{`Apr(?:il)`, false},
		{`(?:foo|bar)`, false},
		{`plain text`, false},
		{`(?:`, false},
	}

	for _, c := range cases {
		if got := hasQuantifiedGroup(c.pat); got != c.want {
			t.Errorf("hasQuantifiedGroup(%q) = %v, want %v", c.pat, got, c.want)
		}
	}
}

// A block's summary is built once and shared, so a readability or metric
// rule adds no cost of its own.
func TestAuditLeavesReadabilityUnflagged(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Grade.yml": "extends: readability\nmessage: x\nmetrics:\n  - Flesch-Kincaid\ngrade: 8\n",
		"styles/Acme/Words.yml": "extends: metric\nmessage: x\nformula: words\ncondition: '> 100'\n",
	}
	for _, f := range auditStyle(system.NewMemFS(), files, []string{"performance"}) {
		if f.CostClass == "inherent" {
			t.Errorf("unexpected inherent cost: %+v", f)
		}
	}
}
