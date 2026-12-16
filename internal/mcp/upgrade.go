package mcp

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/vale-cli/vale/v3/internal/system"
	"gopkg.in/yaml.v2"
)

// kindUpgrade is a rule doing by hand what Vale has since learned to do.
const kindUpgrade = "upgrade"

// An upgrade is one idiom a newer Vale replaces. A release that adds a
// feature adds its entry here, with the version in `since`.
type upgrade struct {
	check string
	since string
	find  *regexp.Regexp
	// unless holds what a source that already made the change reads.
	unless *regexp.Regexp
	// raw is set when the replacement exists only on a bare `raw` scope.
	raw    bool
	reason string
	fix    string
	// docs is where the replacement is documented, under docsRoot.
	docs string
}

const docsRoot = "https://docs.vale.sh/"

// scriptUpgrades are read against the source of a `script` rule.
var scriptUpgrades = []upgrade{
	{
		check: "own-lines",
		docs:  "checks/script#the-page-as-written",
		since: "3.30.0",
		find:  regexp.MustCompile(`text\.(?:re_)?split(?:_after)?\(\s*(?:scope\s*,\s*"\\n"|"\\n"\s*,\s*scope)`),
		// A script that rewrites scope first splits text Vale's lines aren't of.
		unless: regexp.MustCompile(`(?m)^\s*scope\s*\+?=[^=]`),
		reason: "splits the scope into lines itself",
		fix:    "read `lines`, which Vale has already split, and `line_starts` for where each one begins",
	},
	{
		check:  "line-by-search",
		docs:   "checks/script#the-page-as-written",
		since:  "3.30.0",
		find:   regexp.MustCompile(`text\.index\(\s*scope\s*,\s*\w*line\w*\s*\)`),
		reason: "finds a line's offset by searching the scope for its text, which reports a repeated line at its first copy",
		fix:    "give the match a `line` (counted from 0), with `begin` and `end` counted within that line, or add `line_starts[i]` to an offset",
	},
	{
		check:  "own-fences",
		docs:   "checks/script#the-page-as-written",
		since:  "3.30.0",
		find:   regexp.MustCompile("(?:has_prefix|re_match|contains|==)[^\\n]*[\"`^](?:```|~~~)"),
		unless: regexp.MustCompile(`\b(?:line_code|fences)\b`),
		reason: "tracks fenced code itself, by looking for the fence lines",
		fix:    "read `line_code`, which is 0 for a line of text, or `fences` for each block's `[begin, end]`",
	},
	{
		check:  "own-comments",
		docs:   "checks/script#reading-only-the-prose",
		since:  "3.32.0",
		find:   regexp.MustCompile(`<!--|////`),
		unless: regexp.MustCompile(`vale\.mask\(`),
		raw:    true,
		reason: "finds or strips comments itself",
		fix:    "on `raw`, read `comments` for each one's `[begin, end]`, and blank them with `vale.mask(scope, comments)` so that every offset stays where it was",
	},
	{
		check:  "own-front-matter",
		docs:   "checks/script#the-page-as-written",
		since:  "3.32.0",
		find:   regexp.MustCompile(`==\s*"(?:---|\+\+\+)"|\^(?:---(?:[^-]|\z)|\\\+\\\+\\\+)`),
		unless: regexp.MustCompile(`\bfront_matter\b`),
		raw:    true,
		reason: "finds the page's front matter itself",
		fix:    "on `raw`, read `front_matter`, which is its `[begin, end]` or `undefined` on a page with none",
	},
	{
		check:  "own-sentences",
		docs:   "checks/script#reading-only-the-prose",
		since:  "3.32.0",
		find:   regexp.MustCompile(`text\.(?:re_)?split\([^\n]*\[[.!?]{2,3}\]`),
		unless: regexp.MustCompile(`vale\.sentences\(`),
		reason: "splits text into sentences on punctuation, which breaks at an abbreviation or a decimal",
		fix:    "call `vale.sentences(s)`, which uses Vale's own segmenter and gives each sentence's `text`, `begin`, and `end`",
	},
	{
		check: "own-sections",
		docs:  "checks/script#sections",
		since: "3.32.0",
		// A heading marker is followed by a space; `^={4}$` is a block delimiter.
		// A heading marker repeats and is followed by a space it requires:
		// `^={4,}[ \t]*$` is a block delimiter, and `^# ` a commit comment.
		find:   regexp.MustCompile(`["` + "`" + `](?:\(\?m\))?\^\(?(?:#|=)(?:\+|\{\d+,?\d*\})\)?(?: |\\{1,2}s|\[ \\{1,2}t\])(?:[^*?]|\z)`),
		unless: regexp.MustCompile(`\bheading_level\b|\bsections\b`),
		raw:    true,
		reason: "finds headings by their markup, which is one format's and also matches inside code",
		fix:    "on `raw`, read `sections` for the page by its headings (`level`, `title`, `body`), or `blocks` and keep those whose `kind` is `heading`",
	},
	{
		check: "scripted-line-length",
		docs:  "topics/markup#layout",
		since: "3.30.0",
		// One line's length against a limit, not whether a list is empty.
		find:   regexp.MustCompile(`len\(\s*\w*line\s*\)\s*>=?\s*(?:[1-9]\d*|[A-Za-z_][\w.]*)`),
		reason: "measures each line against a limit in a script",
		fix:    "write it as a `metric` rule on `raw & doc(p, li)` with `formula: width` and a `max`, or `wrap` to pass a line that couldn't have been broken; a configuration can then set the limit",
	},
	{
		check:  "scripted-numbering",
		docs:   "topics/markup#lists",
		since:  "3.30.0",
		find:   regexp.MustCompile(`\^(?:\\s\*|\[ \\t\]\*|\(\\s\*\))?\(?(?:\\d|\[0-9\])\+\)?(?:\\\.|\[\.\)\]|\[\)\.\])`),
		reason: "reads the numbers of an ordered list in a script",
		fix:    "write it as a `metric` rule on list items: `number` is the number an item is written with and `item` is its place in the list",
	},
}

