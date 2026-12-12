package mcp

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/vale-cli/vale/v3/internal/system"
	"gopkg.in/yaml.v2"
)

// audit_style statically audits a style package on two axes: correctness (does
// the rule match what it means to — see correctness.go) and performance (what
// does it cost, per Vale's own cost model — this file). See
// docs/style-perf-audit.md for the cost heuristics and the reasoning.
//
// Both are static, no corpus needed. A measured performance mode that profiles
// rules over sample text is a planned follow-up; so is corpus diffing, which
// answers the different question of what a rule *change* did to real output.

// Finding kinds. `audit` is the audit talking about itself — a rule it could
// not fully read — and is always returned, whatever `checks` asks for: a caller
// filtering to one kind still has to know its coverage was incomplete.
const (
	kindPerformance = "performance"
	kindCorrectness = "correctness"
	kindAudit       = "audit"
)

// auditFinding is one concern about one rule.
type auditFinding struct {
	Rule string `json:"rule"`
	// Rules names every rule a finding that covers several is about.
	Rules   []string `json:"rules,omitempty"`
	Extends string   `json:"extends"`
	Kind    string   `json:"kind"` // performance | correctness | upgrade | audit

	// Check names the correctness smell (correctness findings only); CostClass
	// names the cost model's class (performance and audit findings only).
	Check     string `json:"check,omitempty"`
	CostClass string `json:"costClass,omitempty"` // unreadable | inherent | compile | pattern | scope

	// Since is the Vale release an upgrade finding's fix arrived in, Link is
	// where the fix is documented, and Raises says the fix needs a newer
	// Vale than the package declares.
	Since  string `json:"since,omitempty"`
	Link   string `json:"link,omitempty"`
	Raises bool   `json:"raisesFloor,omitempty"`

	// CostMs is what the finding's rules took over a sample, when there was one.
	CostMs float64 `json:"costMs,omitempty"`

	Reason string `json:"reason"`
	Fix    string `json:"fix"`
}

// findingRank orders findings by how much they should worry the reader: a rule
// the audit couldn't read first (it bounds everything else), then correctness
// — a wrong rule costs more than a slow one — then cost by class.
//
// `compile` sits below `inherent` and above `pattern`. It is paid once per run
// rather than per block, so it is smaller than a tagger load on a long
// document — but it is paid whether or not the rule ever matches, and on a
// short document it is most of the wall clock.
func findingRank(f auditFinding) int {
	switch {
	case f.CostClass == "unreadable":
		return 0
	case f.Kind == kindCorrectness:
		return 1
	case f.CostClass == "inherent":
		return 2
	case f.CostClass == "compile":
		return 3
	case f.CostClass == "pattern":
		return 4
	case f.Kind == kindUpgrade && f.Extends == "package":
		return 6
	case f.Kind == kindUpgrade && f.Extends == "test":
		return 9
	case f.Kind == kindUpgrade && !f.Raises:
		return 7
	case f.Kind == kindUpgrade:
		return 8
	default:
		return 5
	}
}

// ruleShape captures only the fields the audit reasons about. tokens is
// polymorphic — plain strings for existence/repetition, maps for sequence — so
// it stays []interface{} and is inspected per element.
type ruleShape struct {
	Extends string      `yaml:"extends"`
	Scope   interface{} `yaml:"scope"`
	Nonword bool        `yaml:"nonword"`
	Message string      `yaml:"message"`

	// Raw is a list, not a flag: Vale declares it `Raw []string` (see
	// internal/check/existence.go), each entry a verbatim regex spliced into
	// the pattern. Declaring it `bool` here made yaml.Unmarshal fail on every
	// rule that used it, and auditRule dropped those rules silently -- so the
	// rules most worth auditing were the ones the audit never saw.
	Raw []string `yaml:"raw"`

	// Ignorecase changes what a pattern costs to *compile*, not just what it
	// matches: regexp2 works out the case orbit of every class member, and a
	// negated class is a very large set to do that for.
	Ignorecase bool `yaml:"ignorecase"`

	Tokens  []interface{}     `yaml:"tokens"`
	Token   string            `yaml:"token"`
	Pattern string            `yaml:"pattern"`
	Match   string            `yaml:"match"`
	First   string            `yaml:"first"`
	Second  string            `yaml:"second"`
	Swap    pairs             `yaml:"swap"`
	Either  map[string]string `yaml:"either"`
}

