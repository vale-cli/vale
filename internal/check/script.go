package check

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vale-cli/tengo/v2"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
	rx "github.com/vale-cli/vale/v3/internal/regex"
	"github.com/vale-cli/vale/v3/internal/system"
)

// tengoTimeout bounds one execution of a rule's program, for both the `script`
// rules below and the `metric` formulas beside them.
//
// A rule that loops without a way out would otherwise stop Vale with no output
// and no error, which reads as the tool having crashed rather than as one rule
// needing attention. Ending the run reports it instead.
//
// Generous on purpose: a script matches against a single block and a formula
// evaluates once per file, so this sits well above what a working rule needs.
// A script rule sets its own with `timeout`, in seconds.
const tengoTimeout = 2 * time.Second

// maxTimeout is the most a rule's `timeout` gives it on one block.
const maxTimeout = time.Minute

// maxTimeouts is how many files a script may run out of time on before the
// run ends: a slow file is passed over, and a rule that never returns isn't
// waited on for every file.
const maxTimeouts = 3

// skip is one rule on one file being linted. The file and not its path: a
// server lints text under the same name again and again.
type skip struct {
	file *core.File
	rule string
}

var (
	// timedOut holds each file a rule was skipped on, as a skip.
	timedOut sync.Map
	// timeouts counts those files, by rule.
	timeouts sync.Map
	// anySkipped is whether timedOut holds anything: most runs never ask.
	anySkipped atomic.Bool
	// unfinished holds each file some rule was skipped on, and its path.
	unfinished sync.Map
)

// Unfinished reports whether a rule was skipped on the file at path, so
// that what was found there is not all there is to find.
func Unfinished(path string) bool {
	_, skipped := unfinished.Load(path)
	return skipped
}

// FileUnfinished is Unfinished for this linting of f alone.
func FileUnfinished(f *core.File) bool {
	_, skipped := unfinished.Load(f)
	return skipped
}

// skipTimedOut records that the rule ran out of time on the file at path,
// and warns of it once. It reports false when the rule has done so on too
// many files to go on.
func skipTimedOut(name string, f *core.File, limit time.Duration) bool {
	return skipSlow(name, f, fmt.Sprintf(
		"Skipped %s on %s, where it did not finish within %s. To give it longer: %s[timeout] = %g",
		name, f.Path, limit, name, 5*limit.Seconds()))
}

// PatternTimedOut is skipTimedOut for a rule one of whose patterns ran out
// of time on f.
func PatternTimedOut(name string, f *core.File) bool {
	return skipSlow(name, f, fmt.Sprintf(
		"Skipped %s on %s, where one of its patterns did not finish within %s.",
		name, f.Path, rx.MatchLimit))
}

// Skipped reports whether the rule has run out of time on f, so that it
// isn't waited on again for each block left there.
func Skipped(name string, f *core.File) bool {
	if !anySkipped.Load() {
		return false
	}
	_, seen := timedOut.Load(skip{f, name})
	return seen
}

func skipSlow(name string, f *core.File, warning string) bool {
	anySkipped.Store(true)
	if _, seen := timedOut.LoadOrStore(skip{f, name}, true); seen {
		return true
	}
	unfinished.Store(f.Path, true)
	unfinished.Store(f, true)

	n, _ := timeouts.LoadOrStore(name, new(atomic.Int32))
	if count, ok := n.(*atomic.Int32); ok && count.Add(1) > maxTimeouts {
		return false
	}
	core.Warn(warning)
	return true
}

