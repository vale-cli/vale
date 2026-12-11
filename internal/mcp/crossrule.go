package mcp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/lint"
	"github.com/vale-cli/vale/v3/internal/system"
	"gopkg.in/yaml.v2"
)

// Rules that flag the same thing.
//
// This is a different defect from token shadowing. Within one rule the tokens
// are a single alternation, so a subsumed token is *dead* — it never fires, and
// the fix is to delete or reorder it. Across two rules nothing is dead: both
// fire, and the reader gets two alerts for one problem. The fix is a decision
// about which rule owns the term, which is why this reports the pair rather
// than nominating a loser.
//
// It is found statically — no corpus — and then confirmed against the engine:
// the shared text is linted through the whole package, and the finding is only
// emitted if both checks really do appear on it.

const (
	// maxCrossRules bounds the pairwise scan.
	maxCrossRules = 120
	// maxVerifiedPairs bounds the engine calls; the prefilter makes candidates
	// rare, but a pathological package should not fan out unbounded.
	maxVerifiedPairs = 24
)

// ruleTerms is one rule's exactly-enumerable vocabulary.
type ruleTerms struct {
	ref   string
	terms map[string]bool
}

// collectRuleTerms expands every rule's matchable text to concrete strings,
// skipping anything that cannot be enumerated precisely — the same soundness
// bar shadow detection uses.
func collectRuleTerms(files map[string]string) []ruleTerms {
	var out []ruleTerms
	for _, path := range ruleFiles(files) {
		var r ruleShape
		_ = yaml.Unmarshal([]byte(files[path]), &r)

		extends := strings.ToLower(strings.TrimSpace(r.Extends))
		var pats []string
		switch extends {
		case "existence":
			pats = stringTokens(r)
		case "substitution":
			for k := range r.Swap {
				pats = append(pats, k)
			}
		default:
			continue // other check types do not reduce to a term list
		}

		terms := map[string]bool{}
		for _, p := range pats {
			if forms, ok := expandExact(p); ok {
				for _, f := range forms {
					terms[f] = true
				}
			}
		}
		if len(terms) > 0 {
			out = append(out, ruleTerms{ref: ruleRef(path), terms: terms})
		}
	}
	return out
}

// crossRuleFindings reports pairs of rules that flag the same text.
func crossRuleFindings(fs *system.MemFS, files map[string]string) []auditFinding {
	rules := collectRuleTerms(files)
	if len(rules) < 2 || len(rules) > maxCrossRules {
		return nil
	}

	config := findConfig(files)
	var out []auditFinding
	verified := 0

	for i := 0; i < len(rules); i++ {
		for j := i + 1; j < len(rules); j++ {
			// Two styles of one package may never be on together -- a style
			// per kind of page, say -- so only one style's own rules are
			// known to meet.
			if refStyle(rules[i].ref) != refStyle(rules[j].ref) {
				continue
			}
			shared := intersect(rules[i].terms, rules[j].terms)
			if len(shared) == 0 {
				continue
			}
			if verified >= maxVerifiedPairs {
				return out
			}
			verified++

			confirmed := confirmBothFire(fs, files, config, shared, rules[i].ref, rules[j].ref)
			if len(confirmed) == 0 {
				continue // could not demonstrate it, so do not claim it
			}
			n := len(confirmed)
			out = append(out, auditFinding{
				Rule: rules[i].ref, Kind: kindCorrectness, Check: checkOverlappingRules,
				Reason: fmt.Sprintf(
					"%s and %s both flag %s %s, so a document containing %s draws two alerts for one problem — confirmed by linting the shared text through this package and seeing both rules fire",
					rules[i].ref, rules[j].ref,
					agree(n, "the term", "the terms"), listPhrase(confirmed),
					agree(n, "it", "them")),
				Fix: fmt.Sprintf(
					"decide which rule owns %s and remove %s from the other; if both are meant to apply, give them different scopes so they cannot collide",
					agree(n, "the term", "these terms"), agree(n, "it", "them")),
			})
		}
	}
	return out
}

// refStyle returns the style of a `Style.Rule` reference.
func refStyle(ref string) string {
	return strings.SplitN(ref, ".", 2)[0]
}