// pairs is a `swap` table. Vale reads it as a map or, where the order of the
// entries matters, as a list of one-entry maps.
type pairs map[string]string

// UnmarshalYAML implements yaml.Unmarshaler.
func (p *pairs) UnmarshalYAML(unmarshal func(interface{}) error) error {
	out := map[string]string{}
	if err := unmarshal(&out); err != nil {
		var list []map[string]string
		if lerr := unmarshal(&list); lerr != nil {
			return err
		}
		for _, entry := range list {
			for k, v := range entry {
				out[k] = v
			}
		}
	}
	*p = out
	return nil
}

var ruleFileRe = regexp.MustCompile(`(?i)\.ya?ml$`)

// testFileSuffix is the name a rule's test cases would live under, were the
// native rule-testing format built (errata-ai/vale#1122). Nothing writes these
// yet; the recognizer excludes them so that adding the format later cannot make
// every audit start reporting test files as broken rules.
const testFileSuffix = ".test.yml"

// bigListThreshold is where a tokens/swap list is large enough that the single
// compiled alternation is worth flagging. Heuristic, not a hard limit.
const bigListThreshold = 50

// compileVolumeThreshold is where one rule holds enough pattern text to become
// the critical path for the whole style's startup.
//
// Rules compile concurrently, one goroutine per file, so what a style waits on
// is its largest rule rather than its total. A 151KB rule was measured at 389ms
// of an 809ms style; split across eight files, the same patterns dropped off
// the critical path entirely. This is deliberately far above bigListThreshold:
// a long list is a match-cost note, while this is the rule that alone decides
// when the style is ready.
const compileVolumeThreshold = 24_000

// negatedClassRe finds a negated character class, `[^...]`.
var negatedClassRe = regexp.MustCompile(`\[\^`)

// A scopeless rule is the normal case for a prose style, where running over
// every block is the intent. Reported per rule it drowns everything else, so
// auditStyle collapses the set into one finding naming the rules.
const (
	noScopeReason = "no scope set, so the rule runs over every block in the document"
	noScopeFix    = "narrow it to the block types the rule is about — heading, table, list, code — which the markup parser has already identified, so matching fewer of them is a straight saving. Not sentence or paragraph: those subdivide the same text instead of filtering it, and cost more than the default"
)

// collapseNoScope replaces the per-rule scopeless findings with a single one
// listing the rules, leaving every other finding untouched and in order.
func collapseNoScope(findings []auditFinding) []auditFinding {
	var named []string
	out := findings[:0:0]
	for _, f := range findings {
		if f.Reason == noScopeReason {
			named = append(named, f.Rule)
			continue
		}
		out = append(out, f)
	}
	if len(named) == 0 {
		return out
	}
	if len(named) == 1 {
		return append(out, auditFinding{
			Rule: named[0], Kind: kindPerformance, CostClass: "scope",
			Reason: noScopeReason, Fix: noScopeFix,
		})
	}
	return append(out, auditFinding{
		Kind: kindPerformance, CostClass: "scope",
		Reason: fmt.Sprintf("%d rules set no scope, so each runs over every block: %s",
			len(named), strings.Join(named, ", ")),
		Fix: noScopeFix,
	})
}

// collapseInherent folds a cost that many rules pay for the same reason, such
// as being a script, into one finding that names them.
func collapseInherent(findings []auditFinding) []auditFinding {
	by := map[string][]string{}
	for _, f := range findings {
		if f.CostClass == "inherent" {
			by[f.Reason] = append(by[f.Reason], f.Rule)
		}
	}
	out := findings[:0:0]
	for _, f := range findings {
		rules := by[f.Reason]
		switch {
		case f.CostClass != "inherent" || len(rules) <= maxAlone:
			out = append(out, f)
		case rules[0] == f.Rule:
			f.Rule, f.Rules = "", rules
			f.Reason = fmt.Sprintf("%d rules: each %s", len(rules), f.Reason)
			out = append(out, f)
		}
	}
	return out
}

