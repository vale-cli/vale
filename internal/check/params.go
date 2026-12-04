package check

import (
	"fmt"
	"regexp"
	"strings"
)

// A rule that is not a script has `params` too: values it names, which a
// configuration can set, written into the rule where it says `${name}`.
//
//	params:
//	  punctuation: '.,;:!'
//	tokens:
//	  - '[${punctuation}][ \t]*$'
//
// `Style.Rule[punctuation] = .,;:` is then the whole of a project's
// change, where it was a rule of the project's own with the pattern
// written out again.
//
// In a pattern a value is what it spells and nothing more: a `.` is a
// full stop. A list is any one of its items there, and an empty list
// matches nothing. Anywhere else, a scope or a message, the value is
// written as it is, and a list with commas between its items.

// patternKeys are the keys of a rule whose text is a pattern.
var patternKeys = map[string]bool{
	"tokens": true, "exceptions": true, "raw": true, "token": true,
	"first": true, "second": true, "swap": true, "ignore": true,
}

// fixedKeys say what a rule is, and take no value.
var fixedKeys = map[string]bool{"extends": true, "level": true, "link": true, "params": true, "path": true}

// reParam is where a rule names a value.
var reParam = regexp.MustCompile(`\$\{([A-Za-z][A-Za-z0-9_]*)\}`)

// applyParams writes a rule's parameters into it, and takes them away: the
// rule the decoder reads has none. A script keeps its own, which it reads
// as variables.
func applyParams(generic baseCheck) {
	if extends, _ := generic["extends"].(string); extends == "script" {
		return
	}
	params, ok := generic["params"].(map[string]interface{})
	if !ok {
		return
	}
	delete(generic, "params")
	for key, value := range generic {
		if !fixedKeys[key] {
			generic[key] = withParams(value, params, patternKeys[key])
		}
	}
}

// withParams is a value of a rule with each `${name}` in it filled in.
func withParams(value interface{}, params map[string]interface{}, pattern bool) interface{} {
	switch v := value.(type) {
	case string:
		if !strings.Contains(v, "${") {
			return v
		}
		return reParam.ReplaceAllStringFunc(v, func(found string) string {
			set, named := params[found[2:len(found)-1]]
			if !named {
				return found
			}
			return paramText(set, pattern)
		})
	case []string:
		out := make([]string, len(v))
		for i, item := range v {
			out[i], _ = withParams(item, params, pattern).(string)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(v))
		for i, item := range v {
			out[i] = withParams(item, params, pattern)
		}
		return out
	case map[string]interface{}:
		out := make(map[string]interface{}, len(v))
		for key, item := range v {
			// What a `swap` looks for is its key; what it offers is text.
			if pattern {
				key, _ = withParams(key, params, true).(string)
			}
			out[key] = withParams(item, params, false)
		}
		return out
	}
	return value
}

// paramText is a parameter's value as a rule's text.
func paramText(value interface{}, pattern bool) string {
	list, isList := value.([]interface{})
	if !isList {
		text := fmt.Sprint(value)
		if pattern {
			text = quotePattern(text)
		}
		return text
	}
	items := make([]string, 0, len(list))
	for _, item := range list {
		text := fmt.Sprint(item)
		if pattern {
			text = quotePattern(text)
		}
		items = append(items, text)
	}
	switch {
	case !pattern:
		return strings.Join(items, ", ")
	case len(items) == 0:
		// Any one of none: nothing.
		return "(?!)"
	}
	return strings.Join(items, "|")
}

// quotePattern is text as a pattern that matches it, in a class or out of
// one: a `-` between two characters of a class is otherwise a range.
func quotePattern(text string) string {
	return strings.ReplaceAll(regexp.QuoteMeta(text), "-", `\-`)
}