// templateUpgrades are read against an output template.
var templateUpgrades = []upgrade{
	{
		check: "own-counts",
		docs:  "topics/templates#the-data",
		since: "3.32.0",
		find:  regexp.MustCompile(`\$\w+\s*=\s*add1?\s+[^}\n]*\$\w+[\s\S]*\$\w+\s*=\s*add1?\s+[^}\n]*\$\w+`),
		// Counts reset for each file are per file; `.Errors` is the run's.
		unless: regexp.MustCompile(`\.(?:Errors|Warnings|Suggestions)\b|range\s+\.Files\s*-?\}\}[^$]{0,200}\$\w+\s*:=\s*0`),
		reason: "counts the run's alerts by level in variables of its own",
		fix:    "read `.Errors`, `.Warnings`, and `.Suggestions`",
	},
	{
		check:  "packaged-format",
		docs:   "topics/templates#formats-for-continuous-integration",
		since:  "3.0.0",
		find:   regexp.MustCompile(`sarif-2\.1\.0|<testsuite|::(?:error|warning) file=|"fingerprint"|"range"\s*:[\s\S]*"start"\s*:`),
		reason: "writes a report format the `Formats` package holds, where it is kept up with the service that reads it",
		fix:    "add `Formats` to `Packages`, run `vale sync`, and pass its template to `--output`",
	},
}

// minShared is how many lines in a row two scripts must share to be told.
const minShared = 8

// scriptSource returns the Tengo a script rule runs: its own text, or the
// file it names under `config/scripts`.
func scriptSource(files map[string]string, script string) string {
	if !strings.HasSuffix(strings.TrimSpace(script), ".tengo") {
		return script
	}
	name := "config/scripts/" + strings.TrimSpace(script)
	for p, src := range files {
		if p == name || strings.HasSuffix(p, "/"+name) {
			return src
		}
	}
	return ""
}

// matched applies each upgrade to a source.
func matched(upgrades []upgrade, ref, extends, scope, src string) []auditFinding {
	var out []auditFinding
	for _, u := range upgrades {
		if !u.find.MatchString(src) || u.raw && strings.TrimSpace(scope) != "raw" {
			continue
		}
		if u.unless != nil && u.unless.MatchString(src) {
			continue
		}
		out = append(out, auditFinding{
			Rule: ref, Extends: extends, Kind: kindUpgrade,
			Check: u.check, Since: u.since, Reason: u.reason, Fix: u.fix,
			Link: docsRoot + u.docs,
		})
	}
	return out
}

