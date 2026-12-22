package check

import (
	"fmt"
	"strings"

	"github.com/jdkato/prose/v3/strcase"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
	rx "github.com/vale-cli/vale/v3/internal/regex"
)

// Capitalization checks the case of a string.
type Capitalization struct {
	Definition `mapstructure:",squash"`
	// `match` (`string`): $title, $sentence, $lower, $upper, or a pattern.
	Match string
	Check func(s string, re *rx.Regexp) (string, bool)
	// `style` (`string`): AP or Chicago; only applies when match is set to
	// $title.
	Style string
	// `exceptions` (`array`): An array of strings to be ignored.
	Exceptions []string
	// `indicators` (`array`): An array of suffixes that indicate the next
	// token should be ignored.
	Indicators []string
	// `threshold` (`float`): The minimum proportion of words that must be
	// (un)capitalized for a sentence to be considered correct.
	Threshold float64
	// `vocab` (`boolean`): If `true`, use the user's `Vocab` as a list of
	// exceptions.
	Vocab bool
	// `prefix` (`string`): A prefix to be ignored when checking for
	// capitalization.
	Prefix string

	exceptRe *rx.Regexp
}

// NewCapitalization creates a new `capitalization`-based rule.
func NewCapitalization(cfg *core.Config, generic baseCheck, path string) (Capitalization, error) {
	rule := Capitalization{Vocab: true}

	err := decodeRule(generic, &rule)
	if err != nil {
		return rule, readStructureError(err, path)
	}

	err = checkScopes(rule.Scope, path)
	if err != nil {
		return rule, err
	}

	re, err := updateExceptions(cfg, rule.Exceptions, cfg.AcceptedTokens, rule.Vocab)
	if err != nil {
		return rule, patternError(err, path, rule.Exceptions...)
	}
	rule.exceptRe = re

	// NOTE: This is OK since setting `Threshold` to 0 would mean that the rule
	// would never trigger. In other words, we wouldn't want the default to be
	// 0 because that would be equivalent to disabling the rule.
	//
	// Also, we chose a default of 0.8 because it matches the behavior of the
	// original implementation (pre-threshold).
	if rule.Threshold == 0 {
		rule.Threshold = 0.8
	}

	if rule.Vocab {
		rule.Exceptions = append(rule.Exceptions, cfg.AcceptedTokens...)
	}

	if check := rule.caseCheck(rule.Exceptions); check != nil {
		rule.Check = check
	} else if f, ok := varToFunc[rule.Match]; ok {
		rule.Check = f
	} else {
		re2, errc := rx.Compile(rule.Match)
		if errc != nil {
			return rule, patternError(errc, path, rule.Match)
		}
		rule.Check = func(s string, r *rx.Regexp) (string, bool) {
			return re2.String(), re2.MatchStringStd(s) || isMatch(r, s)
		}
	}

	return rule, nil
}

// caseCheck is the check for `$title` or `$sentence` with exceptions as
// its vocabulary, or nil for any other match.
func (c Capitalization) caseCheck(exceptions []string) func(string, *rx.Regexp) (string, bool) {
	switch c.Match {
	case "$title":
		style := strcase.APStyle
		if c.Style == "Chicago" {
			style = strcase.ChicagoStyle
		}
		tc := strcase.NewTitleConverter(
			style,
			strcase.UsingVocab(exceptions),
			strcase.UsingPrefix(c.Prefix),
		)
		return func(s string, re *rx.Regexp) (string, bool) {
			return title(s, re, tc, c.Threshold)
		}
	case "$sentence":
		sc := strcase.NewSentenceConverter(
			strcase.UsingVocab(exceptions),
			strcase.UsingPrefix(c.Prefix),
			strcase.UsingIndicator(wasIndicator(c.Indicators)),
		)
		return func(s string, re *rx.Regexp) (string, bool) {
			return sentence(s, re, sc, c.Threshold)
		}
	}
	return nil
}

// capVocab is a capitalization rule's exceptions with a file's section
// vocabularies added, built once per rule and set of vocabularies.
type capVocab struct {
	exceptions []string
	exceptRe   *rx.Regexp
	check      func(string, *rx.Regexp) (string, bool)
}

