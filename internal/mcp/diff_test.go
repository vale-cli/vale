package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func runDiff(t *testing.T, args obj) ruleDiff {
	t.Helper()

	out := call(t, system.NewMemFS(), "diff_rule", args)
	var d ruleDiff
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return d
}

// The motivating case: adding the dropped `?` to a month name should only ever
// add alerts. A maintainer needs to see that it removes nothing.
func TestDiffRuleAddsOnlyOnFix(t *testing.T) {
	const (
		broken = "extends: existence\nmessage: \"Use 'July 31, 2016' format, not '%s'.\"\nlevel: error\nnonword: true\ntokens:\n  - '\\d{1,2} (?:Jan(?:uary)?|Apr(?:il)) \\d{4}'\n"
		fixed  = "extends: existence\nmessage: \"Use 'July 31, 2016' format, not '%s'.\"\nlevel: error\nnonword: true\ntokens:\n  - '\\d{1,2} (?:Jan(?:uary)?|Apr(?:il)?) \\d{4}'\n"
	)
	corpus := map[string]string{
		"docs/a.md": "Released 1 Apr 2016 and again 2 April 2017.\n",
		"docs/b.md": "Shipped 3 Jan 2016.\n",
		"docs/c.md": "Nothing dated here at all.\n",
	}

	d := runDiff(t, obj{"old_rule": broken, "new_rule": fixed, "corpus": corpus})

	if d.Removed != 0 {
		t.Errorf("a fix that only loosens a pattern must remove nothing; removed %d", d.Removed)
	}
	if d.Added == 0 {
		t.Fatalf("expected the fix to catch dates the broken rule missed; got %+v", d)
	}
	if d.FilesScanned != 3 {
		t.Errorf("FilesScanned = %d, want 3", d.FilesScanned)
	}

	// The added alert must name the text it newly catches.
	var found bool
	for _, f := range d.Files {
		for _, a := range f.Added {
			if strings.Contains(a.Match, "Apr 2016") {
				found = true
			}
			if a.Message == "" || a.Severity == "" {
				t.Errorf("added alert missing message/severity: %+v", a)
			}
		}
	}
	if !found {
		t.Errorf("expected '1 Apr 2016' among the added alerts; got %+v", d.Files)
	}
	if !strings.HasPrefix(d.Summary, "Adds ") {
		t.Errorf("summary should lead with the counts; got %q", d.Summary)
	}
}

// Tightening a rule removes alerts, and the removals are what carry the risk.
func TestDiffRuleReportsRemovals(t *testing.T) {
	const (
		broad  = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n  - really\n"
		narrow = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n"
	)
	corpus := map[string]string{"docs/a.md": "This is very really odd.\n"}

	d := runDiff(t, obj{"old_rule": broad, "new_rule": narrow, "corpus": corpus})
	if d.Removed != 1 || d.Added != 0 {
		t.Fatalf("want 1 removed / 0 added; got %+v", d)
	}
	if len(d.Files) != 1 || len(d.Files[0].Removed) != 1 {
		t.Fatalf("want the removed alert itemised; got %+v", d.Files)
	}
	if got := d.Files[0].Removed[0].Match; got != "really" {
		t.Errorf("removed match = %q, want %q", got, "really")
	}
}

// Rewording an alert changes --output=line output even though the same text
// still matches, so the diff has to surface it rather than call it unchanged.
func TestDiffRuleTreatsMessageAsIdentity(t *testing.T) {
	const (
		before = "extends: existence\nmessage: \"Avoid '%s'.\"\nlevel: warning\ntokens:\n  - very\n"
		after  = "extends: existence\nmessage: \"Consider dropping '%s'.\"\nlevel: warning\ntokens:\n  - very\n"
	)
	corpus := map[string]string{"docs/a.md": "This is very odd.\n"}

	d := runDiff(t, obj{"old_rule": before, "new_rule": after, "corpus": corpus})
	if d.Added != 1 || d.Removed != 1 {
		t.Errorf("a reworded message should read as one removal + one addition; got %+v", d)
	}
}

// An unchanged rule must be provably quiet — the answer a maintainer wants
// before landing a refactor.
func TestDiffRuleNoChange(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n"
	corpus := map[string]string{"a.md": "very odd and very plain\n", "b.md": "nothing\n"}

	d := runDiff(t, obj{"old_rule": rule, "new_rule": rule, "corpus": corpus})
	if d.Added != 0 || d.Removed != 0 || d.FilesAffected != 0 {
		t.Errorf("identical rules must diff to nothing; got %+v", d)
	}
	if !strings.HasPrefix(d.Summary, "No change") {
		t.Errorf("summary = %q, want it to lead with 'No change'", d.Summary)
	}
}

// An empty side means the rule did not exist, which is how a caller measures
// what adding or deleting a rule does.
func TestDiffRuleEmptySideMeansAbsent(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n"
	corpus := map[string]string{"a.md": "very odd\n"}

	if d := runDiff(t, obj{"new_rule": rule, "corpus": corpus}); d.Added != 1 || d.Removed != 0 {
		t.Errorf("adding a rule should be all additions; got %+v", d)
	}
	if d := runDiff(t, obj{"old_rule": rule, "corpus": corpus}); d.Removed != 1 || d.Added != 0 {
		t.Errorf("deleting a rule should be all removals; got %+v", d)
	}
}

