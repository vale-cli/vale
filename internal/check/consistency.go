package check

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mitchellh/mapstructure"
	rx "github.com/vale-cli/vale/v3/internal/regex"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

type step struct {
	pattern *rx.Regexp
	subs    []string
}

// Consistency ensures that the keys and values of Either don't both exist.
type Consistency struct {
	Definition `mapstructure:",squash"`
	steps      []step
	// `either` (`map`): A map of `option 1: option 2` pairs, of which only one
	// may appear.
	Either map[string]string
	// `nonword` (`bool`): Removes the default word boundaries (`\b`).
	Nonword bool
	// `ignorecase` (`bool`): Makes all matches case-insensitive.
	Ignorecase bool
	// `first` (`bool`): The option a file uses first is the one it keeps:
	// only the other is reported, each place it appears.
	First bool
	// `options` (`map`): The ways of writing one thing, each with a name,
	// in place of `either`'s pairs: `dash: '^-'`, `asterisk: '^\*'`. A file
	// keeps the one it uses first, and every place another appears is
	// reported.
	Options map[string]string
	// `prefer` (`string`): The option every file is held to, whichever it
	// uses first. A configuration sets it as it sets any rule's value:
	// `Style.Rule[prefer] = dash`.
	Prefer string

	// `as` (`map`): How each option is written, for a fix: `dash: '-'`. A
	// rule's action reads the one the file keeps as `$kept`, so one fix
	// serves whichever that is: `[regex, '[-*+]$', '$kept']`.
	As map[string]string

	// kept is the capture group of the option `prefer` names.
	kept string
	// written is how each option's capture group is written, from `as`.
	written map[string]string
}

// NewConsistency creates a new `consistency`-based rule.
func NewConsistency(cfg *core.Config, generic baseCheck, path string) (Consistency, error) {
	var chkRE string

	rule := Consistency{}
	name, _ := generic["name"].(string)

	err := mapstructure.WeakDecode(generic, &rule)
	if err != nil {
		return rule, readStructureError(err, path)
	}

	err = checkScopes(rule.Scope, path)
	if err != nil {
		return rule, err
	}

	regex := makeRegexp(
		cfg.WordTemplate,
		rule.Ignorecase,
		func() bool { return !rule.Nonword },
		func() string { return "" }, true)

	// The capture-group stem is the rule's base name -- the last segment,
	// since the rule may sit in a subdirectory.
	parts := strings.Split(name, ".")
	chkKey := parts[len(parts)-1]
	count := 0
	// In a fixed order, so the steps run the same way on every run.
	for _, v1 := range slices.Sorted(maps.Keys(rule.Either)) {
		v2 := rule.Either[v1]
		count += 2

		subs := []string{
			fmt.Sprintf("%s%d", chkKey, count),
			fmt.Sprintf("%s%d", chkKey, count+1)}

		chkRE = fmt.Sprintf("(?P<%s>%s)|(?P<%s>%s)", subs[0], v1, subs[1], v2)
		chkRE = fmt.Sprintf(regex, chkRE)

		re, errc := rx.Compile(chkRE)
		if errc != nil {
			return rule, patternError(errc, path, v1, v2)
		}

		rule.Extends = name
		rule.Name = fmt.Sprintf("%s.%s", name, v1)
		rule.steps = append(rule.steps, step{pattern: re, subs: subs})
	}

	if len(rule.Options) > 0 {
		if len(rule.Either) > 0 {
			return rule, core.NewE201FromTarget(
				"a rule has 'options' or 'either', not both", "options", path)
		}
		// One pattern of every option, each a group named for its place
		// among them, in a fixed order.
		var groups, subs []string
		for i, option := range slices.Sorted(maps.Keys(rule.Options)) {
			group := fmt.Sprintf("%s%d", chkKey, i)
			groups = append(groups, fmt.Sprintf("(?P<%s>%s)", group, rule.Options[option]))
			subs = append(subs, group)
			if as, ok := rule.As[option]; ok {
				if rule.written == nil {
					rule.written = map[string]string{}
				}
				rule.written[group] = as
			}
			if option == rule.Prefer {
				rule.kept = group
			}
		}
		if rule.Prefer != "" && rule.kept == "" {
			return rule, core.NewE201FromTarget(fmt.Sprintf(
				"'%s' is not one of the rule's options: %s", rule.Prefer,
				strings.Join(slices.Sorted(maps.Keys(rule.Options)), ", ")), "prefer", path)
		}
		re, errc := rx.Compile(fmt.Sprintf(regex, strings.Join(groups, "|")))
		if errc != nil {
			return rule, patternError(errc, path, slices.Collect(maps.Values(rule.Options))...)
		}
		rule.Extends = name
		rule.Name = name
		rule.First = true
		rule.steps = append(rule.steps, step{pattern: re, subs: subs})
	} else if rule.Prefer != "" {
		return rule, core.NewE201FromTarget(
			"'prefer' names one of a rule's 'options', and this rule has none", "prefer", path)
	}

	return rule, nil
}

