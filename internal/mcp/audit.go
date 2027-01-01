package mcp

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	rx "github.com/vale-cli/vale/v3/internal/regex"
	"github.com/vale-cli/vale/v3/internal/system"
	"gopkg.in/yaml.v2"
)

// audit_style statically audits a style package on two axes: correctness (does
// the rule match what it means to — see correctness.go) and performance (what
// does it cost — this file). A performance finding names a cost that was
// measured to matter; `sample` measures the rest.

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
	CostClass string `json:"costClass,omitempty"` // unreadable | unverified | inherent | compile | pattern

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
	Raw oneOrMore `yaml:"raw"`

	// Ignorecase changes what a pattern costs to *compile*, not just what it
	// matches: regexp2 works out the case orbit of every class member, and a
	// negated class is a very large set to do that for.
	Ignorecase bool `yaml:"ignorecase"`

	Tokens  anyOrMore         `yaml:"tokens"`
	Token   string            `yaml:"token"`
	Pattern string            `yaml:"pattern"`
	Match   string            `yaml:"match"`
	First   string            `yaml:"first"`
	Second  string            `yaml:"second"`
	Swap    pairs             `yaml:"swap"`
	Either  map[string]string `yaml:"either"`
}

// oneOrMore is a list of strings. Vale reads one written as a single value
// as a list of one.
type oneOrMore []string

// UnmarshalYAML implements yaml.Unmarshaler.
func (l *oneOrMore) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var list []string
	if err := unmarshal(&list); err != nil {
		var one string
		if unmarshal(&one) != nil {
			return err
		}
		list = []string{one}
	}
	*l = list
	return nil
}

// anyOrMore is oneOrMore for a list whose entries aren't all strings.
type anyOrMore []interface{}

// UnmarshalYAML implements yaml.Unmarshaler.
func (l *anyOrMore) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var list []interface{}
	if err := unmarshal(&list); err != nil {
		var one string
		if unmarshal(&one) != nil {
			return err
		}
		list = []interface{}{one}
	}
	*l = list
	return nil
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

