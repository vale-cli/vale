package check

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// A script's regex has lookarounds and backreferences, and reports bytes.
func TestValeRegex(t *testing.T) {
	cfg, root := styleTree(t, nil)
	for name, c := range map[string]struct{ script, text, want string }{
		"a lookbehind": {
			`re := vale.regex("(?<!very )good")
matches := []
for m in re.find(scope) { matches = append(matches, {begin: m[0].begin, end: m[0].end}) }`,
			"very good, so good", "good@14",
		},
		"a backreference": {
			`re := vale.regex("\\b(\\w+) \\1\\b")
matches := []
for m in re.find(scope) { matches = append(matches, {begin: m[1].begin, end: m[1].end}) }`,
			"it is is so", "is@3", //nolint:dupword // the repeat is the test
		},
		"bytes after a wide character": {
			`matches := []
for m in vale.regex("(?<=é )b+").find(scope) { matches = append(matches, {begin: m[0].begin, end: m[0].end}) }`,
			"日本 é bb", "bb@10",
		},
		"a limit, and a group left out": {
			`matches := []
for m in vale.regex("(a)|(b)").find(scope, 2) {
  if is_undefined(m[1]) { matches = append(matches, {begin: m[2].begin, end: m[2].end}) }
}`,
			"a b b", "b@2",
		},
		"match": {
			`matches := vale.regex("^(?!draft)").match(scope) ? [] : [{begin: 0, end: 5}]`,
			"draft one", "draft@0",
		},
	} {
		s, err := importing(cfg, filepath.Join(root, "House", "R.yml"), "vale := import(\"vale\")\n"+c.script+"\n")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		alerts, err := s.Run(nlp.Block{Text: c.text}, nil, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got []string
		for _, a := range alerts {
			got = append(got, a.Match+"@"+strconv.Itoa(a.Span[0]))
		}
		if strings.Join(got, ",") != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}

	s, err := importing(cfg, filepath.Join(root, "House", "E.yml"), "vale := import(\"vale\")\nre := vale.regex(\"(\")\nmatches := []\n")
	if err == nil {
		_, err = s.Run(nlp.Block{Text: "text"}, nil, nil)
	}
	if err == nil || !strings.Contains(err.Error(), "regex") {
		t.Errorf("a pattern that does not compile: %v", err)
	}
}

// A pattern compiled in a rule's setup is there for every block.
func TestValeRegexInSetup(t *testing.T) {
	cfg, root := styleTree(t, nil)
	s, err := NewScript(cfg, baseCheck{
		"extends": "script", "message": "m",
		"setup":  "vale := import(\"vale\")\nre := vale.regex(\"(?<=the )cat\")\n",
		"script": "matches := []\nfor m in re.find(scope) { matches = append(matches, {begin: m[0].begin, end: m[0].end}) }\n",
	}, filepath.Join(root, "House", "S.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"the cat", "a cat and the cat"} {
		alerts, rerr := s.Run(nlp.Block{Text: text}, nil, nil)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(alerts) != 1 || alerts[0].Match != "cat" {
			t.Errorf("%q: alerts = %+v", text, alerts)
		}
	}
}

// A group that took no part in a match is undefined, not an error.
func TestScriptFindLeavesAnUnmatchedGroupUndefined(t *testing.T) {
	cfg, root := styleTree(t, nil)
	s, err := importing(cfg, filepath.Join(root, "House", "G.yml"),
		"text := import(\"text\")\nmatches := []\nm := text.re_find(`(a)|(b)`, scope, 1)\n"+
			"if is_undefined(m[0][1]) { matches = [{begin: m[0][2].begin, end: m[0][2].end}] }\n")
	if err != nil {
		t.Fatal(err)
	}
	alerts, err := s.Run(nlp.Block{Text: "b"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || alerts[0].Match != "b" {
		t.Errorf("alerts = %+v", alerts)
	}
}
