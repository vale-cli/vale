package mcp

import "testing"

// `nonword: true` is all-or-nothing: one token needing it turns Vale's word
// boundaries off for the whole rule, and the tokens that did not need them then
// match inside longer words. Two rules in the Harper port flagged the very word
// they tell the writer to use -- `threat` within `threaten`, `of` within `off`.
func TestAuditFlagsUnboundedNonwordToken(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: error\nscope: heading\nnonword: true\ntokens:\n  - \"(?<=\\\\b(?:will|would)\\\\s+)(?:threat)\"\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Threat.yml": rule})
	if !hasFindingCheck(findings, "Acme.Threat", checkUnboundedNonword) {
		t.Errorf("a nonword rule ending on a word must be flagged; got %+v", findings)
	}
}

// The same pattern with its boundary supplied is fine, and so is one whose
// closing group asserts what follows.
func TestAuditAcceptsBoundedNonwordTokens(t *testing.T) {
	for name, tok := range map[string]string{
		"explicit boundary":   "(?<=\\\\b(?:will)\\\\s+)(?:threat)\\\\b",
		"trailing lookahead":  "(?:better)\\\\s+(?:of)(?=\\\\s+(?:with)\\\\b)",
		"ends on punctuation": "(?:e\\\\.g\\\\.)",
	} {
		t.Run(name, func(t *testing.T) {
			rule := "extends: existence\nmessage: x\nlevel: error\nscope: heading\nnonword: true\ntokens:\n  - \"" + tok + "\"\n"
			findings := auditFindings(t, map[string]string{"styles/Acme/Bounded.yml": rule})
			if hasFindingCheck(findings, "Acme.Bounded", checkUnboundedNonword) {
				t.Errorf("%s needs no boundary finding; got %+v", name, findings)
			}
		})
	}
}

// Without nonword, Vale supplies the boundaries and there is nothing to say.
func TestAuditIgnoresWordTokensWithoutNonword(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: error\nscope: heading\ntokens:\n  - threat\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Plain.yml": rule})
	if hasFindingCheck(findings, "Acme.Plain", checkUnboundedNonword) {
		t.Errorf("Vale bounds these itself; got %+v", findings)
	}
}

// `\s+` between two words matches a blank line too, and a plain-text file is
// one block to Vale -- so the match can join two paragraphs.
func TestAuditFlagsCrossBlockGap(t *testing.T) {
	rule := "extends: substitution\nmessage: x\nlevel: error\nscope: heading\nswap:\n  \"to\\\\s+they\": \"to them\"\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Gap.yml": rule})
	if !hasFindingCheck(findings, "Acme.Gap", checkCrossBlockGap) {
		t.Errorf("an unguarded gap between words must be flagged; got %+v", findings)
	}
}

// The guarded form is the fix the finding recommends, so it must not fire.
func TestAuditAcceptsGuardedGap(t *testing.T) {
	rule := "extends: substitution\nmessage: x\nlevel: error\nscope: heading\nswap:\n  \"to(?!\\\\s*\\\\n\\\\s*\\\\n)\\\\s+they\": \"to them\"\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Guarded.yml": rule})
	if hasFindingCheck(findings, "Acme.Guarded", checkCrossBlockGap) {
		t.Errorf("the guarded gap is the recommended form; got %+v", findings)
	}
}

func hasFindingCheck(findings []auditFinding, rule, check string) bool {
	for _, f := range findings {
		if f.Rule == rule && f.Check == check {
			return true
		}
	}
	return false
}
