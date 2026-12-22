package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/jdkato/prose/v3/strcase"
	"github.com/vale-cli/tengo/v2"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
	rx "github.com/vale-cli/vale/v3/internal/regex"
	"github.com/vale-cli/vale/v3/internal/system"
)

// Solution is a potential solution to an alert.
type Solution struct {
	Suggestions []string `json:"suggestions"`
	Error       string   `json:"error"`
}

type fixer func(core.Alert, *core.Config) ([]string, error)

var fixers = map[string]fixer{
	"suggest": suggest,
	"replace": replace,
	"remove":  remove,
	"convert": convert,
	"edit":    edit,
}

// editArity is how many parameters each `edit` operation takes, counting
// the operation's own name. A flat parameter list is read as a pipeline by
// consuming that many at a time, so the shape of `Params` never changes.
var editArity = map[string]int{
	"replace":      3,
	"remove":       2,
	"regex":        3,
	"trim_right":   2,
	"trim_left":    2,
	"trim":         2,
	"truncate":     2,
	"split":        3,
	"wrap":         2,
	"unwrap":       2,
	"prefix":       2,
	"suffix":       2,
	"squeeze":      1,
	"capitalize":   1,
	"uncapitalize": 1,
	"smart":        1,
	"dumb":         1,
	"ascii":        1,
	"words":        1,
	"digits":       1,
	"lower":        1,
	"upper":        1,
	"title":        1,
	"sentence":     1,
	"simple":       1,
	"kebab":        1,
	"snake":        1,
	"camel":        1,
	"pascal":       1,
}

var (
	titleCase    = strcase.NewTitleConverter(strcase.APStyle)
	sentenceCase = strcase.NewSentenceConverter()
)

// editPatterns holds each `regex` step's pattern, compiled.
var editPatterns sync.Map

// scripts holds each `suggest` script compiled once; a run clones it.
var scripts sync.Map

// ParseAlert returns a slice of suggestions for the given Vale alert.
func ParseAlert(s string, cfg *core.Config) (Solution, error) {
	body := core.Alert{}
	resp := Solution{}

	err := json.Unmarshal([]byte(s), &body)
	if err != nil {
		return Solution{}, err
	}

	suggestions, err := FixAlert(body, cfg)
	if err != nil {
		resp.Error = err.Error()
	}
	resp.Suggestions = suggestions

	return resp, nil
}

// A noFixError is an action that works, but not on this match: the alert
// stands without a suggestion, and the run goes on.
type noFixError struct{ error }

func (e noFixError) Unwrap() error { return e.error }

// literalParams escapes text an action should use as it is, rather than read
// for `$N` references.
func literalParams(texts []string) []string {
	out := make([]string, len(texts))
	for i, text := range texts {
		out[i] = strings.ReplaceAll(text, "$", "$$")
	}
	return out
}

// lintFix is FixAlert while linting, where a match with no fix is no error.
func lintFix(alert core.Alert, cfg *core.Config) ([]string, error) {
	fixed, err := FixAlert(alert, cfg)
	if none := (noFixError{}); errors.As(err, &none) {
		return nil, nil
	}
	return fixed, err
}

// FixAlert resolves the alert's action to its suggestions: none, for an alert
// with no action.
func FixAlert(alert core.Alert, cfg *core.Config) ([]string, error) {
	action := alert.Action.Name
	if action == "" {
		return []string{}, nil
	}
	if f, found := fixers[action]; found {
		return f(alert, cfg)
	}
	return []string{}, fmt.Errorf("unknown action '%s'", action)
}

// resolveFix fills in the suggestions an alert's action produces, so that
// output carries the answer rather than the recipe.
func resolveFix(a *core.Alert, cfg *core.Config) error {
	if a.Action.Name == "" {
		return nil
	}

	fixed, err := lintFix(*a, cfg)
	if err != nil {
		return fmt.Errorf("%s: %w", a.Check, err)
	}
	a.Suggestions = fixed

	return nil
}

