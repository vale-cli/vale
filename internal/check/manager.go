package check

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/andybalholm/cascadia"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// Manager controls the loading and validating of the check extension points.
type Manager struct {
	Config *core.Config

	scopes map[string]struct{}
	// proseRules are the rules that read a file's prose: see ProseRules.
	proseRules   []string
	scopeRules   map[string][]string
	docs         map[string]cascadia.Matcher
	docTags      map[string][]string
	docFirst     map[string]bool
	docOpens     map[string]bool
	rules        map[string]Rule
	styles       []string
	synced       map[string]bool // read on the first rule that fails to compile
	needsTagging bool
}

// NewManager creates a new Manager and loads the rule definitions (that is,
// extended checks) specified by configuration.
func NewManager(config *core.Config) (*Manager, error) {
	mgr := Manager{
		Config: config,

		rules:      make(map[string]Rule),
		scopes:     make(map[string]struct{}),
		scopeRules: make(map[string][]string),
		docs:       make(map[string]cascadia.Matcher),
		docTags:    make(map[string][]string),
		docFirst:   make(map[string]bool),
		docOpens:   make(map[string]bool),
	}

	// Named scopes come before the rules that use them.
	err := config.LoadScopes()
	if err != nil {
		return &mgr, err
	}

	// TODO: Should we only load these if we're using them?
	err = mgr.loadDefaultRules()
	if err != nil {
		return &mgr, err
	}

	// Load our styles ...
	err = mgr.loadStyles(mgr.Config.Styles)
	if err != nil {
		return &mgr, err
	}

	for _, chk := range mgr.Config.Checks {
		// Load any remaining individual rules.
		if !strings.Contains(chk, ".") {
			// A rule must be associated with a style (i.e., "Style[.]Rule").
			continue
		}
		parts := strings.Split(chk, ".")
		if !mgr.hasStyle(parts[0]) {
			// If this rule isn't part of an already-loaded style, we load it
			// individually. Every segment after the style is a path
			// component: `Std.dates.TimeFormat` is `Std/dates/TimeFormat.yml`
			// (or `.yaml`).
			stem := filepath.Join(parts[1:]...)
			for _, p := range mgr.Config.SearchPaths() {
				rule, found := core.FindRuleFile(mgr.Config.FS, filepath.Join(p, parts[0], stem))
				if !found {
					continue
				}
				if err = mgr.addCheckFile(chk, rule); err != nil {
					return &mgr, err
				}
			}
		}
	}

	if err = mgr.unknownRule(); err != nil {
		return &mgr, err
	}

	mgr.rules, err = filter(&mgr)
	return &mgr, err
}

// unknownRules holds the settings already warned about: a run can build
// more than one Manager from the same configuration.
var unknownRules sync.Map

// unknownRule is the error for a rule the configuration switches on that
// no style defines. Switching off a rule its style no longer has is a
// warning, since a package update can drop one, and a style that isn't
// installed leaves nothing for the setting to act on. With `--no-skip`
// each of those is an error, and so is a parameter for such a rule.
func (mgr *Manager) unknownRule() error {
	cfg := mgr.Config

	var unknown []error
	named := map[string]bool{}
	for _, chk := range cfg.Checks {
		style, rest, found := strings.Cut(chk, ".")
		if !found || mgr.ruleExists(chk, style, rest) {
			continue
		}
		on := cfg.GChecks[chk]
		for _, sec := range cfg.SChecks {
			on = on || sec[chk]
		}
		if on || cfg.NoSkip() {
			if !named[chk] {
				named[chk] = true
				unknown = append(unknown, core.NewE201FromKey(cfg, chk,
					func(string) bool { return true },
					fmt.Sprintf("The rule '%s' doesn't exist.", chk)))
			}
			continue
		}
		if !mgr.styleExists(style) {
			continue
		}
		if _, seen := unknownRules.LoadOrStore(chk, true); !seen {
			core.Warn(fmt.Sprintf("The rule '%s' doesn't exist; Vale is ignoring its setting.", chk))
		}
	}

	if cfg.NoSkip() {
		for _, name := range slices.Sorted(maps.Keys(cfg.RuleToParams)) {
			style, rest, found := strings.Cut(name, ".")
			if !found || named[name] || mgr.ruleExists(name, style, rest) {
				continue
			}
			for _, param := range slices.Sorted(maps.Keys(cfg.RuleToParams[name])) {
				unknown = append(unknown, core.NewE201FromKey(cfg, name+"["+param+"]",
					func(string) bool { return true },
					fmt.Sprintf("The rule '%s' doesn't exist.", name)))
			}
		}
	}
	return core.Join(unknown)
}