// ruleError reports a rule's runtime failure against the rule itself.
//
// The path alone identifies the file but not which check inside it stopped, and
// a package may define several. The name is what appears in a rule's output and
// in a user's config, so it is the handle they already have for switching the
// thing off.
//
// A deadline is also restated: `context deadline exceeded` is Go's wording for
// an internal mechanism, and a style author reading it has no reason to connect
// it to a rule of theirs that never returns.
func ruleError(name, field, path string, err error, timedOut bool, limit ...time.Duration) error {
	msg := err.Error()
	if timedOut {
		given := tengoTimeout
		if len(limit) > 0 {
			given = limit[0]
		}
		msg = fmt.Sprintf("did not finish within %s", given)
	}
	if name != "" {
		msg = name + ": " + msg
	}

	return core.NewE201FromTarget(msg, field, path)
}

// reScriptAt is where Tengo says an error is: a line and column of the
// source it was given.
var reScriptAt = regexp.MustCompile(`\s*at \(main\):(\d+):\d+`)

// scriptError places a script's error at the line of the script it names:
// in the rule, or in the file the rule reads its script from.
func (s Script) scriptError(msg string) error {
	m := reScriptAt.FindStringSubmatch(msg)
	if m == nil {
		return core.NewE201FromTarget(msg, "script", s.path)
	}
	line, _ := strconv.Atoi(m[1])
	msg = strings.TrimSpace(reScriptAt.ReplaceAllString(msg, ""))

	// The setup is compiled ahead of the script, as one source.
	key := "script"
	if s.Setup != "" {
		if n := strings.Count(s.Setup, "\n") + 1; line <= n {
			key = "setup"
		} else {
			line -= n
		}
	}
	if key == "script" && s.file != "" {
		return core.NewE201FromPosition(msg, s.file, line)
	}

	src, err := system.ReadFile(s.path)
	if err != nil {
		return core.NewE201FromTarget(msg, key, s.path)
	}
	for i, text := range strings.Split(string(src), "\n") {
		value, found := strings.CutPrefix(text, key+":")
		if !found {
			continue
		}
		// A block scalar starts on the line after its key.
		at := i + line
		if v := strings.TrimSpace(value); strings.HasPrefix(v, "|") || strings.HasPrefix(v, ">") {
			at++
		}
		return core.NewE201FromPosition(msg, s.path, at)
	}
	return core.NewE201FromTarget(msg, key, s.path)
}

// Script is Tango-based script.
//
// see https://github.com/d5/tengo.
type Script struct {
	Definition `mapstructure:",squash"`
	Script     string
	// Setup is a script run before Script, once and not for every block:
	// what it declares is there for Script to read each time, so a rule
	// builds its tables and its functions once.
	Setup string
	// Params are values the script reads by name, each one a variable it
	// does not declare: a limit, a choice of style. A configuration sets
	// one as it sets any rule's number, `Style.Rule[limit] = 100`, and a
	// rule that extends this one sets its own with `params+`. So one
	// script serves every way of a rule, where each way was a copy of it.
	Params map[string]interface{}
	// Timeout is how long the script may run on one block, in seconds, in
	// place of tengoTimeout. A configuration sets it as it sets any rule's
	// number: `Style.Rule[timeout] = 10`.
	Timeout float64

	// compiled is the parsed program, built once with the rule.
	//
	// Compiling is the expensive part of running a script, and the source
	// never changes; only the text handed to it does. Each block gets the
	// program's globals afresh, and a machine another block has finished with.
	compiled *program

	path string
	// file is the `.tengo` file the script was read from, if it was.
	file string
}

