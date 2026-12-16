package check

import (
	"reflect"
	"strings"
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
	if err := applyParams(generic); err != nil {
		t.Fatal(err)
	}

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
	if err := applyParams(generic); err != nil {
		t.Fatal(err)
	}
	if _, kept := generic["params"]; !kept || generic["script"] != "x := \"${n}\"" {
		t.Errorf("a script was changed: %#v", generic)
	}
}

// A long value named many times is refused, not written out.
func TestParamsHaveALimit(t *testing.T) {
	raw := make([]interface{}, 5000)
	for i := range raw {
		raw[i] = "${x}"
	}
	generic := baseCheck{
		"extends": "existence",
		"params":  map[string]interface{}{"x": strings.Repeat("a", 100000)},
		"raw":     raw,
	}
	if err := applyParams(generic); err == nil {
		t.Fatal("500 MB of parameters were written into a rule")
	}
}