func (mgr *Manager) ruleExists(name, style, rest string) bool {
	if _, ok := mgr.rules[name]; ok {
		return true
	}
	if style == "Vale" {
		if _, ok := defaultRules[rest]; ok || rest == "Spelling" || rest == "Repetition" {
			return true
		}
		// A section's vocabulary has both rules, whichever list it fills.
		vocab, rule, _ := strings.Cut(rest, ".")
		return (rule == "Terms" || rule == "Avoid") &&
			core.StringInSlice(vocab, mgr.Config.SectionVocabs())
	}
	stem := filepath.Join(strings.Split(rest, ".")...)
	for _, p := range mgr.Config.SearchPaths() {
		if _, ok := core.FindRuleFile(mgr.Config.FS, filepath.Join(p, style, stem)); ok {
			return true
		}
	}
	return false
}

func (mgr *Manager) styleExists(style string) bool {
	if mgr.hasStyle(style) {
		return true
	}
	for _, p := range mgr.Config.SearchPaths() {
		if mgr.Config.FS.IsDir(filepath.Join(p, style)) {
			return true
		}
	}
	return false
}

// AddRule adds the given rule to the manager.
func (mgr *Manager) AddRule(name string, rule Rule) error {
	if _, found := mgr.rules[name]; !found {
		mgr.rules[name] = rule
		mgr.noteProse(name, rule)
		return nil
	}
	return fmt.Errorf("the rule '%s' has already been added", name)
}

// RuleForAlert maps an alert's check name back to the rule that defines it.
//
// Most alerts carry their rule's name already. A `consistency` rule names its
// alerts `Style.Rule.<term>`, and a rule may itself sit in a subdirectory
// (`Std.dates.TimeFormat`), so neither dot-counting nor position says where
// the rule ends: the longest known prefix does. An unknown name falls back to
// its first two segments, which is the historical reading (see #129).
func (mgr *Manager) RuleForAlert(name string) string {
	if _, ok := mgr.rules[name]; ok {
		return name
	}

	for prefix := name; strings.Contains(prefix, "."); {
		prefix = prefix[:strings.LastIndex(prefix, ".")]
		if _, ok := mgr.rules[prefix]; ok {
			return prefix
		}
	}

	if parts := strings.Split(name, "."); len(parts) > 2 {
		return parts[0] + "." + parts[1]
	}
	return name
}

// AddRuleFromFile adds the given rule to the manager.
func (mgr *Manager) AddRuleFromFile(name, path string) error {
	content, err := mgr.Config.FS.ReadFile(path)
	if err != nil {
		return core.NewE100(path, err)
	}
	return mgr.addCheck(content, name, path)
}

// Rules are all of the Manager's compiled `Rule`s.
func (mgr *Manager) Rules() map[string]Rule {
	return mgr.rules
}

// A Selection is a `doc(...)` selector some rule declares, and the class the
// walker gives the elements it matches.
type Selection struct {
	ID  string
	Sel cascadia.Matcher
	// First is a `::first-line` selection: where the element opens.
	First bool
	// Opens is a selection that reads `:first-block`, which the tree
	// has to have marked.
	Opens bool
	// Tags are the elements it can match, by name; nil is any.
	Tags []string
}

// Selections returns every selector the loaded rules declare, in a stable
// order.
func (mgr *Manager) Selections() []Selection {
	found := make([]Selection, 0, len(mgr.docs))
	for id, sel := range mgr.docs {
		found = append(found, Selection{ID: id, Sel: sel, First: mgr.docFirst[id], Opens: mgr.docOpens[id], Tags: mgr.docTags[id]})
	}
	sort.Slice(found, func(i, j int) bool { return found[i].ID < found[j].ID })
	return found
}

// HasScope returns `true` if the manager has a rule that applies to `scope`.
func (mgr *Manager) HasScope(scope string) bool {
	_, found := mgr.scopes[scope]
	return found
}

// ProseRules names the rules that read a file's prose: every rule but one
// whose scopes all read the file as written (`raw`, alone or narrowed to
// what its blocks hold) or its `meta` values.
func (mgr *Manager) ProseRules() []string {
	return mgr.proseRules
}