// NewScript creates a new `script`-based rule.
func NewScript(cfg *core.Config, generic baseCheck, path string) (Script, error) {
	rule := Script{}

	err := decodeRule(generic, &rule)
	if err != nil {
		return rule, readStructureError(err, path)
	}

	if strings.HasSuffix(rule.Script, ".tengo") {
		file := core.FindConfigAsset(cfg, rule.Script, core.ScriptDir)
		if file == "" {
			return rule, core.NewE201FromTarget(
				fmt.Sprintf("'%s' not found in %s", rule.Script, filepath.ToSlash(core.ScriptDir)),
				rule.Script, path)
		}

		b, scriptErr := cfg.FS.ReadFile(file)
		if scriptErr != nil {
			return rule, core.NewE201FromTarget(
				scriptErr.Error(), rule.Script, path)
		}

		rule.Script = string(b)
		rule.file = file
	}

	rule.path = path

	variables := map[string]interface{}{"scope": ""}
	for name, value := range rule.Params {
		if name == "scope" || name == "matches" || name == "spans" || name == "blocks" || name == "sections" || slices.Contains(scriptSkippedNames, name) || name == scriptRowsName || slices.Contains(scriptLineNames, name) {
			return rule, core.NewE201FromTarget(
				fmt.Sprintf("'%s' is the script's own: a parameter needs another name", name), "params", path)
		}
		variables[name] = scriptValue(value)
	}

	// NOTE: We don't want to enable the`os` module because of the security
	// implications?
	//
	// See #495, for example.
	//
	// `scope` is declared now so the compiled program has a slot for it; the
	// value is replaced per block.
	modules := newStyleModules(cfg, path)
	compiled, err := compileProgramOnce([]byte(rule.Setup), []byte(rule.Script), modules, variables, append(append(scriptBlockNames(), scriptLineNames...), scriptRowsName, scriptVocabName)...)
	if err != nil && modules.err != nil {
		// Why the import was refused, and not only that it was.
		err = modules.err
	}
	if err != nil {
		return rule, rule.scriptError(err.Error())
	}
	rule.compiled = compiled

	return rule, nil
}

// scriptModules are what a script may import: Tengo's own, and `vale`.
var scriptModules = []string{"text", "fmt", "math", "vale"}

// Run executes the given script and returns its Alerts.
func (s Script) Run(blk nlp.Block, f *core.File, cfg *core.Config) ([]core.Alert, error) {
	var alerts []core.Alert

	if n := s.compiled.needs.Load(); n != nil && !n.met(blk.Text) {
		return alerts, nil
	}
	scope := &tengo.String{Value: blk.Text}
	set := map[string]tengo.Object{"scope": scope}
	defer kept.abandon(scope)
	var said needs
	if !s.compiled.asked.Load() {
		said = needs{}
		needing.Store(scope, said)
		defer needing.Delete(scope)
	}
	scriptLines(s.compiled, blk.Text, set)
	scriptRows(s.compiled, blk.Text, set)
	scriptBlock(s.compiled, blk, set)
	if slices.Contains(s.compiled.given, scriptVocabName) {
		set[scriptVocabName] = scriptVocab(cfg, f)
	}
	limit := tengoTimeout
	if s.Timeout > 0 {
		limit = min(time.Duration(s.Timeout*float64(time.Second)), maxTimeout)
	}
	deadlines.Store(scope, time.Now().Add(limit))
	defer deadlines.Delete(scope)
	out, err := s.compiled.run(limit, set, "matches")
	if errors.Is(err, errProgramTimeout) && f != nil && !cfg.NoSkip() && skipTimedOut(s.Name, f, limit) {
		// One slow file doesn't cost the run what every other rule finds.
		return alerts, nil
	}
	if err != nil && !errors.Is(err, errProgramTimeout) {
		return alerts, s.scriptError(s.Name + ": " + err.Error())
	}
	if err != nil {
		return alerts, ruleError(s.Name, "script", s.path, err, true, limit)
	}
	if said != nil && s.compiled.asked.CompareAndSwap(false, true) && len(said) > 0 {
		s.compiled.needs.Store(&said)
	}
	found, _ := out[0].([]interface{})

	for _, match := range parseMatches(found, blk.Text) {
		begin, end := match["begin"].(int), match["end"].(int)
		matchText := blk.Text[begin:end]
		// NOTE: We can't call `makeAlert` here because `script`-based rules
		// don't use our custom regexp2 library, which means the offsets
		// (`re2loc`) will be off.
		a := core.Alert{
			Check:    s.Name,
			Severity: s.Level,
			Span:     []int{begin, end},
			Link:     s.Link,
			Match:    matchText,
			Action:   s.Action}
		// The script indexed the block; an alert's byte offsets index the
		// document. A block that is its own document, the raw scope or a
		// plain-text file, needs no translation, and one the runs never
		// mapped is left to the text search, which has the match to find.
		if src, last, ok := sourceSpan(blk, begin, end); ok {
			a.Span, a.HasByteOffsets = []int{src, last}, true
		}

		// A match may say what it should be instead: the script that found
		// it is the one that knows.
		if fixes, ok := match["fix"].([]string); ok && len(fixes) > 0 {
			a.Action = core.Action{Name: "replace", Params: fixes, Exact: readsRaw(s.Scope)}
		}

		// A match's own message, or the rule's: filled with what the script
		// gives it, or with the match.
		message, parts := s.Message, []string{matchText}
		if matchMsg, said := match["message"].(string); said {
			message = matchMsg
		} else if args, given := match["args"].([]string); given {
			parts = args
		}
		a.Message, a.Description = formatMessages(message, s.Description, parts...)

		if err = resolveFix(&a, cfg); err != nil {
			return alerts, err
		}
		alerts = append(alerts, a)
	}

	return alerts, nil
}

