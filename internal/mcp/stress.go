package mcp

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/vale-cli/vale/v3/internal/system"
	"gopkg.in/yaml.v2"
)

// Stress-testing a rule with inputs it should ignore.
//
// avoid/prefer examples verify a rule against the cases the author thought to
// write down, so a blind spot shared by the rule and its examples survives the
// check: a `\b[1-9]\b` rule passed its own examples while firing on "1.2.3",
// because nothing in the example set had a version number in it. These probes
// come from the rule's own tokens instead, so they cover the contexts an author
// tends not to think of rather than the ones they did.
//
// A probe that fires is a candidate, not a verdict. Some rules mean to match
// inside words, and a token can legitimately appear in a URL. The tool reports
// what fired and why it is suspicious; the judgment stays with the caller.

// metaRe reports whether a token is a regex rather than a plain literal. Probes
// are built by embedding a token in surrounding text, which only makes sense
// for something that matches itself.
var metaRe = regexp.MustCompile(`[\\\[\](){}.*+?^$|]`)

// probe is one generated input plus why it is worth trying.
type probe struct {
	Kind string
	Text string
	Why  string
}

// stressFinding is a probe the rule fired on.
type stressFinding struct {
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Match string `json:"match"`
	Why   string `json:"why"`
}

// literalTokens pulls the plain-literal match targets out of a rule: `tokens`
// entries, and the keys of `swap`/`either`. Regex entries are skipped.
func literalTokens(r ruleShape) []string {
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !metaRe.MatchString(s) {
			seen[s] = true
		}
	}
	for _, t := range r.Tokens {
		if s, ok := t.(string); ok {
			add(s)
		}
	}
	for k := range r.Swap {
		add(k)
	}
	for k := range r.Either {
		add(k)
	}
	add(r.Token)

	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// probesFor builds the near-miss inputs for one token.
func probesFor(tok string) []probe {
	// Only single words can be embedded in a longer word; a multi-word token
	// glued to a neighbor is not a case any author would recognize.
	oneWord := !strings.ContainsAny(tok, " \t")

	out := []probe{
		{"code-span", fmt.Sprintf("Run `%s` to continue.", tok),
			"matched inside a code span, which is markup the reader is not writing prose in"},
		{"url", fmt.Sprintf("See https://example.com/%s/guide for details.", strings.ReplaceAll(tok, " ", "-")),
			"matched inside a URL"},
	}
	// No hyphenated probe: Vale treats "-" as a word boundary, so every
	// correctly word-bounded rule fires on one. A probe that every good rule
	// trips is not a finding, it is a reason to stop reading the findings.
	if oneWord {
		out = append(out,
			probe{"inside-word", fmt.Sprintf("The un%sed case is different.", tok),
				"matched inside a longer word"},
			probe{"inside-word", fmt.Sprintf("Consider %sness as a metric.", tok),
				"matched inside a longer word"},
		)
	}
	return out
}

// digitProbes cover the contexts a bare-digit pattern tends to over-match:
// versions, sections, times. Added only when the rule mentions digits at all.
func digitProbes() []probe {
	return []probe{
		{"version", "Use version 1.2.3 of the CLI.", "matched inside a version number"},
		{"version", "Requires release 4 or later.", "matched a version rather than a counted noun"},
		{"section", "See section 2.1 for details.", "matched inside a section number"},
		{"time", "The job runs at 3 p.m. daily.", "matched a time of day"},
		{"list", "1. First step\n2. Second step\n", "matched a list marker"},
	}
}

// digitRe finds a rule that reasons about digits, so the numeric probes are
// only added where they could plausibly fire.
//
// Digit *classes* only. Matching any literal digit caught the "3" in a
// quantifier like `[A-Z]{3,}` and attached five numeric probes to a rule with
// no numeric meaning at all.
var digitRe = regexp.MustCompile(`\\d|\[[0-9]-[0-9]\]`)

func stressProbes(ruleYAML string) []probe {
	var r ruleShape
	if err := yaml.Unmarshal([]byte(ruleYAML), &r); err != nil {
		return nil
	}

	var out []probe
	for _, tok := range literalTokens(r) {
		out = append(out, probesFor(tok)...)
	}
	if digitRe.MatchString(ruleYAML) {
		out = append(out, digitProbes()...)
	}
	return out
}

// stressRule generates near-miss inputs from a rule's own tokens and reports
// the ones it fires on.
func stressRule(fs *system.MemFS, ruleYAML, format string, extra []string) ([]stressFinding, int, error) {
	probes := stressProbes(ruleYAML)
	for _, s := range extra {
		if s = strings.TrimSpace(s); s != "" {
			probes = append(probes, probe{"supplied", s, "matched text you supplied as a near miss"})
		}
	}
	if len(probes) == 0 {
		return nil, 0, nil
	}

	cases := make([]ruleTest, len(probes))
	for i, p := range probes {
		cases[i] = ruleTest{Input: p.Text, ExpectMatch: false}
	}
	outcomes, err := testRule(fs, ruleYAML, format, cases)
	if err != nil {
		return nil, 0, err
	}

	var fired []stressFinding
	for i, o := range outcomes {
		if o.Error != "" {
			return nil, 0, fmt.Errorf("%s", o.Error)
		}
		if !o.Matched {
			continue
		}
		f := stressFinding{Kind: probes[i].Kind, Text: probes[i].Text, Why: probes[i].Why}
		if len(o.Matches) > 0 {
			f.Match = o.Matches[0].Match
		}
		fired = append(fired, f)
	}
	return fired, len(probes), nil
}