// readsProse reports whether a scope is of the prose a file is converted
// to, and not of the file as written or of its `meta` values.
func readsProse(s string) bool {
	if narrowsRaw(s) {
		return false
	}
	positive := false
	for _, part := range splitOutside(s, '&') {
		// A selection is of the converted page: `doc(h1)`, `~doc(pre)`.
		if strings.HasPrefix(strings.TrimPrefix(strings.TrimSpace(part), "~"), "doc(") {
			return true
		}
		positive = positive || !strings.HasPrefix(strings.TrimSpace(part), "~")
	}
	// `~heading` is every block of prose but a heading.
	if !positive {
		return true
	}
	for _, base := range scopeBases(s) {
		if base != "raw" && base != "meta" {
			return true
		}
	}
	return false
}

// noteProse records the rule in ProseRules if any of its scopes, or the
// lack of one, reads a file's prose. Every way a rule is added calls it.
func (mgr *Manager) noteProse(name string, rule Rule) {
	scopes := rule.Fields().Scope
	reads := len(scopes) == 0
	for _, s := range scopes {
		reads = reads || readsProse(s)
	}
	if reads && !core.StringInSlice(name, mgr.proseRules) {
		mgr.proseRules = append(mgr.proseRules, name)
	}
}

// RulesForScope names the rules whose scope asks for `scope` blocks.
func (mgr *Manager) RulesForScope(scope string) []string {
	return mgr.scopeRules[scope]
}

// NeedsTagging indicates if POS tagging is needed.
func (mgr *Manager) NeedsTagging() bool {
	return mgr.needsTagging
}

// AssignNLP determines what NLP tasks a file needs.
func (mgr *Manager) AssignNLP(f *core.File) nlp.Info {
	return nlp.Info{
		Scope:        f.RealExt,
		Segmentation: mgr.HasScope("sentence"),
		Splitting:    mgr.HasScope("paragraph"),
		Tagging:      mgr.NeedsTagging(),
		Lang:         f.NLP.Lang,
	}
}

// compileGCPercent is the collector target held during rule compilation. It
// costs about 40 MB of peak heap on a 550-rule style.
const compileGCPercent = 800

// maxCompileWorkers is where compiling stops going faster. Past it the workers
// contend for the allocator rather than the CPU, and a ninth adds processor
// time without taking wall clock off.
const maxCompileWorkers = 4

func compileWorkers() int {
	return min(maxCompileWorkers, runtime.GOMAXPROCS(0))
}

