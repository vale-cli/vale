package check

import (
	"strings"
	"testing"
)

func TestRequireFields(t *testing.T) {
	cases := []struct {
		extends string
		rule    baseCheck
		want    string // "" for a rule that has what it needs
	}{
		{"existence", baseCheck{}, "'existence' needs 'tokens' or 'raw'"},
		{"existence", baseCheck{"tokens": []interface{}{}}, "'existence' needs 'tokens' or 'raw'"},
		{"existence", baseCheck{"raw": []interface{}{"x"}}, ""},
		{"substitution", baseCheck{"swap": map[string]interface{}{}}, "'substitution' needs 'swap'"},
		{"substitution", baseCheck{"swap": map[string]interface{}{"a": "b"}}, ""},
		{"capitalization", baseCheck{"match": "  "}, "'capitalization' needs 'match'"},
		{"occurrence", baseCheck{"token": "x"}, "'occurrence' needs 'max' or 'min'"},
		{"occurrence", baseCheck{"token": "x", "max": 3}, ""},
		{"conditional", baseCheck{"first": "x"}, "'conditional' needs 'second'"},
		{"metric", baseCheck{}, "'metric' needs 'formula'"},
		{"readability", baseCheck{"metrics": []interface{}{"SMOG"}, "grade": 0}, ""},
		{"spelling", baseCheck{}, ""},
	}
	for _, c := range cases {
		err := requireFields(c.extends, c.rule, "Rule.yml")
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s %v: unexpected error %v", c.extends, c.rule, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s %v: expected %q, got %v", c.extends, c.rule, c.want, err)
		}
	}
}

func TestRepeatedKeyKeepsTheLaterValue(t *testing.T) {
	body := "extends: substitution\nmessage: m\nscope: heading\nscope: text\nswap:\n  a: b\n  a: c\n  d: e\n"

	generic, err := parse(nil, []byte(body), "Twice.yml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	swap, _ := generic["swap"].(map[string]interface{})
	if generic["scope"] != "text" || swap["a"] != "c" || swap["d"] != "e" || len(swap) != 2 {
		t.Errorf("got scope %v, swap %v", generic["scope"], swap)
	}

	// Anything else the decoder refuses is still an error.
	if _, err = parse(nil, []byte("extends: existence\nmessage: [\n"), "Bad.yml"); err == nil {
		t.Error("expected an error for a file that doesn't parse")
	}
}