// emptyReplaces holds the rules already warned about: a run can build more
// than one Manager from the same styles.
var emptyReplaces sync.Map

// checkAction reports what is wrong with a rule's action before any alert
// depends on it: an unknown name, the wrong number of parameters, or a
// script that is not on disk or does not compile.
func checkAction(cfg *core.Config, rule Rule) error {
	info := rule.Fields()
	action, params := info.Action, info.Action.Params

	switch action.Name {
	case "":
		return nil
	case "replace":
		// Other rules can fill in the replacement themselves.
		if _, plain := rule.(Existence); plain && len(params) == 0 {
			if cfg.NoSkip() {
				return errors.New("'replace' needs a parameter")
			}
			// The rule still finds its matches.
			if _, seen := emptyReplaces.LoadOrStore(info.Name, true); !seen {
				core.Warn(fmt.Sprintf("'replace' in %s needs a parameter; Vale is reporting its alerts without a suggestion.", info.Name))
			}
		}
	case "remove":
		return nil
	case "suggest":
		// A spelling rule's bare `suggest` has always meant its dictionaries.
		if _, spells := rule.(Spelling); spells && len(params) == 0 {
			return nil
		}
		if len(params) != 1 {
			return errors.New("'suggest' takes one parameter")
		}
		if params[0] == "spellings" {
			if _, spells := rule.(Spelling); !spells {
				return errors.New("'spellings' needs a rule that extends 'spelling'")
			}
			return nil
		}
		file := scriptPath(cfg, params[0], info.Name)
		if file == "" {
			return fmt.Errorf("script '%s' not found", params[0])
		}
		if _, err := compileAction(file, cfg.FS); err != nil {
			return fmt.Errorf("script '%s': %w", params[0], err)
		}
	case "convert":
		if len(params) != 1 || params[0] != "simple" {
			return errors.New("'convert' takes one parameter: simple")
		}
	case "edit":
		steps, err := editSteps(params)
		if err != nil {
			return err
		}
		for _, step := range steps {
			switch step[0] {
			case "regex":
				if _, err = rx.Compile(step[1]); err != nil {
					return err
				}
			case "split":
				index, nErr := strconv.Atoi(step[2])
				if nErr != nil {
					return fmt.Errorf("'split' index '%s' is not a number", step[2])
				}
				if index < 0 {
					return fmt.Errorf("'split' index '%s' is negative", step[2])
				}
			}
		}
	default:
		return fmt.Errorf("unknown action '%s'", action.Name)
	}
	return nil
}

func suggest(alert core.Alert, cfg *core.Config) ([]string, error) {
	name := "spellings"
	if len(alert.Action.Params) > 0 {
		name = alert.Action.Params[0]
	}

	switch name {
	case "spellings":
		return spelling(alert, cfg)
	default:
		return script(name, alert, cfg)
	}
}

// scriptPath finds a `suggest` script under config/actions, then in the
// style's own directory.
func scriptPath(cfg *core.Config, name, check string) string {
	// A script is named by its place under those two, and nowhere else.
	if !filepath.IsLocal(name) {
		return ""
	}
	file := core.FindConfigAsset(cfg, name, core.ActionDir)
	if file == "" {
		parts := strings.SplitN(check, ".", 2)
		if len(parts) == 2 {
			file = core.FindAsset(cfg, filepath.Join(parts[0], name))
		}
	}
	return file
}

// actionTimeout is how long a `suggest` script may run on one match.
var actionTimeout = tengoTimeout

func script(name string, alert core.Alert, cfg *core.Config) ([]string, error) {
	var suggestions = []string{}

	file := scriptPath(cfg, name, alert.Check)
	if file == "" {
		return suggestions, fmt.Errorf("script '%s' not found", name)
	}

	compiled, err := compileAction(file, cfg.FS)
	if err != nil {
		return suggestions, err
	}

	run := compiled.Clone()
	if err = run.Set("match", alert.Match); err != nil {
		return suggestions, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), actionTimeout)
	defer cancel()
	if err = run.RunContext(ctx); errors.Is(err, context.DeadlineExceeded) {
		return suggestions, fmt.Errorf("script '%s' did not finish within %s", name, actionTimeout)
	} else if err != nil {
		return suggestions, noFixError{fmt.Errorf("script '%s': %w", name, err)}
	}

	for _, s := range run.Get("suggestions").Array() {
		if str, ok := s.(string); ok {
			suggestions = append(suggestions, str)
		}
	}

	return suggestions, nil
}