func (mgr *Manager) addStyle(path string) error {
	// Compiling a rule is the expensive half of loading one -- parsing the
	// YAML and, mostly, handing its patterns to the regular-expression engine,
	// which for a case-insensitive pattern enumerates Unicode case folds. Done
	// one rule at a time that is most of what Vale spends before it reads a
	// byte of input, and the rules are independent of each other.
	//
	// So they are compiled in parallel and registered afterwards, in the order
	// the walk found them. Registration touches shared state and stays serial;
	// keeping it ordered means the rule that wins a name clash, and the error
	// that gets reported first, do not depend on which goroutine finished
	// first.
	type source struct {
		name, path string
	}

	var sources []source
	err := mgr.Config.FS.Walk(path, func(fp string, info fs.FileInfo, err error) error {
		switch {
		case err != nil:
			return err
		case info.IsDir() && fp != path &&
			(strings.HasPrefix(info.Name(), ".") || strings.HasPrefix(info.Name(), "_")):
			// A subdirectory joins its rules' names, which means YAML parked
			// under a style -- drafts, retired rules -- now loads. A dot or
			// underscore prefix keeps a directory inert, the same convention
			// the Go toolchain and the test-file walk use.
			return filepath.SkipDir
		case info.IsDir() || !core.HasRuleExt(info.Name()):
			return nil
		case core.IsTestFile(info.Name()):
			// A rule's cases live beside it, so the style directory holds YAML
			// that is not a rule. Loaded as one it fails on `extends`, and the
			// whole configuration stops. See #1122.
			return nil
		}

		// `Rule.yml` and `Rule.yaml` would both be `Style.Rule`. Only the
		// preferred extension is the rule, whichever the walk reaches first.
		stem := strings.TrimSuffix(fp, filepath.Ext(fp))
		if preferred, _ := core.FindRuleFile(mgr.Config.FS, stem); preferred != fp {
			return nil
		}

		chkName, nErr := core.CheckName(path, fp)
		if nErr != nil {
			return nErr
		}

		sources = append(sources, source{name: chkName, path: fp})
		return nil
	})
	if err != nil {
		return err
	}

	type result struct {
		chkName   string
		rule      Rule
		taggedPOS bool
		err       error
		skip      bool
	}

	results := make([]result, len(sources))

	// Compiling allocates hard enough that the collector, not the CPU, decides
	// how fast this goes: at the default target it is a third of the phase's
	// processor time and holds the speedup to under two cores of eight. The
	// burst is bounded, so the target is raised for it and restored after.
	defer debug.SetGCPercent(debug.SetGCPercent(compileGCPercent))

	var wg sync.WaitGroup
	sem := make(chan struct{}, compileWorkers())

	for i, src := range sources {
		chkName := src.name

		// A rule already loaded under this name is not re-read: the first
		// search path to define it wins, as before.
		if _, ok := mgr.rules[chkName]; ok {
			results[i] = result{skip: true}
			continue
		}

		// Nor is one the configuration can never run: `Style.Rule = NO` is
		// applied in lint.shouldRun, long after the pattern reached the engine.
		if !mgr.enabledSomewhere(chkName) {
			results[i] = result{skip: true}
			continue
		}
		results[i].chkName = chkName

		wg.Add(1)
		go func(i int, path string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			data, rerr := mgr.Config.FS.ReadFile(path)
			if rerr != nil {
				results[i].err = core.NewE201FromPosition(rerr.Error(), path, 1)
				return
			}
			results[i].rule, results[i].taggedPOS, results[i].err = mgr.compileCheck(
				data, results[i].chkName, path)
		}(i, src.path)
	}
	wg.Wait()

	// Every rule that fails is reported, so one run names all there is
	// to fix.
	var failed []error
	for i := range results {
		if results[i].skip {
			continue
		}
		if results[i].err != nil {
			if !mgr.skipBroken(results[i].chkName, results[i].err) {
				failed = append(failed, results[i].err)
			}
			continue
		}
		if rerr := mgr.registerCheck(
			results[i].chkName, results[i].rule, results[i].taggedPOS); rerr != nil {
			failed = append(failed, rerr)
		}
	}

	return core.Join(failed)
}

func (mgr *Manager) addCheckFile(chkName, path string) error {
	f, err := mgr.Config.FS.ReadFile(path)
	if err != nil {
		return core.NewE201FromPosition(err.Error(), path, 1)
	}

	if _, ok := mgr.rules[chkName]; !ok {
		return mgr.addCheck(f, chkName, path)
	}
	return nil
}

// skippedRules holds the rules already warned about: a run can build more
// than one Manager from the same styles.
var skippedRules sync.Map

// skipBroken reports whether a rule that failed to compile can be left out
// with a warning: one from a synced package, which may need a newer Vale.
// A broken rule in the user's own styles still stops the run, and with
// `--no-skip` so does a package's.
func (mgr *Manager) skipBroken(chkName string, err error) bool {
	if mgr.Config.NoSkip() {
		return false
	}
	if mgr.synced == nil {
		mgr.synced = mgr.Config.SyncedStyles()
	}
	style, _, _ := strings.Cut(chkName, ".")
	if !mgr.synced[style] {
		return false
	}

	msg := err.Error()
	var ve *core.Error
	if errors.As(err, &ve) {
		msg = ve.Msg
	}
	if _, seen := skippedRules.LoadOrStore(chkName, true); seen {
		return true
	}
	core.Warn(fmt.Sprintf("Skipped %s, which doesn't compile on this Vale; its package may need a newer one: %s",
		chkName, msg))
	return true
}

func (mgr *Manager) addCheck(file []byte, chkName, path string) error {
	rule, taggedPOS, err := mgr.compileCheck(file, chkName, path)
	if err != nil {
		if mgr.skipBroken(chkName, err) {
			return nil
		}
		return err
	}
	return mgr.registerCheck(chkName, rule, taggedPOS)
}