// compileVolumeThreshold is where one rule holds enough pattern text to become
// the critical path for the whole style's startup.
//
// Rules compile concurrently, one goroutine per file, so what a style waits on
// is its largest rule rather than its total. A 151KB rule was measured at 389ms
// of an 809ms style; split across eight files, the same patterns dropped off
// the critical path entirely. Below 100KB it is a few milliseconds; case
// folding costs about five times as much, so ignorecase lowers the bar.
const (
	compileVolumeThreshold     = 100_000
	compileVolumeThresholdFold = 24_000
)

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
			f.Reason = fmt.Sprintf("%d rules: %s", len(rules), f.Reason)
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
	refs := ruleRefs(files)
	for _, path := range ruleFiles(files) {
		for _, f := range auditRule(fs, refs[path], files[path], accept) {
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

	// A sequence rule skips a sentence that lacks a word one of its tokens
	// requires. Without one, it walks every tagged word of every sentence.
	if extends == "sequence" && !sequenceHasLiteral(r.Tokens) {
		add("inherent",
			"no token names a literal word, so no sentence can be ruled out before matching: the rule walks every tagged word of every sentence in scope, about 5x the cost of a sequence rule with a literal token",
			"give at least one token a `pattern` with a literal word in it, so sentences without that word are skipped")
	}

	// A repeat inside an unbounded repeat can split almost-matching text
	// exponentially many ways; the rule is then skipped on that file.
	for _, pat := range rulePatterns(r) {
		if nestedRepeat(pat) {
			add("pattern",
				"a quantified group repeats inside another unbounded repeat: on text that almost matches, regexp2 can try exponentially many ways to split it, and the rule is skipped on a file where that takes more than two seconds: "+truncate(pat, 60),
				"make the inner repeat unable to match what follows it, with a separator or a class that excludes it, or bound the outer repeat")
			break // one flag per rule is enough
		}
	}

	limit := compileVolumeThreshold
	if r.Ignorecase {
		limit = compileVolumeThresholdFold
	}
	if n := patternBytes(r); n >= limit {
		add("compile",
			fmt.Sprintf("%d bytes of pattern in one rule: rules compile in parallel, one per file, so this rule alone sets how long the style takes to start", n),
			"split it across several rule files: the same patterns then compile alongside each other instead of behind one another")
	}

	// Correctness — defects in what the rule matches, which the cost model has
	// no reason to notice. auditStyle filters by kind.
	out = append(out, correctnessFindings(fs, ref, extends, r, accept)...)

	return out
}

// sequenceHasLiteral reports whether any token requires a literal word, as
// check.Sequence's prefilter reads them: a negated or skippable token
// requires nothing.
func sequenceHasLiteral(tokens []interface{}) bool {
	for _, t := range tokens {
		m, ok := t.(map[interface{}]interface{})
		if !ok {
			continue
		}
		pat, _ := m["pattern"].(string)
		negate, _ := m["negate"].(bool)
		skip, _ := m["skip"].(int)
		if pat != "" && !negate && skip <= 0 && len(rx.Required(pat)) > 0 {
			return true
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

// nestedRepeat reports whether a pattern repeats, without bound, a group
// that can split the same text more than one way: one whose body, past any
// leading `x*` that can match nothing, is a single repeated atom, as in
// `(\w+)+` or `(?:\S*\s+){3,}`. A group with a fixed separator, such as
// `(?:_[A-Z]+)+`, can't, however its parts repeat.
func nestedRepeat(pat string) bool {
	var opens []int
	for i := 0; i < len(pat); i++ {
		switch pat[i] {
		case '\\':
			i++
		case '[':
			i = classEnd(pat, i)
		case '(':
			opens = append(opens, i)
		case ')':
			if len(opens) == 0 {
				continue
			}
			start := opens[len(opens)-1]
			opens = opens[:len(opens)-1]
			if unboundedAt(pat, i+1) && ambiguousBody(groupBody(pat[start+1:i])) {
				return true
			}
		}
	}
	return false
}

// groupBody drops a group's `?:`, `?<name>` or flags prefix; a lookaround
// isn't a repeat.
func groupBody(g string) string {
	if !strings.HasPrefix(g, "?") {
		return g
	}
	switch {
	case strings.HasPrefix(g, "?:"):
		return g[2:]
	case strings.HasPrefix(g, "?<") && !strings.HasPrefix(g, "?<=") && !strings.HasPrefix(g, "?<!"):
		if end := strings.IndexByte(g, '>'); end > 0 {
			return g[end+1:]
		}
	case strings.HasPrefix(g, "?P<"):
		if end := strings.IndexByte(g, '>'); end > 0 {
			return g[end+1:]
		}
	}
	return ""
}

func ambiguousBody(body string) bool {
	if body == "" || strings.ContainsAny(body, "|()") {
		return false
	}
	for {
		end := atomEnd(body, 0)
		if end >= len(body) {
			return false
		}
		q, rest := quantifier(body[end:])
		switch {
		case rest == "" && (q == "+" || q == "*" || strings.HasSuffix(q, ",}")):
			return true
		case q == "*" || q == "*?":
			body = rest
		default:
			return false
		}
	}
}

// atomEnd returns where the atom at i ends: an escape, a class or one rune.
func atomEnd(s string, i int) int {
	switch s[i] {
	case '\\':
		if i+1 < len(s) && (s[i+1] == 'p' || s[i+1] == 'P') && i+2 < len(s) && s[i+2] == '{' {
			if j := strings.IndexByte(s[i:], '}'); j > 0 {
				return i + j + 1
			}
		}
		return min(i+2, len(s))
	case '[':
		return classEnd(s, i) + 1
	}
	_, n := utf8.DecodeRuneInString(s[i:])
	return i + n
}

// classEnd returns the index of the `]` that closes the class opening at i.
func classEnd(s string, i int) int {
	j := i + 1
	if j < len(s) && s[j] == '^' {
		j++
	}
	if j < len(s) && s[j] == ']' {
		j++
	}
	for ; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case ']':
			return j
		}
	}
	return len(s) - 1
}

// quantifier splits a leading quantifier, lazy mark included, off s.
func quantifier(s string) (string, string) {
	n := 0
	switch {
	case s == "":
		return "", ""
	case s[0] == '*' || s[0] == '+' || s[0] == '?':
		n = 1
	case s[0] == '{':
		if j := strings.IndexByte(s, '}'); j > 0 {
			n = j + 1
		}
	}
	if n > 0 && n < len(s) && (s[n] == '?' || s[n] == '+') {
		n++
	}
	return s[:n], s[n:]
}

// unboundedAt reports whether an unbounded quantifier starts at i.
func unboundedAt(pat string, i int) bool {
	q, _ := quantifier(pat[i:])
	return strings.HasPrefix(q, "*") || strings.HasPrefix(q, "+") ||
		strings.HasPrefix(q, "{") && strings.Contains(q, ",}")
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