// upgradeFindings reads a tree for what a newer Vale would do for it.
func upgradeFindings(files map[string]string) []auditFinding {
	var out []auditFinding
	scripts := map[string]string{}
	var held []scripted
	refs := ruleRefs(files)

	for _, p := range ruleFiles(files) {
		var r struct {
			Extends string `yaml:"extends"`
			Scope   string `yaml:"scope"`
			Setup   string `yaml:"setup"`
			Script  string `yaml:"script"`
		}
		_ = yaml.Unmarshal([]byte(files[p]), &r)
		if strings.ToLower(strings.TrimSpace(r.Extends)) != "script" {
			continue
		}
		src := scriptSource(files, r.Script)
		if src == "" {
			continue
		}
		scripts[refs[p]] = src
		out = append(out, matched(scriptUpgrades, refs[p], "script", r.Scope, src)...)

		rule := scripted{ref: refs[p], scope: strings.TrimSpace(r.Scope), setup: r.Setup, src: src}
		out = append(out, slowScript(rule)...)
		held = append(held, rule)
	}
	out = grouped(out)
	out = append(out, repeatedWork(held)...)
	out = append(out, sharedLines(scripts)...)
	out = append(out, untested(files)...)

	paths := make([]string, 0, len(files))
	for p := range files {
		if strings.HasSuffix(p, ".tmpl") && strings.Contains("/"+p, "/config/templates/") {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		out = append(out, matched(templateUpgrades, "templates/"+path.Base(p), "template", "", files[p])...)
	}
	return append(packageFindings(files), out...)
}

// A scripted is a script rule as the speed checks read it.
type scripted struct {
	ref, scope, setup, src string
}

// perBlock reports whether a rule runs many times on a page: a script on
// `raw` runs once.
func (r scripted) perBlock() bool {
	return !strings.HasPrefix(strings.ToLower(r.scope), "raw")
}

var (
	// fixedPart is what a script declares that no block changes.
	fixedPart = regexp.MustCompile(`(?m):= func\(|^\s*\w+ := [\[{]\s*$`)
	loopLine  = regexp.MustCompile(`^(\s*)for\b`)
	compiles  = regexp.MustCompile(`\btext\.re_(?:find|match)\(`)
	// splitting is work a block needs once, however many rules ask for it.
	splitting = regexp.MustCompile(`\b(?:text\.fields|vale\.words|vale\.sentences|vale\.tagged)\(scope\)`)
)

// compilesInLoop reports whether a script calls one of Tengo's regex
// functions two loops deep, as a list of patterns tried on each line is.
// Each call compiles its pattern again, and only there does that add up.
func compilesInLoop(src string) bool {
	var loops []int
	for _, line := range strings.Split(src, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		for len(loops) > 0 && indent <= loops[len(loops)-1] {
			loops = loops[:len(loops)-1]
		}
		if len(loops) > 1 && compiles.MatchString(line) {
			return true
		}
		if loopLine.MatchString(line) {
			if compiles.MatchString(line) {
				continue // the call is the loop's source, made once
			}
			loops = append(loops, indent)
		}
	}
	return false
}

// slowScript reads one script for time a newer Vale saves it.
func slowScript(r scripted) []auditFinding {
	var out []auditFinding
	add := func(check, since, docs, reason, fix string) {
		out = append(out, auditFinding{
			Rule: r.ref, Extends: "script", Kind: kindUpgrade,
			Check: check, Since: since, Reason: reason, Fix: fix, Link: docsRoot + docs,
		})
	}
	if r.setup == "" && r.perBlock() && fixedPart.MatchString(r.src) {
		add("no-setup", "3.31.0", "checks/script#setup",
			"declares its tables and functions in `script`, which runs them again on every block",
			"move the imports, tables, and functions to `setup`, which runs once, and leave `script` the part that reads the block")
	}
	if compilesInLoop(r.src) && !strings.Contains(r.src, "vale.regex(") && !strings.Contains(r.src, "re_compile(") {
		add("recompiled-regex", "", "checks/script#regular-expressions",
			"calls `text.re_find` or `text.re_match` inside two loops, and each call compiles its pattern again",
			"compile each pattern once with `text.re_compile(p)` before the loops, and call its `find` or `match` inside them")
	}
	return out
}

// repeatedWork reports the rules that each split the same block the same
// way, which one of them can do for the rest.
func repeatedWork(rules []scripted) []auditFinding {
	by := map[string][]string{}
	var order []string
	for _, r := range rules {
		if strings.Contains(r.src, "vale.kept(") {
			continue
		}
		call := topLevelCall(r.src)
		if call == "" {
			continue
		}
		key := call + " on " + firstNonEmpty(r.scope, "text")
		if by[key] == nil {
			order = append(order, key)
		}
		by[key] = append(by[key], r.ref)
	}
	var out []auditFinding
	for _, key := range order {
		if len(by[key]) < 2 {
			continue
		}
		call, scope, _ := strings.Cut(key, " on ")
		out = append(out, auditFinding{
			Rules: by[key], Extends: "script", Kind: kindUpgrade,
			Check: "repeated-work", Since: "3.31.0",
			Link:   docsRoot + "checks/script#sharing-work-between-rules",
			Reason: fmt.Sprintf("%d scripts each call `%s` on the `%s` scope, so every block is split once for each of them", len(by[key]), call, scope),
			Fix:    "read it with `vale.kept(name, scope)` and, when that is `undefined`, compute it and leave it with `vale.keep(name, scope, value)`: the first rule does the work and the rest read it",
		})
	}
	return out
}

// topLevelCall is the first block-splitting call a script makes on every
// block: one inside a branch may run once, or never.
func topLevelCall(src string) string {
	for _, line := range strings.Split(src, "\n") {
		if line != "" && line[0] != ' ' && line[0] != '\t' {
			if call := splitting.FindString(line); call != "" {
				return call
			}
		}
	}
	return ""
}

// codeLines returns a script's lines without blanks, comments, or indents.
func codeLines(src string) []string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "//") {
			out = append(out, line)
		}
	}
	return out
}