// Repeated identical alerts are a multiset, not a set: dropping one of three
// occurrences is one removal.
func TestDiffRuleCountsDuplicates(t *testing.T) {
	const (
		before = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n"
		after  = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - 'very odd'\n"
	)
	corpus := map[string]string{"a.md": "very odd, very plain, very odd\n"}

	d := runDiff(t, obj{"old_rule": before, "new_rule": after, "corpus": corpus})
	if d.Added == 0 && d.Removed == 0 {
		t.Fatalf("expected a difference; got %+v", d)
	}
	total := 0
	for _, f := range d.Files {
		total += len(f.Added) + len(f.Removed)
	}
	if total != d.Added+d.Removed {
		t.Errorf("itemised alerts (%d) should match the counts (%d+%d)", total, d.Added, d.Removed)
	}
}

// A rule that does not compile has to fail loudly, and say which side.
func TestDiffRuleReportsBadRule(t *testing.T) {
	good := "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n"
	bad := "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - '('\n"

	_, err := diffRule(system.NewMemFS(), good, bad, map[string]string{"a.md": "very\n"})
	if err == nil {
		t.Fatal("expected an error for an uncompilable new_rule")
	}
	if !strings.Contains(err.Error(), "new_rule") {
		t.Errorf("error should name the offending side; got %v", err)
	}
}

// "No change" means two opposite things and the summary has to say which.
// This is the dangerous one: the corpus never exercises the edit, so a clean
// result is silence, not safety.
func TestDiffRuleFlagsUnexercisedChange(t *testing.T) {
	const (
		before = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n  - Jan(?:uary)\n"
		after  = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n  - Jan(?:uary)?\n"
	)
	// The corpus exercises `very`, so the rule fires — but nothing in it goes
	// near the month token that actually changed.
	corpus := map[string]string{
		"a.md": "This is very good.\n",
		"b.md": "Nothing dated here.\n",
	}

	d := runDiff(t, obj{"old_rule": before, "new_rule": after, "corpus": corpus})
	if d.Added != 0 || d.Removed != 0 {
		t.Fatalf("expected no alert difference; got %+v", d)
	}
	if d.Coverage != coverageUnexercised {
		t.Errorf("coverage = %q, want %q", d.Coverage, coverageUnexercised)
	}
	if !strings.Contains(d.Summary, "cannot tell you the edit is safe") {
		t.Errorf("summary must not read as a clean bill of health; got %q", d.Summary)
	}
	if !strings.Contains(d.CoverageNote, "differ between the two versions") {
		t.Errorf("note should say the changed pattern went untouched; got %q", d.CoverageNote)
	}
}

// The other unexercised shape: the rule never fires at all.
func TestDiffRuleFlagsSilentRule(t *testing.T) {
	const (
		before = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - zzzz\n"
		after  = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - zzzy\n"
	)
	corpus := map[string]string{"a.md": "Nothing matches here.\n"}

	d := runDiff(t, obj{"old_rule": before, "new_rule": after, "corpus": corpus})
	if d.Coverage != coverageUnexercised {
		t.Errorf("coverage = %q, want %q", d.Coverage, coverageUnexercised)
	}
	if !strings.Contains(d.CoverageNote, "neither version") {
		t.Errorf("note should say the rule is silent throughout; got %q", d.CoverageNote)
	}
}

// A no-change result where the corpus DOES hit the changed pattern is the
// genuinely reassuring one, and should say so affirmatively.
func TestDiffRuleConfirmsExercisedNoChange(t *testing.T) {
	// Reordering tokens changes the rule text but not what it matches.
	const (
		before = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n  - really\n"
		after  = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - really\n  - very\n"
	)
	corpus := map[string]string{"a.md": "This is very really odd.\n"}

	d := runDiff(t, obj{"old_rule": before, "new_rule": after, "corpus": corpus})
	if d.Added != 0 || d.Removed != 0 {
		t.Fatalf("reordering tokens should not change alerts; got %+v", d)
	}
	if d.Coverage != coverageExercised {
		t.Errorf("coverage = %q, want %q", d.Coverage, coverageExercised)
	}
	if !strings.Contains(d.Summary, "does exercise") {
		t.Errorf("summary should affirm the corpus covered it; got %q", d.Summary)
	}
}

// A real difference is self-evidently exercised — the diff is the proof.
func TestDiffRuleChangeIsSelfEvidentlyExercised(t *testing.T) {
	const (
		before = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n"
		after  = "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - very\n  - really\n"
	)
	d := runDiff(t, obj{"old_rule": before, "new_rule": after,
		"corpus": map[string]string{"a.md": "very really\n"}})

	if d.Added == 0 {
		t.Fatalf("expected additions; got %+v", d)
	}
	if d.Coverage != coverageExercised {
		t.Errorf("coverage = %q, want %q", d.Coverage, coverageExercised)
	}
}