// wantedChecks resolves the `checks` argument. An empty or absent list means
// every kind — the audit's job is to be complete unless told otherwise.
func wantedChecks(checks []string) map[string]bool {
	want := map[string]bool{}
	for _, c := range checks {
		if c = strings.ToLower(strings.TrimSpace(c)); c != "" {
			want[c] = true
		}
	}
	if len(want) == 0 {
		want[kindPerformance] = true
		want[kindCorrectness] = true
		want[kindUpgrade] = true
	}
	// An unreadable rule is always reported: silence about a rule nobody could
	// parse is the failure this audit already made once.
	want[kindAudit] = true
	return want
}

func auditStyle(fs *system.MemFS, files map[string]string, checks []string) []auditFinding {
	want := wantedChecks(checks)

	findings := []auditFinding{}
	accept := acceptedTerms(files)
	for _, path := range ruleFiles(files) {
		for _, f := range auditRule(fs, ruleRef(path), files[path], accept) {
			if want[f.Kind] {
				findings = append(findings, f)
			}
		}
	}

	// Cross-rule findings need the whole tree, so they are computed here rather
	// than per rule. auditRule cannot see its siblings.
	if want[kindCorrectness] {
		findings = append(findings, crossRuleFindings(fs, files)...)
	}

	if want[kindUpgrade] {
		findings = append(findings, upgradeFindings(files)...)
	}

	// A package whose floor already reads plain text by paragraph has nothing
	// to gain from the gap upgrade.
	if m, ok := packageMeta(files); ok && m.Vale != "" && !newer(paragraphScoping, m.Vale) {
		kept := findings[:0]
		for _, f := range findings {
			if f.Check != checkCrossBlockGap {
				kept = append(kept, f)
			}
		}
		findings = kept
	}

	findings = collapseNoScope(findings)
	findings = collapseInherent(findings)

	sort.SliceStable(findings, func(i, j int) bool {
		if ri, rj := findingRank(findings[i]), findingRank(findings[j]); ri != rj {
			return ri < rj
		}
		return findings[i].Rule < findings[j].Rule
	})
	return findings
}

// isRuleFile reports whether a path is a style rule.
//
// It deliberately does NOT require a `styles/` prefix. StylesPath is
// configurable — `StylesPath = "."` puts rules at Microsoft/Percentages.yml —
// and requiring the canonical layout meant every tool here silently skipped
// every rule in such a project and reported a clean result. A recognizer that
// quietly matches nothing is worse than one that is wrong out loud.
//
// What it excludes is the config subtree, because `config/views/*.yml` is YAML
// but is not a rule.
func isRuleFile(path string) bool {
	if !ruleFileRe.MatchString(path) || strings.HasSuffix(path, testFileSuffix) {
		return false
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "config" {
			return false
		}
	}
	return true
}

// ruleRef turns a rule's path into the Style.Rule reference Vale uses in alerts.
//
// It reads the last two segments, so it is independent of StylesPath: both
// styles/Acme/Wordy.yml and Acme/Wordy.yml give Acme.Wordy, and a nested
// checkout like .vale-config/styles/Google/We.yml gives Google.We rather than
// the whole prefix.
func ruleRef(path string) string {
	trimmed := ruleFileRe.ReplaceAllString(path, "")
	parts := strings.Split(trimmed, "/")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "." + parts[len(parts)-1]
	}
	return trimmed
}