// compileCheck turns a rule's source into a Rule.
//
// It reads mgr.Config but does not touch mgr's mutable state, so it is safe to
// run concurrently for different rules. Everything that writes to the Manager
// is in registerCheck.
func (mgr *Manager) compileCheck(file []byte, chkName, path string) (Rule, bool, error) {
	// Load the rule definition.
	generic, err := parse(file, path)
	if err != nil {
		return nil, false, err
	}

	// An `extends` naming a rule rather than an extension point starts from
	// that rule's definition; see inherit.go.
	generic, err = mgr.flatten(generic, path, nil)
	if err != nil {
		return nil, false, err
	}

	// A named scope stands in for its expression, so it is replaced before
	// anything reads the scope: validation, the selector registry, and the
	// walker all see the expression the rule would have written.
	if scope, sErr := expandScopes(generic["scope"], mgr.Config.Scopes); sErr != nil {
		return nil, false, core.NewE201FromTarget(sErr.Error(), "scope", path)
	} else if scope != nil {
		generic["scope"] = scope
	}

	// Set default values, if necessary.
	generic["name"] = chkName
	generic["path"] = path

	// A level set for the rule wins; a level set for its style covers the rest
	// of that style, so `proselint = suggestion` can be written once and
	// `proselint.Typography = warning` kept alongside it.
	if level, ok := mgr.Config.RuleToLevel[chkName]; ok {
		generic["level"] = level
	} else if level, ok = mgr.Config.RuleToLevel[core.StyleName(chkName)]; ok {
		generic["level"] = level
	} else if _, ok = generic["level"]; !ok {
		generic["level"] = "warning"
	}

	// Scalar overrides from the configuration -- `Std.SentenceLength[max] =
	// 30` -- land after inheritance and before the decoder, which coerces the
	// string and rejects a parameter the rule does not have.
	for param, val := range mgr.Config.RuleToParams[chkName] {
		if setScriptParam(generic, param, paramValue(val)) {
			continue
		}
		generic[param] = paramValue(val)
	}
	// What a rule names with `${...}` is filled in once every setting is
	// known: see params.go.
	if perr := applyParams(generic); perr != nil {
		return nil, false, core.NewE201FromTarget(perr.Error(), "params", path)
	}
	if scope, ok := generic["scope"]; scope == nil || !ok {
		// Not for `sequence`, which needs to tell an unset scope from an
		// explicit `text` one: it runs on sentences, and has to know whether
		// the author asked for somewhere in particular to take them from.
		// Nor for the measuring checks, which default to the summary.
		if extends, _ := generic["extends"].(string); extends != "sequence" &&
			extends != "metric" && extends != "readability" {
			generic["scope"] = []string{"text"}
		}
	}

	// A rule that reads the page as written fixes it as written.
	if action, has := generic["action"].(map[string]interface{}); has && readsRaw(generic["scope"]) {
		exact := make(map[string]interface{}, len(action)+1)
		for k, v := range action {
			exact[k] = v
		}
		exact["exact"] = true
		generic["action"] = exact
	}

	rule, err := buildRule(mgr.Config, generic)
	if err != nil {
		return nil, false, err
	}

	pos, ok := generic["pos"]
	return rule, ok && pos != "", nil
}

// scopeBases names the block families a declared scope needs built.
//
// A scope may chain terms with `&`, and each term asks for its own family:
// `paragraph & ~heading` needs paragraph splitting as much as `paragraph`
// does. Reading the whole chain as one name left HasScope false, splitting
// off, and the rule silently matching nothing. See #1133.
//
// A negated term asks for a family's absence, which needs nothing built,
// except for an inline element: leaving `~link` out of a block needs the
// links captured.
func scopeBases(s string) []string {
	bases := []string{}
	blocks := narrowsRaw(s)
	for _, part := range splitOutside(s, '&') {
		part = strings.TrimSpace(part)
		if blocks && part == "raw" {
			// The file's blocks as written, not the file: see RawBlock.
			bases = append(bases, RawBlock)
			continue
		}
		if strings.HasPrefix(part, "doc(") {
			continue
		}
		if negated := strings.HasPrefix(part, "~"); negated {
			if base := strings.TrimPrefix(part, "~"); inlineScopes[base] {
				bases = append(bases, base)
			}
			continue
		}
		if base := strings.Split(part, ".")[0]; blocks && rawSpanKind(base) {
			// What a block as written holds, read where the block is.
			continue
		}
		bases = append(bases, strings.Split(part, ".")[0])
	}
	return bases
}

