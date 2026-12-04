package check

import (
	"reflect"
	"testing"
)

// A rule's parameters are written into it where it names them: as what
// they spell in a pattern, and as they are anywhere else.
func TestApplyParams(t *testing.T) {
	generic := baseCheck{
		"extends": "existence",
		"message": "No '${marks}' here, at level ${level}.",
		"scope":   "raw & doc(h${level})",
		"params": map[string]interface{}{
			"marks": ".-]", "level": 2,
			"names": []interface{}{"a.b", "c"}, "none": []interface{}{},
		},
		"tokens":     []interface{}{`[${marks}]$`, `(?:${names})`, `x(?:${none})`, `${other}`},
		"exceptions": []string{`${names}`},
		"swap":       map[string]interface{}{`${names}`: "${names}"},
	}
	applyParams(generic)

	want := baseCheck{
		"extends":    "existence",
		"message":    "No '.-]' here, at level 2.",
		"scope":      "raw & doc(h2)",
		"tokens":     []interface{}{`[\.\-\]]$`, `(?:a\.b|c)`, `x(?:(?!))`, `${other}`},
		"exceptions": []string{`a\.b|c`},
		"swap":       map[string]interface{}{`a\.b|c`: "a.b, c"},
	}
	if !reflect.DeepEqual(generic, want) {
		t.Errorf("got  %#v\nwant %#v", generic, want)
	}
}

// A script's parameters are its variables, and stay.
func TestApplyParamsLeavesAScript(t *testing.T) {
	generic := baseCheck{"extends": "script", "script": "x := \"${n}\"", "params": map[string]interface{}{"n": 1}}
	applyParams(generic)
	if _, kept := generic["params"]; !kept || generic["script"] != "x := \"${n}\"" {
		t.Errorf("a script was changed: %#v", generic)
	}
}
