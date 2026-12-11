package mcp

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/lint"
	"github.com/vale-cli/vale/v3/internal/system"
	"gopkg.in/yaml.v2"
)

// diff_rule answers the maintenance question the authoring tools don't:
// not "is this rule valid" but "what did changing it do to real output".
//
// test_rule proves a rule behaves on cases you thought of. That is the wrong
// shape for editing a rule that is already deployed, where the risk is the
// cases you did not think of -- the alert that silently disappears from a file
// you never opened. So this runs both versions over a corpus the caller
// supplies and diffs the alerts, which is the check that makes a change safe
// to land.

// maxListedAlerts bounds the per-alert detail. The summary counts are always
// exact; only the itemised lists are capped, and `truncated` says when.
const maxListedAlerts = 100

type diffAlert struct {
	Line int `json:"line"`
	// Span is [start, end] within the line: 1-indexed and inclusive, so
	// Span[0] is exactly the column `vale --output=line` prints.
	Span     []int  `json:"span"`
	Match    string `json:"match"`
	Message  string `json:"message"`
	Severity string `json:"severity"`

	// Check names the rule. Empty where the rule is the subject of the call.
	Check string `json:"check,omitempty"`
}

type fileDiff struct {
	Path    string      `json:"path"`
	Added   []diffAlert `json:"added,omitempty"`
	Removed []diffAlert `json:"removed,omitempty"`
}

// Coverage says whether this corpus is in a position to judge the edit at all.
//
// "No change" is the most interesting result and the least legible: it means
// both "safely neutral, ship it" and "your corpus is blind to what you
// changed", which are opposite conclusions. Reporting one line without the
// other leaves the reader to infer which, and inferring it requires already
// knowing the corpus — exactly the knowledge the tool exists to supply.
const (
	coverageExercised   = "exercised"   // the corpus demonstrably touches the change
	coverageUnexercised = "unexercised" // it demonstrably does not
	coverageUnknown     = "unknown"     // could not be established either way
)

type ruleDiff struct {
	Added         int        `json:"added"`
	Removed       int        `json:"removed"`
	FilesAffected int        `json:"filesAffected"`
	FilesScanned  int        `json:"filesScanned"`
	Coverage      string     `json:"coverage"`
	CoverageNote  string     `json:"coverageNote,omitempty"`
	Truncated     bool       `json:"truncated,omitempty"`
	Files         []fileDiff `json:"files,omitempty"`
	Summary       string     `json:"summary"`

	// BeforeMs and AfterMs are what each version took to load and lint the
	// documents, once: a guide to which is faster, not a benchmark.
	BeforeMs float64 `json:"beforeMs"`
	AfterMs  float64 `json:"afterMs"`
}

// alertsFor lints every corpus document against one rule alone. An empty rule
// yields no alerts, which is how "the rule did not exist yet" is expressed.
func alertsFor(fs *system.MemFS, ruleYAML string, corpus map[string]string) (map[string][]diffAlert, error) {
	out := map[string][]diffAlert{}
	if strings.TrimSpace(ruleYAML) == "" {
		return out, nil
	}

	if err := loadFiles(fs, map[string]string{rulePath(): ruleYAML}); err != nil {
		return nil, err
	}
	cfg, err := core.LoadConfigFromStringFS(fs, ruleINI())
	if err != nil {
		return nil, err
	}
	return lintCorpus(cfg, corpus)
}

// lintCorpus lints every document with cfg, several at once. Each worker
// has its own linter: a linter holds state for the document it is on.
func lintCorpus(cfg *core.Config, corpus map[string]string) (map[string][]diffAlert, error) {
	paths := make([]string, 0, len(corpus))
	for p := range corpus {
		paths = append(paths, p)
	}
	workers := min(runtime.GOMAXPROCS(0), len(paths))

	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		first error
		next  atomic.Int64
		out   = map[string][]diffAlert{}
	)
	fail := func(err error) {
		mu.Lock()
		if first == nil {
			first = err
		}
		mu.Unlock()
	}
	// Linters are made one at a time: making one is not safe beside
	// another.
	linters := make([]*lint.Linter, workers)
	for i := range linters {
		linter, err := lint.NewLinter(cfg)
		if err != nil {
			return nil, err
		}
		linters[i] = linter
	}
	for _, linter := range linters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(paths) {
					return
				}
				path := paths[i]
				linted, lerr := linter.LintStringAs(corpus[path], path)
				if lerr != nil {
					fail(fmt.Errorf("linting %s: %w", path, lerr))
					return
				}
				var alerts []diffAlert
				for _, f := range linted {
					for _, al := range f.Alerts {
						alerts = append(alerts, diffAlert{
							Line: al.Line, Span: al.Span, Match: al.Match,
							Message: al.Message, Severity: al.Severity,
						})
					}
				}
				if len(alerts) > 0 {
					mu.Lock()
					out[path] = alerts
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	return out, nil
}