// sharedLines reports the scripts that repeat a run of each other's lines.
func sharedLines(scripts map[string]string) []auditFinding {
	refs := make([]string, 0, len(scripts))
	for ref := range scripts {
		refs = append(refs, ref)
	}
	sort.Strings(refs)

	// Every run of minShared lines, and the rules it appears in.
	holders := map[string][]string{}
	for _, ref := range refs {
		lines := codeLines(scripts[ref])
		seen := map[string]bool{}
		for i := 0; i+minShared <= len(lines); i++ {
			run := strings.Join(lines[i:i+minShared], "\n")
			if !seen[run] {
				seen[run] = true
				holders[run] = append(holders[run], ref)
			}
		}
	}

	// A set of rules sharing n runs shares n+minShared-1 lines at least.
	runs := map[string]int{}
	for _, in := range holders {
		if len(in) > 1 {
			runs[strings.Join(in, ", ")]++
		}
	}
	// The set to tell first is the one with the most to move: rules by lines.
	weight := func(set string) int {
		return (strings.Count(set, ", ") + 1) * (runs[set] + minShared - 1)
	}
	sets := make([]string, 0, len(runs))
	for set := range runs {
		sets = append(sets, set)
	}
	sort.Slice(sets, func(i, j int) bool {
		if wi, wj := weight(sets[i]), weight(sets[j]); wi != wj {
			return wi > wj
		}
		return sets[i] < sets[j]
	})

	if len(sets) == 0 {
		return nil
	}

	// One finding: the set with the most to move says where to start.
	in := strings.Split(sets[0], ", ")
	since, home := "3.31.0", "a module inside the style, such as `lib/shared.tengo`"
	docs := "checks/script#a-styles-own-modules"
	for _, ref := range in {
		if style, _, _ := strings.Cut(ref, "."); !strings.HasPrefix(in[0], style+".") {
			since, home = "3.32.0", "a module under `config/scripts`, which every style can read"
			docs = "checks/script#modules-for-every-style"
			break
		}
	}
	return []auditFinding{{
		Extends: "script", Kind: kindUpgrade, Rules: in,
		Check: "shared-script", Since: since, Link: docsRoot + docs,
		Reason: fmt.Sprintf("%d scripts repeat at least %d lines of each other",
			len(in), runs[sets[0]]+minShared-1),
		Fix: "move what they share into " + home + ", and `import` it from each rule",
	}}
}

// maxAlone is how many rules a check is reported for one at a time.
const maxAlone = 3

// grouped folds a check that many rules set off into one finding.
func grouped(findings []auditFinding) []auditFinding {
	by := map[string][]string{}
	for _, f := range findings {
		if f.Rule != "" {
			by[f.Check] = append(by[f.Check], f.Rule)
		}
	}
	var out []auditFinding
	for _, f := range findings {
		rules := by[f.Check]
		switch {
		case f.Rule == "" || len(rules) <= maxAlone:
			out = append(out, f)
		case rules[0] == f.Rule:
			f.Rule, f.Rules = "", rules
			f.Reason = fmt.Sprintf("%d rules: each %s", len(rules), f.Reason)
			out = append(out, f)
		}
	}
	return out
}