func compileAction(file string, fsys system.FS) (*tengo.Compiled, error) {
	if cached, ok := scripts.Load(file); ok {
		return cached.(*tengo.Compiled), nil
	}

	source, err := fsys.ReadFile(file)
	if err != nil {
		return nil, err
	}

	if err = scriptShape(source); err != nil {
		return nil, err
	}
	script := tengo.NewScript(source)
	script.SetImports(moduleMap("text", "fmt", "math"))

	if err = script.Add("match", ""); err != nil {
		return nil, err
	}

	compiled, err := script.Compile()
	if err != nil {
		return nil, err
	}

	scripts.Store(file, compiled)
	return compiled, nil
}

func spelling(alert core.Alert, cfg *core.Config) ([]string, error) {
	var suggestions = []string{}

	name := strings.Split(alert.Check, ".")
	if len(name) != 2 {
		return suggestions, fmt.Errorf("unknown check '%s'", alert.Check)
	}
	stem := filepath.Join(cfg.StylesPath(), name[0], name[1])
	path, found := core.FindRuleFile(cfg.FS, stem)
	if !found {
		path = stem + ".yml"
	}

	mgr, err := NewManager(cfg)
	if err != nil {
		return suggestions, err
	}

	if _, ok := mgr.Rules()[alert.Check]; !ok {
		err = mgr.AddRuleFromFile(alert.Check, path)
		if err != nil {
			return suggestions, err
		}
	}

	rule, ok := mgr.Rules()[alert.Check].(Spelling)
	if !ok {
		return suggestions, fmt.Errorf("unknown check '%s'", alert.Check)
	}

	return rule.SuggestFor(alert.Match, cfg), nil
}

func replace(alert core.Alert, _ *core.Config) ([]string, error) {
	out := make([]string, len(alert.Action.Params))
	for i, p := range alert.Action.Params {
		out[i] = expandGroups(p, alert.Match, alert.Groups)
	}
	return out, nil
}

func remove(_ core.Alert, _ *core.Config) ([]string, error) {
	return []string{""}, nil
}

func convert(alert core.Alert, _ *core.Config) ([]string, error) {
	if len(alert.Action.Params) == 0 {
		return []string{}, errors.New("no parameters")
	}

	switch mode := alert.Action.Params[0]; mode {
	case "simple":
		return []string{strcase.Simple(alert.Match)}, nil
	default:
		return []string{}, fmt.Errorf("unknown conversion '%s'", mode)
	}
}

// editSteps reads a flat parameter list as a sequence of operations, each
// taking as many parameters as its arity says.
func editSteps(params []string) ([][]string, error) {
	var steps [][]string

	for i := 0; i < len(params); {
		name := params[i]
		want, known := editArity[name]
		if !known {
			return nil, fmt.Errorf("unknown edit '%s'", name)
		}
		if i+want > len(params) {
			return nil, fmt.Errorf("'%s' takes %d parameter(s)", name, want-1)
		}
		steps = append(steps, params[i:i+want])
		i += want
	}

	if len(steps) == 0 {
		return nil, errors.New("'edit' needs an operation")
	}
	return steps, nil
}

// flattenAction turns a nested `params` list, one list per operation, into
// the flat list the action carries. A flat list passes through untouched.
func flattenAction(generic baseCheck) {
	action, ok := generic["action"].(map[string]interface{})
	if !ok {
		return
	}
	params, ok := action["params"].([]interface{})
	if !ok {
		return
	}

	flat := make([]interface{}, 0, len(params))
	nested := false
	for _, p := range params {
		if step, isList := p.([]interface{}); isList {
			flat = append(flat, step...)
			nested = true
		} else {
			flat = append(flat, p)
		}
	}
	if nested {
		action["params"] = flat
	}
}