// registerCheck records a compiled rule and what it implies for the run.
func (mgr *Manager) registerCheck(chkName string, rule Rule, taggedPOS bool) error {
	mgr.noteProse(chkName, rule)
	for _, s := range rule.Fields().Scope {
		for _, base := range scopeBases(s) {
			mgr.scopes[base] = struct{}{}
			if !core.StringInSlice(chkName, mgr.scopeRules[base]) {
				mgr.scopeRules[base] = append(mgr.scopeRules[base], chkName)
			}
		}
		for id, sel := range DocSelectors(s) {
			if _, seen := mgr.docs[id]; seen {
				continue
			}
			compiled, err := compileSelector(sel)
			if err != nil {
				return core.NewE201FromTarget(
					fmt.Sprintf("invalid selector in 'doc(...)': %s", err),
					"scope",
					chkName)
			}
			mgr.docs[id] = compiled
			mgr.docTags[id] = SubjectTags(sel)
			_, mgr.docFirst[id] = FirstLine(sel)
			mgr.docOpens[id] = strings.Contains(standardSelector(sel), "["+FirstBlockAttr+"]")
		}
	}

	reads := func(names ...string) bool {
		s, ok := rule.(Script)
		return ok && s.compiled != nil && slices.ContainsFunc(names, func(n string) bool { return slices.Contains(s.compiled.given, n) })
	}
	if reads(scriptSkippedNames...) {
		mgr.scopes[PageSkipped] = struct{}{}
	}
	if reads("sections") {
		// A section starts after the page's front matter.
		mgr.scopes[PageSkipped] = struct{}{}
	}
	if reads(append([]string{"blocks", "sections"}, scriptSkippedNames...)...) {
		// It reads what the page's blocks say, so they have to be placed.
		for _, base := range []string{RawBlock, PageBlocks} {
			mgr.scopes[base] = struct{}{}
			if !core.StringInSlice(chkName, mgr.scopeRules[base]) {
				mgr.scopeRules[base] = append(mgr.scopeRules[base], chkName)
			}
		}
	}

	if s, ok := rule.(Script); ok && s.compiled != nil && slices.Contains(s.compiled.given, "spans") {
		mgr.scopes[PageSpans] = struct{}{}
	}

	if s, ok := rule.(Script); ok && s.compiled != nil && slices.ContainsFunc(scriptLinkNames, func(n string) bool { return slices.Contains(s.compiled.given, n) }) {
		mgr.scopes[PageLinks] = struct{}{}
		if !core.StringInSlice(chkName, mgr.scopeRules[PageLinks]) {
			mgr.scopeRules[PageLinks] = append(mgr.scopeRules[PageLinks], chkName)
		}
	}

	if rule.Fields().Extends == "sequence" || taggedPOS {
		mgr.needsTagging = true
	}

	return mgr.AddRule(chkName, rule)
}

// defaultRule is a built-in rule's definition with the configuration's
// settings for it applied: its level, and its scalar parameters, so that
// `Vale.Spelling[split] = YES` reaches the rule the way it reaches one loaded
// from a file. The definition is copied first; the defaults are shared.
func (mgr *Manager) defaultRule(name string) baseCheck {
	generic := baseCheck{}
	for k, v := range defaultRules[name] {
		generic[k] = v
	}
	full := "Vale." + name
	if level, ok := mgr.Config.RuleToLevel[full]; ok {
		generic["level"] = level
	}
	for param, val := range mgr.Config.RuleToParams[full] {
		generic[param] = paramValue(val)
	}
	generic["path"] = "internal"
	return generic
}

// paramValue is a scalar setting as the rule decoder reads it. YES and NO
// are how the configuration spells a bool everywhere else, so they are
// accepted for a bool parameter too; anything else is passed as written.
func paramValue(val string) string {
	switch strings.ToUpper(strings.TrimSpace(val)) {
	case "YES":
		return "true"
	case "NO":
		return "false"
	}
	return val
}

func (mgr *Manager) loadDefaultRules() error {
	if !mgr.needsStyle("Vale") {
		return nil
	}

	for _, style := range defaultStyles {
		if core.StringInSlice(style, mgr.styles) {
			return fmt.Errorf("'%v' collides with built-in style", style)
		}
	}

	for _, name := range []string{"Repetition", "Spelling"} {
		rule, err := buildRule(mgr.Config, mgr.defaultRule(name))
		if err != nil {
			return err
		}
		mgr.rules["Vale."+name] = rule
		mgr.noteProse("Vale."+name, rule)
	}

	// TODO: where should this go?
	mgr.loadVocabRules()

	return nil
}

