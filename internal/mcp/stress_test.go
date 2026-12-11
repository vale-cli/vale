package mcp

import (
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func stress(t *testing.T, rule string) []stressFinding {
	t.Helper()
	fired, probed, err := stressRule(system.NewMemFS(), rule, "md", nil)
	if err != nil {
		t.Fatal(err)
	}
	if probed == 0 {
		t.Fatal("no probes were generated")
	}
	return fired
}

func firedKinds(fired []stressFinding) map[string]bool {
	kinds := map[string]bool{}
	for _, f := range fired {
		kinds[f.Kind] = true
	}
	return kinds
}

// The case this tool exists for. `\b[1-9]\b` passed its own avoid/prefer
// examples and still fired on "1.2.3" and "section 2.1" — the rule and the
// examples shared a blind spot, so the example check confirmed it instead of
// catching it. These probes come from the rule, not the author.
func TestStressCatchesTheNumbersFalsePositives(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: suggestion\nnonword: true\ntokens:\n  - '\\b[1-9]\\b'\n"

	kinds := firedKinds(stress(t, rule))
	for _, want := range []string{"version", "section"} {
		if !kinds[want] {
			t.Errorf("did not flag the %s probe; got %v", want, kinds)
		}
	}
}

// Repairing the pattern must clear the probes it was repaired for. It does not
// clear every probe: "Requires release 4 or later." still fires, because the
// fix enumerates version keywords and "release" is not among them. That is the
// tool working — it found a gap the author had not closed, in a rule that had
// already passed its examples twice.
func TestStressClearsTheProbesTheFixWasFor(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: suggestion\nnonword: true\ntokens:\n  - '(?<![\\w.\\-])(?<!\\bversion )(?<!\\bsection )(?<!\\bstep )[1-9](?![\\w.\\-])(?! ?[ap]\\.m\\.)'\n"

	for _, f := range stress(t, rule) {
		for _, cleared := range []string{"version 1.2.3", "section 2.1", "3 p.m.", "1. First step"} {
			if strings.Contains(f.Text, cleared) {
				t.Errorf("the fix did not clear %q: %+v", cleared, f)
			}
		}
	}
}

// nonword drops word boundaries, so the token matches inside longer words. That
// is exactly the surprise the probe should surface.
func TestStressCatchesMatchesInsideWords(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: warning\nnonword: true\ntokens:\n  - just\n"

	if !firedKinds(stress(t, rule))["inside-word"] {
		t.Error("a nonword rule matching inside a longer word was not flagged")
	}
}

// The same rule word-bounded is the ordinary case and must stay quiet, or every
// well-written rule reports findings and the tool is ignored.
func TestStressIsQuietOnAWordBoundedRule(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - just\n"

	if fired := stress(t, rule); len(fired) > 0 {
		t.Errorf("a plain word-bounded rule produced findings: %+v", fired)
	}
}

// swap keys are match targets too, so a substitution gets probed like tokens do.
func TestStressProbesSubstitutionKeys(t *testing.T) {
	rule := "extends: substitution\nmessage: x\nlevel: warning\nnonword: true\nswap:\n  utilize: use\n"

	if fired := stress(t, rule); len(fired) == 0 {
		t.Error("a nonword substitution produced no findings")
	}
}

// A rule built only from regex has no literal to embed, so probes come from
// `extra` instead of silently reporting a clean result.
func TestStressReportsNoProbesRatherThanFalseConfidence(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: warning\ntokens:\n  - '[A-Z]{3,}'\n"

	_, probed, err := stressRule(system.NewMemFS(), rule, "md", nil)
	if err != nil {
		t.Fatal(err)
	}
	if probed != 0 {
		t.Errorf("probed = %d, want 0 — a pure-regex rule has no literal to build from", probed)
	}

	fired, probed, err := stressRule(system.NewMemFS(), rule, "md", []string{"Read the FAQ page."})
	if err != nil {
		t.Fatal(err)
	}
	if probed != 1 || len(fired) != 1 {
		t.Errorf("probed=%d fired=%d, want 1 and 1 from the supplied text", probed, len(fired))
	}
}

// Findings have to say what fired and why, or the caller cannot judge them.
func TestStressFindingsExplainThemselves(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: warning\nnonword: true\ntokens:\n  - just\n"

	for _, f := range stress(t, rule) {
		if f.Why == "" || f.Text == "" || f.Kind == "" {
			t.Errorf("incomplete finding: %+v", f)
		}
		if !strings.Contains(f.Text, "just") {
			t.Errorf("probe does not contain the token: %q", f.Text)
		}
	}
}