func edit(alert core.Alert, _ *core.Config) ([]string, error) {
	steps, err := editSteps(alert.Action.Params)
	if err != nil {
		return []string{}, err
	}

	match := alert.Match
	for _, written := range steps {
		// A copy: the parameters are the rule's, shared by every alert it
		// raises, and one alert's groups written into them were every
		// later alert's too.
		step := slices.Clone(written)
		// A regex step's `$1` means its own pattern's group, not the token's.
		if step[0] != "regex" {
			for i := 1; i < len(step); i++ {
				step[i] = expandGroups(step[i], alert.Match, alert.Groups)
			}
		}
		if match, err = editStep(match, step); err != nil {
			return []string{}, err
		}
	}

	if alert.Action.Exact {
		return []string{match}, nil
	}
	return []string{strings.TrimSpace(match)}, nil
}

func editStep(match string, step []string) (string, error) {
	switch step[0] {
	case "replace":
		return strings.ReplaceAll(match, step[1], step[2]), nil
	case "remove":
		return strings.Map(func(r rune) rune {
			if strings.ContainsRune(step[1], r) {
				return -1
			}
			return r
		}, match), nil
	case "regex":
		// The same engine the rule's own patterns run on, so a lookaround
		// that found the match can also rewrite it.
		// Compiled once: a rule's fix is worked out for each alert it raises.
		var regex *rx.Regexp
		if cached, ok := editPatterns.Load(step[1]); ok {
			regex = cached.(*rx.Regexp) //nolint:errcheck // only patterns are stored
		} else {
			compiled, err := rx.Compile(step[1])
			if err != nil {
				return "", err
			}
			editPatterns.Store(step[1], compiled)
			regex = compiled
		}
		return regex.Replace(match, step[2], -1, -1)
	case "trim_right":
		return strings.TrimRight(match, step[1]), nil
	case "trim_left":
		return strings.TrimLeft(match, step[1]), nil
	case "trim":
		return strings.Trim(match, step[1]), nil
	case "truncate":
		if match == "" {
			return "", nil
		}
		return strings.Split(match, step[1])[0], nil
	case "split":
		index, err := strconv.Atoi(step[2])
		if err != nil {
			return "", err
		}
		parts := strings.Split(match, step[1])
		if index < 0 || index >= len(parts) {
			return "", noFixError{fmt.Errorf("'split' has no piece %d", index)}
		}
		return parts[index], nil
	case "wrap":
		return step[1] + match + step[1], nil
	case "unwrap":
		return strings.TrimSuffix(strings.TrimPrefix(match, step[1]), step[1]), nil
	case "prefix":
		return step[1] + match, nil
	case "suffix":
		return match + step[1], nil
	case "squeeze":
		return squeeze(match), nil
	case "capitalize":
		return capitalize(match), nil
	case "uncapitalize":
		return uncapitalize(match), nil
	case "smart":
		return smartPunctuation(match), nil
	case "dumb":
		return dumbPunctuation(match), nil
	case "ascii":
		return toASCII(match), nil
	case "words":
		return numberToWords(match), nil
	case "digits":
		return wordsToNumber(match), nil
	case "lower":
		return strings.ToLower(match), nil
	case "upper":
		return strings.ToUpper(match), nil
	case "title":
		if err := nlp.EnglishReady(); err != nil {
			return "", err
		}
		return titleCase.Convert(match), nil
	case "sentence":
		return sentenceCase.Convert(match), nil
	case "simple":
		return strcase.Simple(match), nil
	case "kebab":
		return strcase.Dash(match), nil
	case "snake":
		return strcase.Snake(match), nil
	case "camel":
		return strcase.Camel(match), nil
	case "pascal":
		return strcase.Pascal(match), nil
	}
	return "", fmt.Errorf("unknown edit '%s'", step[0])
}