func (mgr *Manager) loadStyles(styles []string) error {
	var found []string
	var need []string
	var failed []error

	for _, baseDir := range mgr.Config.SearchPaths() {
		for _, style := range styles {
			p := filepath.Join(baseDir, style)
			if mgr.hasStyle(style) {
				// We've already loaded this style.
				continue
			} else if has := mgr.Config.FS.IsDir(p); !has {
				need = append(need, style)
				continue
			} else if err := mgr.addStyle(p); err != nil {
				failed = append(failed, err)
			}
			found = append(found, style)
		}
	}
	if len(failed) > 0 {
		return core.Join(failed)
	}

	for _, s := range need {
		if !core.StringInSlice(s, found) {
			msg := fmt.Sprintf("Style '%s' isn't on the StylesPath (%s).",
				s, strings.Join(mgr.Config.SearchPaths(), ", "))
			if pkgs, _ := core.GetPackages(mgr.Config.RootINI); len(pkgs) > 0 {
				msg += " If it's a package, run `vale sync`."
			}
			return core.NewE201FromKey(mgr.Config, "BasedOnStyles",
				func(v string) bool { return v == s }, msg)
		}
	}

	mgr.styles = append(mgr.styles, found...)
	return nil
}

func (mgr *Manager) loadVocabRules() {
	mgr.addTerms("Vale.Terms", mgr.Config.AcceptedTokens)
	mgr.addAvoid("Vale.Avoid", mgr.Config.RejectedTokens)

	// A vocabulary a section names gets rules of its own, which the
	// configuration turns on only for that section's files.
	for _, name := range mgr.Config.SectionVocabs() {
		vocab := mgr.Config.Vocabularies[name]
		if vocab == nil {
			continue
		}
		mgr.addTerms("Vale."+name+".Terms", vocab.Accepted)
		mgr.addAvoid("Vale."+name+".Avoid", vocab.Rejected)
	}
}

// addTerms adds a Terms rule, which reports an accepted term in the wrong
// case, from the given terms.
//
// Under the default word template, each term gets its own boundaries: not
// preceded or followed by a word character. For a term that starts and ends
// with one, that's `\b`; for `C++` or `.NET`, whose edges `\b` can't match
// beside a space, it's what lets the term be found at all.
func (mgr *Manager) addTerms(name string, terms []string) {
	if len(terms) == 0 {
		return
	}
	own := mgr.Config.WordTemplate == ""
	swap := make(map[string]string, len(terms))
	for _, term := range terms {
		pattern := termPattern(strings.ToLower(term))
		if own {
			pattern = `(?<!\w)` + pattern + `(?!\w)`
		}
		swap[pattern] = term
	}
	vocab := cloneRule(defaultRules["Terms"])
	vocab["name"], vocab["swap"] = name, swap
	if own {
		vocab["nonword"] = true
	}
	if level, ok := mgr.Config.RuleToLevel[name]; ok {
		vocab["level"] = level
	}
	rule, _ := buildRule(mgr.Config, vocab)
	if sub, ok := rule.(Substitution); ok {
		sub.terms = true
		rule = sub
	}
	mgr.rules[name] = rule
	mgr.noteProse(name, rule)
}

// addAvoid adds an Avoid rule, which reports a rejected term, from the
// given terms.
func (mgr *Manager) addAvoid(name string, terms []string) {
	if len(terms) == 0 {
		return
	}
	tokens := make([]string, 0, len(terms))
	for _, term := range terms {
		tokens = append(tokens, termPattern(term))
	}
	avoid := cloneRule(defaultRules["Avoid"])
	avoid["name"], avoid["tokens"] = name, tokens
	if level, ok := mgr.Config.RuleToLevel[name]; ok {
		avoid["level"] = level
	}
	rule, _ := buildRule(mgr.Config, avoid)
	mgr.rules[name] = rule
	mgr.noteProse(name, rule)
}

func (mgr *Manager) hasStyle(name string) bool {
	styles := append(mgr.styles, defaultStyles...) //nolint:gocritic
	return core.StringInSlice(name, styles)
}