// A feature is something a tree uses that an older Vale doesn't have.
type feature struct {
	name  string
	since string
	find  *regexp.Regexp
	// skipped is a scope an older Vale leaves its rule out on, rather than
	// failing, so it doesn't set the floor.
	skipped bool
}

// features are read against every rule, script, and template.
var features = []feature{
	{"`vale.regex`, `vale.mask`, or another of the `vale` module's prose helpers", "3.32.0",
		regexp.MustCompile(`\bvale\.(?:regex|mask|sentences|words|tagged|cased|stats)\(`), false},
	{"a module under `config/scripts`", "3.32.0", regexp.MustCompile(`import\("config/scripts/`), false},
	{"a template's `.Errors`, `.Warnings`, or `.Suggestions`", "3.32.0",
		regexp.MustCompile(`\{\{[^}]*\.(?:Errors|Warnings|Suggestions)\b`), false},
	// An older Vale reads `comment.doc` as a scope no comment has: the rule
	// loads and never reports, so it sets the floor.
	{"the `comment.doc` scope", "3.32.0", regexp.MustCompile(`(?m)^(?:scope:|\s+-\s).*\bcomment\.doc\b`), false},
	{"the `vale` module", "3.31.0", regexp.MustCompile(`import\("vale"\)`), false},
	{"a script's `setup`", "3.31.0", regexp.MustCompile(`(?m)^extends:\s*script\b[\s\S]*^setup:|^setup:[\s\S]*^extends:\s*script\b`), false},
	{"a `raw` scope narrowed by `doc(...)`", "3.30.0", regexp.MustCompile(`(?m)^(?:scope:|\s+-\s).*\braw\s*&\s*~?doc\(`), true},
	{"a selector list, `:is`, or `:where` in `doc(...)`", "3.23.0", regexp.MustCompile(`(?m)^(?:scope:|\s+-\s).*\bdoc\([^)]*(?::is\(|:where\(|,)`), false},
	{"a `doc(...)` scope", "3.21.0", regexp.MustCompile(`(?m)^(?:scope:|\s+-\s).*\bdoc\(`), true},
}

// version reads the first x.y.z in s.
func version(s string) ([3]int, bool) {
	var v [3]int
	m := versionRe.FindString(s)
	if m == "" {
		return v, false
	}
	_, _ = fmt.Sscanf(m, "%d.%d.%d", &v[0], &v[1], &v[2])
	return v, true
}

var versionRe = regexp.MustCompile(`\d+\.\d+\.\d+`)

// newer reports whether version a is above version b.
func newer(a, b string) bool {
	va, oka := version(a)
	vb, okb := version(b)
	if !oka || !okb {
		return false
	}
	for i := range va {
		if va[i] != vb[i] {
			return va[i] > vb[i]
		}
	}
	return false
}

// needed returns the newest feature a tree uses that an older Vale fails on,
// and the files that use it.
func needed(files map[string]string) (feature, []string) {
	var top feature
	var users []string
	refs := ruleRefs(files)
	for _, p := range sortedPaths(files) {
		if path.Base(p) == "meta.json" || strings.HasSuffix(p, testFileSuffix) {
			continue
		}
		for _, f := range features {
			if !f.find.MatchString(files[p]) {
				continue
			}
			if f.skipped {
				// A selector list in the same scope still fails.
				continue
			}
			switch {
			case top.since == "" || newer(f.since, top.since):
				top, users = f, []string{fileRef(refs, p)}
			case f.since == top.since:
				users = append(users, fileRef(refs, p))
			}
			break // the list is newest first
		}
	}
	return top, users
}

// fileRef names a file as a finding does: a rule by its reference.
func fileRef(refs map[string]string, p string) string {
	if ref, ok := refs[p]; ok {
		return ref
	}
	return path.Base(p)
}