// Run looks for inconsistent use of a user-defined regex.
func (o Consistency) Run(blk nlp.Block, f *core.File, cfg *core.Config) ([]core.Alert, error) {
	alerts := []core.Alert{}

	loc := []int{}
	txt := blk.Text

	for _, s := range o.steps {
		// What is written in inline code is not one way or the other, where
		// the rule's scope says `~code`: it is left out before the first is
		// chosen, not after.
		matches := outsideExcluded(blk, o.Definition, s.pattern.FindAllStringSubmatchIndex(txt, -1))
		if o.First {
			found, err := o.runFirst(s, matches, blk, f, cfg)
			if err != nil {
				return alerts, err
			}
			alerts = append(alerts, found...)
			continue
		}
		for _, submat := range matches {
			for idx, mat := range submat {
				if mat != -1 && idx > 0 && idx%2 == 0 {
					loc = []int{mat, submat[idx+1]}
					f.Sequences = append(
						f.Sequences,
						s.pattern.SubexpNames()[idx/2])
				}
			}
		}

		if matches != nil && core.AllStringsInSlice(s.subs, f.Sequences) {
			o.Name = o.Extends

			// Not anchored, deliberately. `loc` is whatever the submatch loop
			// above left behind, which is the *last* match in the block rather
			// than the one being reported; searching for the matched text
			// instead lands on the first occurrence, which is what this check
			// has always reported. Anchoring would promote that leftover into
			// the output. The rule fires at most once per block, so there is
			// nothing to gain by it either.
			a, err := makeAlert(o.Definition, loc, blk, cfg)
			if err != nil {
				return alerts, err
			}
			if IsRaw(blk.Scope) && blk.Offset >= 0 {
				// A block as written is found by where it is: markup has
				// no words to search the page for.
				anchor(&a, blk)
			}
			alerts = append(alerts, a)
		}
	}

	return alerts, nil
}

// runFirst reports each match of the option the file did not use first.
func (o Consistency) runFirst(s step, matches [][]int, blk nlp.Block, f *core.File, cfg *core.Config) ([]core.Alert, error) {
	var alerts []core.Alert
	names := s.pattern.SubexpNames()
	for _, submat := range matches {
		for idx := 2; idx+1 < len(submat); idx += 2 {
			if submat[idx] == -1 {
				continue
			}
			name := names[idx/2]
			f.Sequences = append(f.Sequences, name)

			// The option the rule is held to, or the one the file used first.
			kept := o.kept
			for _, seen := range f.Sequences {
				if kept != "" {
					break
				}
				if slices.Contains(s.subs, seen) {
					kept = seen
				}
			}
			if name == kept {
				continue
			}
			o.Name = o.Extends
			// The fix is to write it the way the file keeps.
			def := o.Definition
			if as, ok := o.written[kept]; ok && len(def.Action.Params) > 0 {
				def.Action.Params = slices.Clone(def.Action.Params)
				for i, param := range def.Action.Params {
					def.Action.Params[i] = strings.ReplaceAll(param, "$kept", literalParams([]string{as})[0])
				}
			}
			a, err := makeAlert(def, []int{submat[idx], submat[idx+1]}, blk, cfg)
			if err != nil {
				return alerts, err
			}
			if blk.Offset >= 0 {
				anchor(&a, blk)
			}
			alerts = append(alerts, a)
		}
	}
	return alerts, nil
}

// Fields provides access to the internal rule definition.
func (o Consistency) Fields() Definition {
	return o.Definition
}

// Pattern is the internal regex pattern used by this rule.
func (o Consistency) Pattern() string {
	return ""
}