// forSections returns the rule's exceptions with the terms f's sections
// accept, or nil when there are none to add.
func (c Capitalization) forSections(cfg *core.Config, f *core.File) *capVocab {
	if !c.Vocab || f == nil || cfg == nil || len(f.Vocab) == 0 {
		return nil
	}
	key := "capitalization\x00" + c.Name + "\x00" + strings.Join(f.Vocab, "\x00")
	v := cfg.Cached(key, func() any {
		extra := sectionTerms(cfg, f)
		if len(extra) == 0 {
			return (*capVocab)(nil)
		}
		exceptions := append(append([]string{}, c.Exceptions...), extra...)
		re, err := updateExceptions(cfg, append([]string{}, exceptions...), nil, false)
		if err != nil {
			return (*capVocab)(nil)
		}
		check := c.caseCheck(exceptions)
		if check == nil {
			check = c.Check
		}
		return &capVocab{exceptions: exceptions, exceptRe: re, check: check}
	})
	return v.(*capVocab) //nolint:errcheck // only *capVocab is stored
}

// Run checks the capitalization style of the provided text.
func (c Capitalization) Run(blk nlp.Block, f *core.File, cfg *core.Config) ([]core.Alert, error) {
	alerts := []core.Alert{}

	check, exceptions, exceptRe := c.Check, c.Exceptions, c.exceptRe
	if cv := c.forSections(cfg, f); cv != nil {
		check, exceptions, exceptRe = cv.check, cv.exceptions, cv.exceptRe
	}
	if f != nil && !nlp.IsEnglish(f.NLP.Lang) {
		switch c.Match {
		case "$title":
			// Title case is an English convention; there is nothing to
			// hold a German heading to.
			warnOnce(c.Name+":"+f.NLP.Lang, fmt.Sprintf(
				"%s matches $title, which is English only; it skips files in '%s'", c.Name, f.NLP.Lang))
			return alerts, nil
		case "$sentence":
			// Sentence case elsewhere keeps what the language capitalizes:
			// every noun, in German. The tagger says which words those are,
			// and they join the exceptions for this heading.
			if nouns, err := nounsIn(blk.Text, &f.NLP); err == nil && len(nouns) > 0 {
				sc := strcase.NewSentenceConverter(
					strcase.UsingVocab(append(append([]string{}, exceptions...), nouns...)),
					strcase.UsingPrefix(c.Prefix),
					strcase.UsingIndicator(wasIndicator(c.Indicators)),
				)
				check = func(s string, re *rx.Regexp) (string, bool) {
					return sentence(s, re, sc, c.Threshold)
				}
			}
		}
	}

	if c.Match == "$title" {
		if err := nlp.EnglishReady(); err != nil {
			return alerts, err
		}
	}

	expected, matched := check(blk.Text, exceptRe)
	if !matched {
		action := c.Fields().Action
		if action.Name == "replace" && len(action.Params) == 0 {
			// We can only do this for non-regex case styles:
			if c.Match == "$title" || c.Match == "$sentence" {
				action.Params = literalParams([]string{expected})
			}
		}
		pos := []int{0, nlp.StrLen(blk.Text)}

		a, err := makeAlert(c.Definition, pos, blk, cfg)
		if err != nil {
			return alerts, err
		}

		a.Message, a.Description = formatMessages(c.Message,
			c.Description, blk.Text, expected)
		// Set after makeAlert, so `matchcase` cannot reach it. That is
		// deliberate: this rule decides the case, and re-casing its suggestion
		// to match the text it is correcting would undo the correction.
		a.Action = action
		if action.Name == "replace" {
			if err = resolveFix(&a, cfg); err != nil {
				return alerts, err
			}
		}

		anchor(&a, blk)
		alerts = append(alerts, a)
	}

	return alerts, nil
}

// Fields provides access to the internal rule definition.
func (c Capitalization) Fields() Definition {
	return c.Definition
}

// Pattern is the internal regex pattern used by this rule.
func (c Capitalization) Pattern() string {
	return ""
}