// ruleFiles returns the rule paths in a tree, sorted.
func ruleFiles(files map[string]string) []string {
	out := make([]string, 0, len(files))
	for path := range files {
		if isRuleFile(path) {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

func auditRule(fs *system.MemFS, ref, src string, accept lexicon) []auditFinding {
	var out []auditFinding

	// A rule the audit can't read is a finding, not a skip. Returning nil here
	// reported "clean" for a rule nobody looked at, which is the worst answer
	// an audit can give -- and it hid a schema drift (`raw`) for as long as it
	// took someone to notice the silence.
	var r ruleShape
	if err := yaml.Unmarshal([]byte(src), &r); err != nil {
		out = append(out, auditFinding{
			Rule:      ref,
			Extends:   strings.ToLower(strings.TrimSpace(r.Extends)),
			Kind:      kindAudit,
			CostClass: "unreadable",
			Reason:    "this rule did not fully parse against the audit's schema, so its findings may be incomplete: " + yamlErrSummary(err),
			Fix:       "run diagnose_rule on it: if the engine compiles it, the audit's schema has drifted from Vale's and needs fixing here, not in the rule",
		})
		// yaml.v2 still fills the fields that did decode on a type error, so
		// the audit continues on those. Any other error leaves r unusable.
		var typeErr *yaml.TypeError
		if !errors.As(err, &typeErr) {
			return out
		}
	}

	extends := strings.ToLower(strings.TrimSpace(r.Extends))
	if extends == "" {
		return out
	}

	add := func(class, reason, fix string) {
		out = append(out, auditFinding{
			Rule: ref, Extends: extends, Kind: kindPerformance,
			CostClass: class, Reason: reason, Fix: fix,
		})
	}

	// Inherent costs — expensive regardless of how the rule is written.
	switch extends {
	case "sequence":
		if sequenceUsesTags(r.Tokens) {
			add("inherent",
				"uses tag: tokens, so it POS-tags every sentence in scope (~5MB tagger)",
				"rewrite pattern-only if the grammar allows; otherwise narrow the scope to prose files")
		}
	case "spelling":
		add("inherent",
			"loads a Hunspell dictionary; each distinct spelling rule is a separate load",
			"consolidate spelling into one rule and keep any custom .dic/.aff lean")
	case "readability", "metric":
		add("inherent",
			"computes whole-document statistics (segmentation, syllables) per file",
			"keep to a single "+extends+" rule — it is a fixed per-file cost")
	case "script":
		add("inherent",
			"runs a Tengo interpreter per scope; cost is whatever the script does (its text.re_* is RE2/linear, so no backtracking risk)",
			"narrow the scope, avoid heavy loops over large scopes, and profile with the measured audit")
	}

	// Pattern cost — backtracking-prone regex on regexp2.
	for _, pat := range rulePatterns(r) {
		if reason := backtrackingRisk(pat); reason != "" {
			add("pattern",
				"a pattern may backtrack on regexp2 ("+reason+"): "+truncate(pat, 60),
				"anchor the pattern; avoid nested quantifiers and .*/.+ around quantified groups")
			break // one flag per rule is enough
		}
	}

	if n := listSize(r); n >= bigListThreshold {
		add("pattern",
			fmt.Sprintf("%d tokens/swaps compile into one large alternation", n),
			"split into narrower rules, or move fixed terms into a vocabulary")
	}

	// Compile cost — paid at startup, before any text is read, whether or not
	// the rule ever fires. See docs/style-perf-audit.md.
	for _, pat := range rulePatterns(r) {
		if r.Ignorecase && negatedClassRe.MatchString(pat) {
			add("compile",
				"a negated character class under ignorecase: true — regexp2 works out the case orbit of every member, and a negated class is nearly the whole rune range: "+truncate(pat, 60),
				`use a built-in class (\s, \d, \w) or a small positive class of characters that have no case; measured at 3.6x the compile CPU of the equivalent \s`)
			break
		}
	}

	for _, pat := range rulePatterns(r) {
		if nestedLookaround(pat) {
			add("compile",
				"a lookaround nested inside another lookaround: "+truncate(pat, 60),
				"flatten it — the inner assertion is usually guarding something the outer one already decides, and the cost is paid once per alternative in the list")
			break
		}
	}

	if n := patternBytes(r); n >= compileVolumeThreshold {
		add("compile",
			fmt.Sprintf("%d bytes of pattern in one rule — Vale compiles rules in parallel, one goroutine per file, so a rule far larger than the rest becomes the critical path and sets the floor on how fast the style starts", n),
			"split it across several rule files: the same patterns then compile alongside each other instead of behind one another")
	}

	if r.Nonword && (extends == "existence" || extends == "substitution") {
		add("pattern",
			"nonword: true drops word boundaries, so the pattern is tried at many more positions",
			"keep the default word-bounded matching unless nonword is genuinely required")
	}

	// Sub-document scopes cost more than the default, not less.
	//
	// nlp.doNLP *appends* sentence/paragraph sub-blocks and then appends the
	// base block anyway ("the block itself, which is what most rules run
	// against"), so these scopes subdivide rather than filter. And the switch
	// is global: check.Manager.AssignNLP sets Segmentation from
	// HasScope("sentence") across the whole run, so one rule turns the pass on
	// for every file.
	//
	// The findings state the mechanism, not a multiplier: the structure above
	// is durable and readable in the source, but the ratio is a property of a
	// given engine build. BenchmarkScope* in scope_bench_test.go measures it
	// when someone wants a current number.
	bases := scopeBases(r.Scope)
	if bases["sentence"] || extends == "sequence" {
		lead := "sentence scope loads the punkt model and segments every file in the run"
		if extends == "sequence" && !bases["sentence"] {
			lead = "every sequence rule is forced to sentence scope (check/sequence.go), which loads the punkt model and segments every file in the run"
		}
		add("inherent",
			lead+" — and the sentence blocks are added to the base block rather than replacing it, so this scope costs more than the default text scope rather than less",
			"use the default text scope unless the rule genuinely needs sentence boundaries; the pass is global, so the first rule that asks for it pays for all of them")
	}
	if bases["paragraph"] {
		add("inherent",
			"paragraph scope splits every block for the whole run and adds the pieces to the base block rather than replacing it, so it costs more than the default text scope rather than less",
			"use the default text scope unless the rule genuinely needs paragraph boundaries")
	}

	// Scope cost — how broadly the rule runs.
	scope := scopeString(r.Scope)
	if len(r.Raw) > 0 || strings.Contains(scope, "raw") {
		add("scope",
			"raw scope runs verbatim regex over the whole block, skipping the word-boundary short-circuit tokens get",
			"use a token-based scope unless you truly need raw matching")
	}
	if scope == "" && (extends == "existence" || extends == "substitution" || extends == "capitalization" || extends == "sequence") {
		add("scope", noScopeReason, noScopeFix)
	}

	// Correctness — defects in what the rule matches, which the cost model has
	// no reason to notice. auditStyle filters by kind.
	out = append(out, correctnessFindings(fs, ref, extends, r, accept)...)

	return out
}

func sequenceUsesTags(tokens []interface{}) bool {
	for _, t := range tokens {
		if m, ok := t.(map[interface{}]interface{}); ok {
			if _, has := m["tag"]; has {
				return true
			}
		}
	}
	return false
}

// rulePatterns gathers every regex string the rule compiles. $-prefixed
// capitalization styles ($sentence, $title) are not regexes and are skipped.
func rulePatterns(r ruleShape) []string {
	var pats []string
	addPat := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !strings.HasPrefix(s, "$") {
			pats = append(pats, s)
		}
	}
	addPat(r.Pattern)
	addPat(r.Match)
	addPat(r.First)
	addPat(r.Second)
	addPat(r.Token)
	for _, raw := range r.Raw {
		addPat(raw) // raw entries are verbatim regex, so they carry pattern cost too
	}
	for k := range r.Swap {
		addPat(k)
	}
	for k := range r.Either {
		addPat(k)
	}
	for _, t := range r.Tokens {
		switch v := t.(type) {
		case string:
			addPat(v)
		case map[interface{}]interface{}:
			if p, ok := v["pattern"].(string); ok {
				addPat(p)
			}
		}
	}
	return pats
}

var (
	reLookaround  = regexp.MustCompile(`\(\?[=!<]`)
	reBackref     = regexp.MustCompile(`\\[1-9]`)
	reNestedQuant = regexp.MustCompile(`\([^)]*[*+][^)]*\)[*+?]`) // (…+…)+ style
)

// backtrackingRisk returns a short reason if a pattern looks prone to
// catastrophic backtracking on regexp2, or "" if it looks fine. Conservative:
// it says "may backtrack," never "will hang" — a false positive here is cheap;
// a missed catastrophic pattern is not.
func backtrackingRisk(pat string) string {
	switch {
	case reNestedQuant.MatchString(pat):
		return "nested quantifier"
	case reLookaround.MatchString(pat):
		return "lookaround"
	case reBackref.MatchString(pat):
		return "back-reference"
	}
	return ""
}

// patternBytes totals the regex text a rule compiles.
//
// Bytes rather than list length: what compilation costs tracks the size of the
// patterns, not how many map keys they arrived in. Two rules with 300 entries
// each cost very differently if one entry is a word and the other is a word
// wrapped in two assertions.
func patternBytes(r ruleShape) int {
	n := 0
	for _, p := range rulePatterns(r) {
		n += len(p)
	}
	return n
}

// nestedLookaround reports whether a lookaround opens inside another one.
//
// Escapes and character classes are skipped, so `\(` and `[(?=]` are not read
// as groups.
func nestedLookaround(pat string) bool {
	var depths []int // paren depth at which each open lookaround started

	depth, inClass := 0, false
	for i := 0; i < len(pat); i++ {
		switch {
		case pat[i] == '\\':
			i++ // whatever follows is literal
		case inClass:
			if pat[i] == ']' {
				inClass = false
			}
		case pat[i] == '[':
			inClass = true
		case pat[i] == '(':
			depth++
			if isLookaround(pat[i:]) {
				if len(depths) > 0 {
					return true
				}
				depths = append(depths, depth)
			}
		case pat[i] == ')':
			if n := len(depths); n > 0 && depths[n-1] == depth {
				depths = depths[:n-1]
			}
			depth--
		}
	}
	return false
}

// isLookaround reports whether s opens with `(?=`, `(?!`, `(?<=` or `(?<!`.
func isLookaround(s string) bool {
	for _, p := range []string{"(?=", "(?!", "(?<=", "(?<!"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func listSize(r ruleShape) int {
	if n := len(r.Swap); n > 0 {
		return n
	}
	if n := len(r.Either); n > 0 {
		return n
	}
	return len(r.Tokens)
}

// scopeBases returns the first segment of each scope entry — `sentence` from
// `sentence.md` — which is the key check.Manager registers in mgr.scopes and
// therefore what HasScope, and so the global NLP switches, actually test.
func scopeBases(scope interface{}) map[string]bool {
	out := map[string]bool{}
	for _, entry := range strings.Split(scopeString(scope), ",") {
		entry = strings.TrimSpace(strings.TrimPrefix(entry, "~"))
		if entry == "" {
			continue
		}
		out[strings.SplitN(entry, ".", 2)[0]] = true
	}
	return out
}

func scopeString(scope interface{}) string {
	switch v := scope.(type) {
	case string:
		return strings.ToLower(strings.TrimSpace(v))
	case []interface{}:
		parts := make([]string, 0, len(v))
		for _, e := range v {
			parts = append(parts, strings.ToLower(strings.TrimSpace(fmt.Sprint(e))))
		}
		return strings.Join(parts, ",")
	}
	return ""
}

// yamlErrSummary flattens a yaml.TypeError -- which arrives as a header plus
// one indented line per bad field -- into a single readable line.
func yamlErrSummary(err error) string {
	s := strings.TrimPrefix(err.Error(), "yaml: unmarshal errors:")
	return strings.Join(strings.Fields(s), " ")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
