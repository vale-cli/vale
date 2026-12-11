package mcp

// What each check type does, its keys and a starter rule: what scaffold_rule
// builds from.

// entry is one reference item.
type entry struct {
	Name     string `json:"name"`
	Category string `json:"category"`
	Summary  string `json:"summary"`
	Syntax   string `json:"syntax"`
	Example  string `json:"example"`
}

// findEntry is the entry of that name, in any case.
func findEntry(entries []entry, name string) *entry {
	for i := range entries {
		if equalFold(entries[i].Name, name) {
			return &entries[i]
		}
	}
	return nil
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

var checks = []entry{
	{"existence", "Matching", "Flags every occurrence of the listed patterns — the catch-all for banning words or phrases.", "tokens (word-bounded regex) · raw (verbatim regex) · ignorecase · nonword", "extends: existence\nmessage: \"Avoid '%s'.\"\nlevel: warning\ntokens:\n  - very\n  - really"},
	{"substitution", "Matching", "Flags a term and suggests a preferred one via a from→to map.", "swap (pattern → replacement) · ignorecase · nonword", "extends: substitution\nmessage: \"Use '%s' instead.\"\nswap:\n  utilise: use"},
	{"occurrence", "Matching", "Counts matches of one token per scope and flags when the count is over max (or under min).", "token (regex) · max · min · scope", "extends: occurrence\nmessage: \"More than 3 commas.\"\nscope: sentence\ntoken: ','\nmax: 3"},
	{"repetition", "Matching", "Flags immediate repetition of any of the tokens (e.g. \"the the\").", "tokens (regex) · ignorecase · alpha", "extends: repetition\nmessage: \"'%s' is repeated.\"\ntokens:\n  - '[^\\s]+'"},
	{"consistency", "Matching", "Enforces one choice project-wide: once one spelling is used, the paired one is flagged.", "either (A: B pairs) · ignorecase · nonword", "extends: consistency\nmessage: \"Use '%s' consistently.\"\neither:\n  advisor: adviser"},
	{"conditional", "Matching", "Flags \"second\" unless \"first\" has appeared — e.g. an acronym used before it is defined.", "first (regex) · second (regex) · exceptions", "extends: conditional\nmessage: \"'%s' has no definition.\"\nfirst: '\\b([A-Z]{3,5})\\b'\nsecond: '(?:\\b[A-Z][a-z]+ )+\\(([A-Z]{3,5})\\)'"},
	{"capitalization", "Style", "Checks casing against a style ($sentence, $title, $lower, $upper) or a match regex.", "match ($sentence | $title | regex) · style · scope", "extends: capitalization\nmessage: \"'%s' should be sentence case.\"\nscope: heading\nmatch: $sentence"},
	{"readability", "Style", "Scores the whole document with readability metrics and flags when the grade is too high.", "metrics (Flesch-Kincaid, Gunning Fog, …) · grade", "extends: readability\nmessage: \"Grade %s is too high.\"\nmetrics:\n  - Flesch-Kincaid\ngrade: 8"},
	{"spelling", "Style", "Spell-checks against Hunspell dictionaries; point at custom .dic/.aff or ignore lists. split: true checks an identifier's parts.", "dictionaries · dic · aff · ignore · filters · split", "extends: spelling\nmessage: \"Did you mean '%s'?\"\nlevel: error"},
	{"sequence", "Advanced", "Matches an ordered sequence of tokens by text, Penn tag, or universal tag — grammar-style. A token can allow skipped words before it (skip), require repeats (min), invert (negate), or carry the alert alone (target); a negated token at the sentence's edge is satisfied by the boundary.", "tokens (pattern / tag / upos · skip · min · negate · target) · exceptions (regions a match may not begin in) · ignorecase", "extends: sequence\nmessage: \"'%s' is redundant.\"\ntokens:\n  - tag: DT\n  - pattern: hot water heater\n    target: true"},
	{"metric", "Advanced", "Evaluates a formula over document metrics and flags when a condition holds.", "formula (math over metrics) · condition", "extends: metric\nmessage: \"Avg. %s words/sentence.\"\nformula: (words / sentences)\ncondition: '> 25'"},
	{"script", "Advanced", "Runs a Tengo program for fully custom logic — the escape hatch.", "script (Tengo program emitting matches)", "extends: script\nmessage: '%s'\nscript: |\n  text := import(\"text\")\n  // inspect scope, append to matches"},
}