// findConfig returns the .vale.ini from the tree, or a synthesized one.
func findConfig(files map[string]string) string {
	for path, content := range files {
		if strings.HasSuffix(path, ".vale.ini") || path == "vale.ini" {
			return content
		}
	}
	return synthConfig(files)
}

func intersect(a, b map[string]bool) []string {
	var out []string
	for term := range a {
		if b[term] {
			out = append(out, term)
		}
	}
	sort.Strings(out)
	return out
}

// confirmBothFire lints each shared term through the whole package and keeps
// only the terms where both rules genuinely produce an alert. A term that one
// of them is scoped, disabled, or excepted out of is not an overlap.
func confirmBothFire(fs *system.MemFS, files map[string]string, config string, shared []string, a, b string) []string {
	var confirmed []string
	for _, term := range shared {
		// A bare term needs a sentence around it: some rules are scoped, and an
		// unpunctuated fragment is not always a sentence to the segmenter.
		doc := "The " + term + " appears here.\n"
		byPath, err := alertsForStyle(fs, files, config, map[string]string{"probe.md": doc})
		if err != nil {
			return nil
		}
		sawA, sawB := false, false
		for _, al := range byPath["probe.md"] {
			switch al.Check {
			case a:
				sawA = true
			case b:
				sawB = true
			}
		}
		if sawA && sawB {
			confirmed = append(confirmed, term)
		}
	}
	return confirmed
}

// synthConfig enables every style present in the tree, used when the caller
// supplies no .vale.ini.
//
// StylesPath is inferred rather than assumed: a project with
// `StylesPath = "."` keeps its rules at Microsoft/Percentages.yml, and a
// hardcoded `StylesPath = styles` would leave the engine unable to find any of
// them — the tree would load as empty and every result would be a false clean.
func synthConfig(files map[string]string) string {
	seen := map[string]bool{}
	var styles []string
	// The directory the styles sit in, by how many rules agree on it: a
	// package keeps them one level down, at Name/Style/Rule.yml.
	roots := map[string]int{}

	for _, path := range ruleFiles(files) {
		parts := strings.Split(strings.TrimSuffix(path, "/"), "/")
		if len(parts) < 2 {
			continue
		}
		if style := parts[len(parts)-2]; !seen[style] {
			seen[style] = true
			styles = append(styles, style)
		}
		roots[strings.Join(parts[:len(parts)-2], "/")]++
	}
	sort.Strings(styles)

	if len(styles) == 0 {
		return "StylesPath = styles\nMinAlertLevel = suggestion\n"
	}

	root, most := ".", 0
	for dir, n := range roots {
		if n > most || (n == most && dir < root) {
			root, most = dir, n
		}
	}
	if root == "" {
		root = "."
	}
	return fmt.Sprintf("StylesPath = %s\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = %s\n",
		root, strings.Join(styles, ", "))
}

// alertsForStyle lints the corpus against a whole tree. An empty tree yields no
// alerts, which is how "the package did not exist yet" is expressed.
func alertsForStyle(fs *system.MemFS, files map[string]string, config string, corpus map[string]string) (map[string][]diffAlert, error) {
	out := map[string][]diffAlert{}
	if len(files) == 0 {
		return out, nil
	}
	if strings.TrimSpace(config) == "" {
		config = synthConfig(files)
	}

	if err := loadFiles(fs, files); err != nil {
		return nil, err
	}
	cfg, err := core.LoadConfigFromStringFS(fs, config)
	if err != nil {
		return nil, err
	}
	linter, err := lint.NewLinter(cfg)
	if err != nil {
		return nil, err
	}

	for path, content := range corpus {
		linted, lerr := linter.LintStringAs(content, path)
		if lerr != nil {
			return nil, fmt.Errorf("linting %s: %w", path, lerr)
		}
		for _, f := range linted {
			for _, al := range f.Alerts {
				out[path] = append(out[path], diffAlert{
					Line: al.Line, Span: al.Span, Match: al.Match,
					Message: al.Message, Severity: al.Severity, Check: al.Check,
				})
			}
		}
	}
	return out, nil
}