// enabledSomewhere reports whether any part of the configuration could run the
// named rule, mirroring lint.shouldRun ahead of compiling.
//
// Compiling is the expensive half of loading a rule, and `Style.Rule = NO` was
// applied long after it. The test errs toward compiling, and nothing
// downstream can make a skip wrong: in-text comments only disable, and
// `--filter` selects from what the ini already loaded.
func (mgr *Manager) enabledSomewhere(name string) bool {
	cfg := mgr.Config
	style := core.StyleName(name)

	// Named on: decides wherever it is set, BasedOnStyles or not.
	for _, sec := range cfg.SChecks {
		if val, ok := checkSetting(sec, name, style); ok && val {
			return true
		}
	}
	if val, ok := checkSetting(cfg.GChecks, name, style); ok {
		return val
	}

	// Otherwise it runs where its style is based on, unless that same section
	// switches it off.
	if core.StringInSlice(style, cfg.GBaseStyles) {
		return true
	}
	for sec, styles := range cfg.SBaseStyles {
		if !core.StringInSlice(style, styles) {
			continue
		}
		if val, ok := checkSetting(cfg.SChecks[sec], name, style); ok && !val {
			continue
		}
		return true
	}

	return false
}

// checkSetting reads a rule's setting, falling back to its style's -- the
// precedence lint.lookup uses for the same question at lint time.
func checkSetting(settings map[string]bool, rule, style string) (bool, bool) {
	if val, ok := settings[rule]; ok {
		return val, true
	}
	val, ok := settings[style]
	return val, ok
}

func (mgr *Manager) needsStyle(name string) bool {
	cfg := mgr.Config

	if core.StringInSlice(name, cfg.GBaseStyles) {
		return true
	}

	for s := range cfg.GChecks {
		if strings.HasPrefix(s, name) {
			return true
		}
	}

	for _, s := range cfg.SBaseStyles {
		if core.StringInSlice(name, s) {
			return true
		}
	}

	for _, s := range cfg.SChecks {
		for chk := range s {
			if strings.HasPrefix(chk, name) {
				return true
			}
		}
	}

	return false
}

// setScriptParam sets one of a rule's `params`, the values its script
// reads by name, reporting whether the rule has one by that name. The map
// is copied first: a rule that extends another shares its parent's.
func setScriptParam(generic baseCheck, param, val string) bool {
	params, ok := generic["params"].(map[string]interface{})
	if !ok {
		return false
	}
	if _, has := params[param]; !has {
		return false
	}
	set := make(map[string]interface{}, len(params))
	for k, v := range params {
		set[k] = v
	}
	if _, isList := params[param].([]interface{}); isList {
		set[param] = paramList(val)
	} else {
		set[param] = val
	}
	generic["params"] = set
	return true
}

// selectsRaw reports whether each of a rule's scopes is a part of the page
// as written, `raw` beside a `doc(...)` term or the name of a span: a
// scope that selects, where `raw` alone is the whole page.
func selectsRaw(scope interface{}) bool {
	scopes := scopeList(scope)
	return len(scopes) > 0 && !slices.ContainsFunc(scopes, func(s string) bool { return !narrowsRaw(s) })
}

// scopeList is a rule's `scope` as written, one scope or several.
func scopeList(scope interface{}) []string {
	var scopes []string
	switch v := scope.(type) {
	case string:
		scopes = []string{v}
	case []string:
		scopes = v
	case []interface{}:
		for _, s := range v {
			if text, ok := s.(string); ok {
				scopes = append(scopes, text)
			}
		}
	}
	return scopes
}

// paramList is a parameter that is a list in its rule, as a configuration
// sets it: `go, makefile`. The items are divided by semicolons where one
// is written, so that an item can hold a comma, and by commas otherwise.
func paramList(val string) []interface{} {
	val = strings.Trim(strings.TrimSpace(val), "\"`")
	sep := ","
	if strings.Contains(val, ";") {
		sep = ";"
	}
	items := []interface{}{}
	for _, item := range strings.Split(val, sep) {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// readsRaw reports whether a rule's scope is the page as written: `raw`,
// alone or beside a `doc(...)` term.
func readsRaw(scope interface{}) bool {
	var scopes []string
	switch v := scope.(type) {
	case string:
		scopes = []string{v}
	case []string:
		scopes = v
	case []interface{}:
		for _, s := range v {
			if text, ok := s.(string); ok {
				scopes = append(scopes, text)
			}
		}
	}
	for _, s := range scopes {
		for _, part := range splitOutside(s, '&') {
			if strings.TrimSpace(part) == "raw" {
				return true
			}
		}
	}
	return false
}
