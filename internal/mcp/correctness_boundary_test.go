package mcp

import (
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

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

// Whitespace, a boundary, punctuation, and a class each end a pattern
// without ending it on a word, and a branch that is closed does not open
// the group it is in.
func TestEndsOpen(t *testing.T) {
	for pat, want := range map[string]bool{
		`threat`:                            true,
		`(?:of|off)`:                        true,
		`a\w`:                               true,
		`\d{1,2}[AP]M`:                      true,
		`\t`:                                false,
		` _actually_`:                       false,
		`[^\n]\z`:                           false,
		`^[ \t]*>[ \t]{2,}\S`:               false,
		`\s[—–]\s`:                          false,
		`Fig\.?\s+\d`:                       false,
		`(?:\]\(|<a\s)`:                     false,
		`^(?:package\s+\w+|This package\b)`: false,
		`\b\d+s\b(?<!\b(?:19|20)\d\ds\b)`:   false,
		`threat(?=\s)`:                      false,
	} {
		if got := endsOpen(pat); got != want {
			t.Errorf("endsOpen(%q) = %v, want %v", pat, got, want)
		}
	}
}

// `raw` gets no boundaries from Vale, so `nonword` takes none away from it,
// and `first: true` on a consistency rule is a setting, not a pattern.
func TestAuditIgnoresNonwordWithoutTokens(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Raw.yml":   "extends: existence\nmessage: x\nlevel: error\nscope: heading\nnonword: true\nraw:\n  - '^(?!Added$)'\n  - 'word'\n",
		"styles/Acme/First.yml": "extends: consistency\nmessage: x\nlevel: error\nscope: heading\nnonword: true\nfirst: true\neither:\n  '^#': '^='\n",
	}
	findings := auditFindings(t, files)
	for _, rule := range []string{"Acme.Raw", "Acme.First"} {
		if hasFindingCheck(findings, rule, checkUnboundedNonword) {
			t.Errorf("%s has no token with a boundary to lose; got %+v", rule, findings)
		}
	}
}

// `raw` entries are one pattern. A fragment has no text of its own because
// its neighbors carry it, and a rule about a class of text or a kind of
// block is not a pattern left too wide.
func TestAuditJudgesRawAsOnePattern(t *testing.T) {
	files := map[string]string{
		"styles/Acme/Joined.yml":  "extends: existence\nmessage: x\nlevel: error\nscope: raw\nraw:\n  - '(?m)(?<=^##[ \\t]+)'\n  - '[vV]\\d+\\.\\d+'\n  - '(?=[\\]\\s]|$)'\n",
		"styles/Acme/Upper.yml":   "extends: existence\nmessage: x\nlevel: error\nscope: sentence\nraw:\n  - '[A-Z]+'\n",
		"styles/Acme/Image.yml":   "extends: existence\nmessage: x\nlevel: error\nscope: raw\nraw:\n  - '!\\[\\s*\\]\\('\n",
		"styles/Acme/Deep.yml":    "extends: existence\nmessage: x\nlevel: error\nscope: heading.h5\nraw:\n  - '.+'\n",
		"styles/Acme/AnyWord.yml": "extends: existence\nmessage: x\nlevel: error\nscope: sentence\nraw:\n  - '.+'\n",
	}
	findings := auditFindings(t, files)
	for _, rule := range []string{"Acme.Joined", "Acme.Upper", "Acme.Image", "Acme.Deep"} {
		if hasFindingCheck(findings, rule, checkUnboundedRaw) {
			t.Errorf("%s is not too wide; got %+v", rule, findings)
		}
	}
	if !hasFindingCheck(findings, "Acme.AnyWord", checkUnboundedRaw) {
		t.Errorf("a pattern that matches any word in prose must be flagged; got %+v", findings)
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

// `\s+` between two words matches a blank line too, and a Vale before 3.32.0
// reads a plain-text file as one block -- so the match can join two
// paragraphs there. Since then it can't, which makes it an upgrade.
func TestAuditFlagsCrossBlockGap(t *testing.T) {
	rule := "extends: substitution\nmessage: x\nlevel: error\nscope: heading\nswap:\n  \"to\\\\s+they\": \"to them\"\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Gap.yml": rule})
	found := false
	for _, f := range findings {
		if f.Rule == "Acme.Gap" && f.Check == checkCrossBlockGap {
			found = true
			if f.Kind != kindUpgrade || f.Since != paragraphScoping {
				t.Errorf("want an upgrade since %s; got %+v", paragraphScoping, f)
			}
		}
	}
	if !found {
		t.Errorf("an unguarded gap between words must be flagged; got %+v", findings)
	}
}

// A package whose floor already reads plain text by paragraph gains nothing.
func TestAuditDropsCrossBlockGapAtFloor(t *testing.T) {
	rule := "extends: substitution\nmessage: x\nlevel: error\nscope: heading\nswap:\n  \"to\\\\s+they\": \"to them\"\n"
	files := map[string]string{"styles/Acme/Gap.yml": rule}

	files["meta.json"] = `{"vale_version": ">=3.31.0"}`
	if !hasFindingCheck(auditStyle(system.NewMemFS(), files, nil), "Acme.Gap", checkCrossBlockGap) {
		t.Error("a floor below 3.32.0 still gains from the upgrade")
	}

	files["meta.json"] = `{"vale_version": ">=3.32.0"}`
	if got := auditStyle(system.NewMemFS(), files, nil); hasFindingCheck(got, "Acme.Gap", checkCrossBlockGap) {
		t.Errorf("a floor of 3.32.0 has nothing to gain; got %+v", got)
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

// A `raw` scope takes the file whole on purpose.
func TestAuditAcceptsRawScopedGap(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: error\nscope: raw\ntokens:\n  - \"to\\\\s+they\"\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Whole.yml": rule})
	if hasFindingCheck(findings, "Acme.Whole", checkCrossBlockGap) {
		t.Errorf("a raw-scoped rule spans the file by design; got %+v", findings)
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
