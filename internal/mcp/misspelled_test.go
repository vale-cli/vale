package mcp

import (
	"reflect"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func TestMisspelledMessage(t *testing.T) {
	if dictionary() == nil {
		t.Skip("no default dictionary in this build")
	}

	cases := []struct {
		message string
		want    []string
	}{
		{"Did you mean the epxression '%s'?", []string{"epxression (expression?)"}},
		{"This is used occasionaly.", []string{"occasionaly (occasionally?)"}},
		// A quoted term is the subject, not the prose.
		{"Use 'recieve' sparingly; `signifcance` too.", nil},
		// Names, identifiers, and coinages are not spelling claims.
		{"Set leveloffset in AsciiDoc for the funders of kubectl.", nil},
		{"Prefer colocate and datasheets.", nil},
		{"-able vs. -atable.", nil},
		{"Consider using '%s' instead of '%s'.", nil},
	}
	for _, c := range cases {
		if got := misspelledMessage(c.message, nil); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %v, want %v", c.message, got, c.want)
		}
	}
}

// A replacement is chosen on purpose and is often a rare word -- nibling,
// picine -- so one slip from a dictionary word says nothing about it.
func TestAuditLeavesReplacementsAlone(t *testing.T) {
	rule := "extends: substitution\nmessage: \"Use '%s' instead of '%s'.\"\nlevel: error\nswap:\n  niece or nephew: nibling\n  woodpecker-like: picine\n"
	findings := auditFindings(t, map[string]string{"styles/Acme/Kin.yml": rule})
	if hasFindingCheck(findings, "Acme.Kin", checkMisspelledText) {
		t.Errorf("got %+v", findings)
	}
}

// A word in the package's own vocabulary is spelled as meant.
func TestAuditAcceptsVocabularyTerms(t *testing.T) {
	if dictionary() == nil {
		t.Skip("no default dictionary in this build")
	}
	rule := "extends: existence\nmessage: \"Say nibling or picine.\"\nlevel: error\ntokens:\n  - x\n"
	files := map[string]string{"styles/Acme/Kin.yml": rule}

	if !hasFindingCheck(auditFindings(t, files), "Acme.Kin", checkMisspelledText) {
		t.Fatal("expected a finding without a vocabulary")
	}

	files["styles/config/vocabularies/Acme/accept.txt"] = "# kin\nnibling\npic(?:ine|iform)\n"
	if got := auditFindings(t, files); hasFindingCheck(got, "Acme.Kin", checkMisspelledText) {
		t.Errorf("accepted terms must not be flagged; got %+v", got)
	}
}

// A vocab.yml says which words are meant, as an accept.txt does.
func TestAuditAcceptsVocabYAMLTerms(t *testing.T) {
	if dictionary() == nil {
		t.Skip("no default dictionary in this build")
	}
	const rule = "extends: existence\nmessage: \"Say nibling or picine.\"\nlevel: error\ntokens:\n  - x\n"
	const aff = "SET UTF-8\nSFX Z Y 1\nSFX Z 0 ine .\n"

	for name, c := range map[string]struct {
		vocab string
		found bool
	}{
		"literal":    {"accept: [nibling, picine]\n", false},
		"pattern":    {"accept:\n  - nibling\n  - 'pic(?:ine|iform)': {regex: true}\n", false},
		"flags":      {"affix: Acme\naccept:\n  - nibling\n  - pic/Z\n", false},
		"own flags":  {"affix: Acme\naccept:\n  - nibling: nosuggest\n  - pic/*\n", false},
		"one term":   {"accept: [nibling]\n", true},
		"unreadable": {"accept: nibling\n", true},
	} {
		files := map[string]string{
			"styles/Acme/Kin.yml":                       rule,
			"styles/config/dictionaries/Acme.aff":       aff,
			"styles/config/dictionaries/Acme.dic":       "1\npic/Z\n",
			"styles/config/vocabularies/Acme/vocab.yml": c.vocab,
		}
		if got := auditFindings(t, files); hasFindingCheck(got, "Acme.Kin", checkMisspelledText) != c.found {
			t.Errorf("%s: a finding was %t, want %t; got %+v", name, !c.found, c.found, got)
		}
	}
}

// Tokens list misspellings on purpose.
func TestAuditIgnoresMisspelledTokens(t *testing.T) {
	rule := "extends: existence\nmessage: \"Check the spelling of '%s'.\"\nlevel: error\ntokens:\n  - occasionaly\n  - signifcance\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/Typos.yml": rule})
	if hasFindingCheck(findings, "Acme.Typos", checkMisspelledText) {
		t.Errorf("tokens are what the rule looks for; got %+v", findings)
	}
}

// Vale's dictionary is English, so a package in another language is not
// checked against it.
func TestAuditSkipsSpellingInAnotherLanguage(t *testing.T) {
	if dictionary() == nil {
		t.Skip("no default dictionary in this build")
	}
	rule := "extends: existence\nmessage: \"Usa biblioteca en vez de '%s'.\"\nlevel: error\ntokens:\n  - x\n"
	files := map[string]string{"Espanol/styles/Espanol/Terminos.yml": rule}

	if !hasFindingCheck(auditStyle(system.NewMemFS(), files, nil), "Espanol.Terminos", checkMisspelledText) {
		t.Fatal("expected a finding against the English dictionary")
	}

	files["Espanol/.vale.ini"] = "StylesPath = styles\nLang = es\n"
	if got := auditStyle(system.NewMemFS(), files, nil); hasFindingCheck(got, "Espanol.Terminos", checkMisspelledText) {
		t.Errorf("a Spanish package must not be spell-checked in English; got %+v", got)
	}

	files["Espanol/.vale.ini"] = "StylesPath = styles\nLang = en_GB\n"
	if !hasFindingCheck(auditStyle(system.NewMemFS(), files, nil), "Espanol.Terminos", checkMisspelledText) {
		t.Error("an English variant is still checked")
	}
}