func parseMatches(a []interface{}, text string) []map[string]interface{} {
	matches := []map[string]interface{}{}
	for _, i := range a {
		m, _ := i.(map[string]interface{})
		var match map[string]interface{}
		if begin, end, ok := lineMatch(text, m); ok {
			// A match may name a line, in place of where it is.
			match = map[string]interface{}{"begin": begin, "end": end}
		} else {
			match = map[string]interface{}{
				"begin": int(m["begin"].(int64)),
				"end":   int(m["end"].(int64)),
			}
		}

		// A match outside the text has nothing to report.
		if b, e := match["begin"].(int), match["end"].(int); b < 0 || e > len(text) || b > e {
			continue
		}

		if msg, ok := m["message"].(string); ok {
			match["message"] = msg
		}
		// One fix, or each it could be: written as it is, so a `$` in it is
		// not a group of the match.
		var fixes []string
		switch fix := m["fix"].(type) {
		case string:
			fixes = []string{fix}
		case []interface{}:
			for _, f := range fix {
				if one, isText := f.(string); isText {
					fixes = append(fixes, one)
				}
			}
		}
		if len(fixes) > 0 {
			match["fix"] = literalParams(fixes)
		}
		if args, ok := m["args"].([]interface{}); ok {
			parts := make([]string, len(args))
			for i, arg := range args {
				parts[i] = fmt.Sprint(arg)
			}
			match["args"] = parts
		}

		matches = append(matches, match)
	}
	return matches
}

// Fields provides access to the internal rule definition.
func (s Script) Fields() Definition {
	return s.Definition
}

// Pattern is the internal regex pattern used by this rule.
func (s Script) Pattern() string {
	return s.Script
}

// sourceSpan carries a span of the block's text to the document, reporting
// whether the block knows where that text came from.
func sourceSpan(blk nlp.Block, begin, end int) (int, int, bool) {
	if begin < 0 || end < begin || end > len(blk.Text) {
		return 0, 0, false
	}
	if blk.Text == blk.Context {
		return begin, end, true
	}
	src := blk.SourceOffset(begin)
	if src < 0 {
		return 0, 0, false
	}
	if end == begin {
		return src, src, true
	}
	last := blk.SourceOffset(end - 1)
	if last < src {
		return 0, 0, false
	}
	return src, last + 1, true
}

// scriptValue is a parameter as a script reads it. One set in a
// configuration arrives as text, and is the number or the truth it spells.
func scriptValue(value interface{}) interface{} {
	text, ok := value.(string)
	if !ok {
		return value
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(text, 64); err == nil {
		return f
	}
	switch text {
	case "true":
		return true
	case "false":
		return false
	}
	return text
}