func diffRule(fs *system.MemFS, oldRule, newRule string, corpus map[string]string) (ruleDiff, error) {
	start := system.Clock()
	before, err := alertsFor(fs, oldRule, corpus)
	if err != nil {
		return ruleDiff{}, fmt.Errorf("old_rule: %w", err)
	}
	beforeMs := round(float64((system.Clock() - start).Microseconds()) / 1000)
	// The same rule twice finds the same alerts.
	after, afterMs := before, beforeMs
	if newRule != oldRule {
		start = system.Clock()
		if after, err = alertsFor(fs, newRule, corpus); err != nil {
			return ruleDiff{}, fmt.Errorf("new_rule: %w", err)
		}
		afterMs = round(float64((system.Clock() - start).Microseconds()) / 1000)
	}

	paths := make([]string, 0, len(corpus))
	for p := range corpus {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	result := ruleDiff{FilesScanned: len(corpus), BeforeMs: beforeMs, AfterMs: afterMs}
	listed := 0

	for _, path := range paths {
		added, removed := diffAlerts(before[path], after[path])
		if len(added) == 0 && len(removed) == 0 {
			continue
		}
		result.Added += len(added)
		result.Removed += len(removed)
		result.FilesAffected++

		// Counts stay exact past the cap; only the detail stops.
		if listed >= maxListedAlerts {
			result.Truncated = true
			continue
		}
		fd := fileDiff{Path: path}
		fd.Added, listed = takeUpTo(added, listed)
		fd.Removed, listed = takeUpTo(removed, listed)
		if len(fd.Added) < len(added) || len(fd.Removed) < len(removed) {
			result.Truncated = true
		}
		result.Files = append(result.Files, fd)
	}

	changed := result.Added > 0 || result.Removed > 0
	result.Coverage, result.CoverageNote = assessCoverage(fs, oldRule, newRule, before, after, corpus, changed)
	result.Summary = summarize(result)
	return result, nil
}

// assessCoverage decides whether this corpus could have shown the edit's
// effect. It only claims "unexercised" when it can demonstrate it, and says
// "unknown" rather than guessing when the probe cannot be built.
func assessCoverage(fs *system.MemFS, oldRule, newRule string,
	before, after map[string][]diffAlert, corpus map[string]string, changed bool,
) (string, string) {
	if countAlerts(before) == 0 && countAlerts(after) == 0 {
		return coverageUnexercised,
			"neither version of the rule produces an alert at all"
	}
	if changed {
		return coverageExercised, "" // the diff itself is the demonstration
	}

	// The rule fires somewhere, but that says nothing about the part that
	// changed. Probe the differing patterns on their own.
	diffPats := changedPatterns(oldRule, newRule)
	if len(diffPats) == 0 {
		return coverageExercised, "" // no pattern differs; the edit was elsewhere
	}
	hits, err := probePatterns(fs, diffPats, corpus)
	if err != nil {
		return coverageUnknown,
			"the changed pattern could not be compiled on its own, so its coverage is unverified"
	}
	if hits == 0 {
		return coverageUnexercised,
			"no file matches the pattern(s) that differ between the two versions, though the rule does fire elsewhere"
	}
	return coverageExercised, ""
}

// changedPatterns is the symmetric difference of the two versions' regex
// fields — the part of the rule the edit actually touched.
func changedPatterns(oldRule, newRule string) []string {
	oldPats, newPats := patternSet(oldRule), patternSet(newRule)

	var out []string
	for p := range newPats {
		if !oldPats[p] {
			out = append(out, p)
		}
	}
	for p := range oldPats {
		if !newPats[p] {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func patternSet(rule string) map[string]bool {
	out := map[string]bool{}
	if strings.TrimSpace(rule) == "" {
		return out
	}
	var r ruleShape
	// A partial decode is fine here: whatever pattern fields did parse are the
	// ones worth probing.
	_ = yaml.Unmarshal([]byte(rule), &r)
	for _, p := range rulePatterns(r) {
		out[p] = true
	}
	return out
}

// probePatterns counts corpus matches for the changed patterns alone. It uses
// nonword matching deliberately: a permissive probe over-reports coverage, and
// over-reporting coverage is the safe error — it declines to claim blindness
// rather than claiming it wrongly.
func probePatterns(fs *system.MemFS, pats []string, corpus map[string]string) (int, error) {
	var b strings.Builder
	b.WriteString("extends: existence\nmessage: \"probe\"\nlevel: warning\nnonword: true\ntokens:\n")
	for _, p := range pats {
		b.WriteString("  - '")
		b.WriteString(strings.ReplaceAll(p, "'", "''"))
		b.WriteString("'\n")
	}

	byPath, err := alertsFor(fs, b.String(), corpus)
	if err != nil {
		return 0, err
	}
	return countAlerts(byPath), nil
}

func countAlerts(byPath map[string][]diffAlert) int {
	n := 0
	for _, alerts := range byPath {
		n += len(alerts)
	}
	return n
}

func takeUpTo(alerts []diffAlert, listed int) ([]diffAlert, int) {
	room := maxListedAlerts - listed
	if room <= 0 {
		return nil, listed
	}
	if len(alerts) > room {
		return alerts[:room], listed + room
	}
	return alerts, listed + len(alerts)
}

// diffAlerts compares two alert lists as multisets: an alert that appears twice
// before and once after counts as one removal, not zero.
func diffAlerts(before, after []diffAlert) ([]diffAlert, []diffAlert) {
	var added, removed []diffAlert

	count := map[string]int{}
	for _, a := range before {
		count[alertKey(a)]++
	}
	for _, a := range after {
		k := alertKey(a)
		if count[k] > 0 {
			count[k]--
			continue
		}
		added = append(added, a)
	}

	// Whatever is still owed from `before` was not matched by anything in
	// `after`, so it is a removal.
	seen := map[string]int{}
	for _, a := range before {
		k := alertKey(a)
		if seen[k] < count[k] {
			seen[k]++
			removed = append(removed, a)
		}
	}

	sortAlerts(added)
	sortAlerts(removed)
	return added, removed
}

func alertKey(a diffAlert) string {
	// The message is part of the identity on purpose: rewording an alert is a
	// real change to `--output=line` output, and a maintainer wants to see it.
	return fmt.Sprintf("%d\x00%v\x00%s\x00%s\x00%s\x00%s",
		a.Line, a.Span, a.Match, a.Message, a.Severity, a.Check)
}

func sortAlerts(alerts []diffAlert) {
	sort.SliceStable(alerts, func(i, j int) bool {
		if alerts[i].Line != alerts[j].Line {
			return alerts[i].Line < alerts[j].Line
		}
		if len(alerts[i].Span) > 0 && len(alerts[j].Span) > 0 && alerts[i].Span[0] != alerts[j].Span[0] {
			return alerts[i].Span[0] < alerts[j].Span[0]
		}
		return alerts[i].Match < alerts[j].Match
	})
}

// summarize states the result in the one sentence a maintainer reads first.
// For a no-change result that sentence has to carry the coverage verdict too,
// because "safely neutral" and "this corpus is blind to the edit" look
// identical otherwise and imply opposite next steps.
func summarize(d ruleDiff) string {
	if d.Added > 0 || d.Removed > 0 {
		return fmt.Sprintf("Adds %d alert(s), removes %d, across %d of %d file(s).",
			d.Added, d.Removed, d.FilesAffected, d.FilesScanned)
	}

	switch d.Coverage {
	case coverageUnexercised:
		return fmt.Sprintf(
			"No change across %d file(s), but this corpus cannot tell you the edit is safe: %s. Add a file that exercises the change.",
			d.FilesScanned, d.CoverageNote)
	case coverageUnknown:
		return fmt.Sprintf(
			"No change across %d file(s), but %s — treat this as unproven.",
			d.FilesScanned, d.CoverageNote)
	default:
		return fmt.Sprintf(
			"No change: identical alerts across all %d file(s), and the corpus does exercise the changed pattern.",
			d.FilesScanned)
	}
}