func sortedPaths(files map[string]string) []string {
	out := make([]string, 0, len(files))
	for p := range files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// A meta is the part of a package's meta.json the audit reads.
type meta struct {
	Vale     string        `json:"vale_version"`
	Feed     string        `json:"feed"`
	Releases []interface{} `json:"releases"`
}

// packageMeta returns a tree's meta.json, if it has one that parses.
func packageMeta(files map[string]string) (meta, bool) {
	for _, p := range sortedPaths(files) {
		var m meta
		if path.Base(p) == "meta.json" && json.Unmarshal([]byte(files[p]), &m) == nil {
			return m, true
		}
	}
	return meta{}, false
}

// packageFindings reads a package's meta.json against what its files use:
// the floor is what lets a package change without breaking an older Vale.
func packageFindings(files map[string]string) []auditFinding {
	m, ok := packageMeta(files)
	if !ok {
		return nil
	}
	add := func(check, since, reason, fix string, rules []string) auditFinding {
		return auditFinding{
			Rule: "meta.json", Rules: rules, Extends: "package", Kind: kindUpgrade,
			Check: check, Since: since, Reason: reason, Fix: fix,
			Link: docsRoot + "keys/packages#the-version-vale-supports",
		}
	}
	var out []auditFinding
	top, users := needed(files)
	switch {
	case m.Vale == "" && top.since != "":
		out = append(out, add("no-floor", top.since,
			fmt.Sprintf("declares no `vale_version`, and uses %s, which needs Vale %s: an older Vale installs the package and fails on it", top.name, top.since),
			fmt.Sprintf("set `vale_version` to `>=%s`", top.since), users))
	case m.Vale == "":
		out = append(out, add("no-floor", "",
			"declares no `vale_version`, so there is nothing to raise when a rule starts to need a newer Vale",
			"set `vale_version` to the oldest Vale the package is tested with", nil))
	case newer(top.since, m.Vale):
		out = append(out, add("floor-too-low", top.since,
			fmt.Sprintf("declares `%s`, and uses %s, which needs Vale %s", m.Vale, top.name, top.since),
			fmt.Sprintf("raise `vale_version` to `>=%s`", top.since), users))
	}
	return out
}

// casesFor finds the rules a `.test.yml` names.
var casesFor = regexp.MustCompile(`(?m)^\s*(?:-\s+)?rule:\s*["']?([^"'\s#]+)`)

// ownCases finds a rule's own `tests`.
var ownCases = regexp.MustCompile(`(?m)^tests:`)

// inert reports whether a rule sits in a `_` or `.` folder: a base other
// rules extend, which Vale doesn't load and `vale test --coverage` skips.
func inert(p string) bool {
	parts := strings.Split(p, "/")
	for _, seg := range parts[:len(parts)-1] {
		if strings.HasPrefix(seg, "_") || strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

// untested reports the rules no test case runs.
func untested(files map[string]string) []auditFinding {
	covered := map[string]bool{}
	for p, src := range files {
		if !strings.HasSuffix(p, testFileSuffix) {
			continue
		}
		for _, m := range casesFor.FindAllStringSubmatch(src, -1) {
			covered[path.Join(path.Dir(p), m[1])] = true
		}
	}
	var bare []string
	rules := ruleFiles(files)
	refs := ruleRefs(files)
	for _, p := range rules {
		if !covered[p] && !ownCases.MatchString(files[p]) && !inert(p) {
			bare = append(bare, refs[p])
		}
	}
	if len(bare) == 0 {
		return nil
	}
	reason := fmt.Sprintf("%d of %d rules have no test case", len(bare), len(rules))
	switch {
	case len(rules) == 1:
		reason = "the rule has no test case"
	case len(bare) == len(rules):
		reason = fmt.Sprintf("none of the %d rules has a test case", len(rules))
	}
	return []auditFinding{{
		Rules: bare, Extends: "test", Kind: kindUpgrade,
		Check: "no-tests", Since: "3.24.0", Link: docsRoot + "topics/testing",
		Reason: reason + ", so a rule that stops matching after a change does so silently",
		Fix:    "list cases under each rule's `tests`, or in a `.test.yml` beside it, and run `vale test --coverage`",
	}}
}

// newestSince returns the highest version among the upgrade findings.
func newestSince(findings []auditFinding) string {
	best := ""
	for _, f := range findings {
		if _, ok := version(f.Since); ok && (best == "" || newer(f.Since, best)) {
			best = f.Since
		}
	}
	return best
}

// AuditFiles audits a tree of files held in memory, keyed by path, as
// audit_style does a style on disk.
func AuditFiles(files map[string]string, checks []string) map[string]interface{} {
	files = underStyles(files)
	return auditResult(files, auditStyle(system.NewMemFS(), files, checks))
}

// MeasureFiles times a tree over a sample, as audit_style's `sample` does,
// and adds what it finds to an audit's result: the compile floor and each
// rule's time under `measured`, and on each finding what its rules cost.
func MeasureFiles(result map[string]interface{}, files map[string]string, text, format string) error {
	m, err := measureStyle(system.NewMemFS(), underStyles(files), text, format)
	if err != nil {
		return err
	}
	withCost(result, m)
	return nil
}

// speedChecks are the upgrades whose point is time.
var speedChecks = map[string]bool{
	"no-setup": true, "recompiled-regex": true, "repeated-work": true,
}

// withCost puts a measurement beside the findings it bears on: a rule that
// takes no time on the sample is not where a fix pays.
func withCost(result map[string]interface{}, m measuredResult) {
	ms := map[string]float64{}
	for _, r := range m.Rules {
		ms[r.Rule] = r.LintMs
	}
	findings, _ := result["findings"].([]auditFinding)
	fixable := map[string]bool{}
	for i, f := range findings {
		rules := f.Rules
		if f.Rule != "" {
			rules = []string{f.Rule}
		}
		cost := 0.0
		for _, rule := range rules {
			cost += ms[rule]
			if speedChecks[f.Check] {
				fixable[rule] = true
			}
		}
		// Time is only worth showing beside a finding about time.
		if f.Kind == kindPerformance || speedChecks[f.Check] {
			findings[i].CostMs = round(cost)
		}
	}
	for rule := range fixable {
		m.FixableMs += ms[rule]
	}
	m.FixableMs = round(m.FixableMs)
	result["measured"] = m
}

// A Compared is one rule's time and alerts in two versions of a style.
type Compared struct {
	Rule         string  `json:"rule"`
	BeforeMs     float64 `json:"beforeMs"`
	AfterMs      float64 `json:"afterMs"`
	BeforeAlerts int     `json:"beforeAlerts"`
	AfterAlerts  int     `json:"afterAlerts"`
	// Same says the two versions report the same alerts in the same places.
	Same bool `json:"sameAlerts"`
	// BeforeLines and AfterLines count the rule's lines, its script's too.
	BeforeLines int `json:"beforeLines"`
	AfterLines  int `json:"afterLines"`
}

// A Comparison is two versions of a style over one sample.
type Comparison struct {
	BeforeMs float64    `json:"beforeMs"`
	AfterMs  float64    `json:"afterMs"`
	Rules    []Compared `json:"rules"`
}

// CompareFiles times two versions of a style over a sample and pairs their
// rules by name, the most time saved first. A rule only one of them has is
// left out: there is nothing to compare it with.
func CompareFiles(before, after map[string]string, text, format string) (Comparison, error) {
	var out Comparison
	b, err := measureStyle(system.NewMemFS(), underStyles(before), text, format)
	if err != nil {
		return out, fmt.Errorf("the baseline: %w", err)
	}
	a, err := measureStyle(system.NewMemFS(), underStyles(after), text, format)
	if err != nil {
		return out, err
	}
	out.BeforeMs, out.AfterMs = b.LintMs, a.LintMs

	saidBefore, err := said(before, text, format)
	if err != nil {
		return out, fmt.Errorf("the baseline: %w", err)
	}
	saidAfter, err := said(after, text, format)
	if err != nil {
		return out, err
	}
	linesBefore, linesAfter := ruleLines(underStyles(before)), ruleLines(underStyles(after))

	was := map[string]measuredRule{}
	for _, r := range b.Rules {
		was[r.Rule] = r
	}
	for _, r := range a.Rules {
		if old, ok := was[r.Rule]; ok {
			out.Rules = append(out.Rules, Compared{
				Rule: r.Rule, BeforeMs: old.LintMs, AfterMs: r.LintMs,
				BeforeAlerts: old.Alerts, AfterAlerts: r.Alerts,
				Same:        saidBefore[r.Rule] == saidAfter[r.Rule],
				BeforeLines: linesBefore[r.Rule], AfterLines: linesAfter[r.Rule],
			})
		}
	}
	sort.SliceStable(out.Rules, func(i, j int) bool {
		return out.Rules[i].BeforeMs-out.Rules[i].AfterMs > out.Rules[j].BeforeMs-out.Rules[j].AfterMs
	})
	return out, nil
}

// said lints a sample with a tree and returns, for each rule, every alert
// it gave: where, on what, and in what words.
func said(files map[string]string, text, format string) (map[string]string, error) {
	files = underStyles(files)
	name, err := inputName(format)
	if err != nil {
		return nil, err
	}
	alerts, err := alertsForStyle(system.NewMemFS(), files, "", map[string]string{name: text})
	if err != nil {
		return nil, err
	}
	lines := map[string][]string{}
	for _, a := range alerts[name] {
		lines[a.Check] = append(lines[a.Check], fmt.Sprintf("%d:%v:%s:%s", a.Line, a.Span, a.Match, a.Message))
	}
	out := map[string]string{}
	for rule, each := range lines {
		sort.Strings(each)
		out[rule] = strings.Join(each, "\n")
	}
	return out, nil
}

// ruleLines counts each rule's lines, with the script it names.
func ruleLines(files map[string]string) map[string]int {
	out := map[string]int{}
	refs := ruleRefs(files)
	for _, p := range ruleFiles(files) {
		var r struct {
			Script string `yaml:"script"`
		}
		_ = yaml.Unmarshal([]byte(files[p]), &r)
		n := len(codeLines(files[p]))
		if strings.HasSuffix(strings.TrimSpace(r.Script), ".tengo") {
			n += len(codeLines(scriptSource(files, r.Script)))
		}
		out[refs[p]] = n
	}
	return out
}

// underStyles keys a package's files from its `styles` directory, which is
// where the engine looks for them, whatever the archive put above it.
func underStyles(files map[string]string) map[string]string {
	// An archive can hold its directory twice, the second time in lowercase
	// for a filesystem that tells the two apart. One copy is the package.
	tops := map[string]bool{}
	for p := range files {
		top, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		tops[top] = true
	}
	out := make(map[string]string, len(files))
	for p, src := range files {
		p = strings.TrimPrefix(p, "/")
		if top, _, _ := strings.Cut(p, "/"); top == strings.ToLower(top) {
			twin := false
			for other := range tops {
				twin = twin || (other != top && strings.EqualFold(other, top))
			}
			if twin {
				continue
			}
		}
		if i := strings.Index("/"+p, "/"+stylesRoot+"/"); i >= 0 {
			p = p[i:]
		}
		out[p] = src
	}
	return out
}

// A release is what one version of Vale offers a style: the fixes that
// arrived in it and the rules they bear on.
type release struct {
	Version string `json:"version"`
	Fixes   int    `json:"fixes"`
	Rules   int    `json:"rules"`
}

// byVersion counts the upgrades by the release each needs, newest first.
func byVersion(findings []auditFinding) []release {
	fixes := map[string]int{}
	rules := map[string]map[string]bool{}
	for _, f := range findings {
		if _, ok := version(f.Since); !ok || f.Kind != kindUpgrade {
			continue
		}
		fixes[f.Since]++
		if rules[f.Since] == nil {
			rules[f.Since] = map[string]bool{}
		}
		for _, rule := range append([]string{f.Rule}, f.Rules...) {
			if rule != "" && f.Extends != "package" {
				rules[f.Since][rule] = true
			}
		}
	}
	out := make([]release, 0, len(fixes))
	for v, n := range fixes {
		out = append(out, release{Version: v, Fixes: n, Rules: len(rules[v])})
	}
	sort.Slice(out, func(i, j int) bool { return newer(out[i].Version, out[j].Version) })
	return out
}

// auditResult is what an audit answers with. Against a declared floor,
// each upgrade says whether its fix would raise it.
func auditResult(files map[string]string, findings []auditFinding) obj {
	m, _ := packageMeta(files)
	within, above := 0, 0
	for i, f := range findings {
		if f.Kind != kindUpgrade {
			continue
		}
		if findings[i].Raises = newer(f.Since, m.Vale); findings[i].Raises {
			above++
		} else {
			within++
		}
	}
	sort.SliceStable(findings, func(i, j int) bool {
		return findingRank(findings[i]) < findingRank(findings[j])
	})

	result := obj{"findings": findings, "count": len(findings), "rulesAudited": len(ruleFiles(files))}
	if since := newestSince(findings); since != "" {
		vale := obj{"upgradesNeed": since, "byVersion": byVersion(findings)}
		if m.Vale != "" {
			vale["declared"] = m.Vale
			vale["withinFloor"], vale["raiseFloor"] = within, above
		}
		result["vale"] = vale
	}
	return result
}
