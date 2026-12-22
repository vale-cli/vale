package check

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

const actionScript = `
suggestions := [prefix + "-" + match]
`

func writeActionScript(t *testing.T, path, prefix string) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(path, []byte("prefix := \""+prefix+"\"\n"+actionScript), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func actionTestConfig(t *testing.T, stylesPath string) *core.Config {
	t.Helper()

	cfg, err := core.NewConfig(&core.CLIFlags{IgnoreGlobal: true})
	if err != nil {
		t.Fatal(err)
	}
	cfg.AddStylesPath(stylesPath)

	return cfg
}

func actionTestAlert(scriptName string) core.Alert {
	return core.Alert{
		Action: core.Action{
			Name:   "suggest",
			Params: []string{scriptName},
		},
		Check: "RedHat.NoGerundsInTitles",
		Match: "Running",
	}
}

func TestSuggestActionFindsScriptInStyleDirectory(t *testing.T) {
	stylesPath := t.TempDir()
	scriptName := "NoGerundsInTitles.tengo"
	writeActionScript(t, filepath.Join(stylesPath, "RedHat", scriptName), "style")

	got, err := FixAlert(actionTestAlert(scriptName), actionTestConfig(t, stylesPath))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"style-Running"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
}

func TestSuggestActionPrefersConfigActionsScript(t *testing.T) {
	stylesPath := t.TempDir()
	scriptName := "NoGerundsInTitles.tengo"
	writeActionScript(t, filepath.Join(stylesPath, core.ActionDir, scriptName), "config")
	writeActionScript(t, filepath.Join(stylesPath, "RedHat", scriptName), "style")

	got, err := FixAlert(actionTestAlert(scriptName), actionTestConfig(t, stylesPath))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"config-Running"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
}

func TestSuggestActionRequiresStyleQualifiedCheckForFallback(t *testing.T) {
	stylesPath := t.TempDir()
	scriptName := "NoGerundsInTitles.tengo"
	writeActionScript(t, filepath.Join(stylesPath, "RedHat", scriptName), "style")

	alert := actionTestAlert(scriptName)
	alert.Check = "NoGerundsInTitles"

	_, err := FixAlert(alert, actionTestConfig(t, stylesPath))
	if err == nil {
		t.Fatal("expected missing script error")
	}
}

func TestCheckAction(t *testing.T) {
	stylesPath := t.TempDir()
	writeActionScript(t, filepath.Join(stylesPath, "RedHat", "Present.tengo"), "x")
	cfg := actionTestConfig(t, stylesPath)

	cases := []struct {
		name   string
		action core.Action
		want   string
	}{
		{"none", core.Action{}, ""},
		{"replace", core.Action{Name: "replace", Params: []string{"x"}}, ""},
		{"replace bare", core.Action{Name: "replace"}, ""}, // a warning
		{"remove", core.Action{Name: "remove"}, ""},
		{"unknown", core.Action{Name: "nothing"}, "unknown action 'nothing'"},
		{"convert", core.Action{Name: "convert", Params: []string{"simple"}}, ""},
		{"convert bare", core.Action{Name: "convert"}, "'convert' takes one parameter: simple"},
		{"suggest script", core.Action{Name: "suggest", Params: []string{"Present.tengo"}}, ""},
		{"suggest spellings", core.Action{Name: "suggest", Params: []string{"spellings"}}, "'spellings' needs a rule that extends 'spelling'"},
		{"suggest bare", core.Action{Name: "suggest"}, "'suggest' takes one parameter"},
		{"suggest missing", core.Action{Name: "suggest", Params: []string{"Absent.tengo"}}, "script 'Absent.tengo' not found"},
		{"edit trim", core.Action{Name: "edit", Params: []string{"trim_right", ".?!"}}, ""},
		{"edit bare", core.Action{Name: "edit"}, "'edit' needs an operation"},
		{"edit unknown", core.Action{Name: "edit", Params: []string{"strip", ".?!"}}, "unknown edit 'strip'"},
		{"edit arity", core.Action{Name: "edit", Params: []string{"regex", "a"}}, "'regex' takes 2 parameter(s)"},
		{"edit bad regex", core.Action{Name: "edit", Params: []string{"regex", "(", "x"}}, "error parsing regexp: missing closing ) in `(`"},
		{"edit bad index", core.Action{Name: "edit", Params: []string{"split", " ", "one"}}, "'split' index 'one' is not a number"},
		{"edit negative index", core.Action{Name: "edit", Params: []string{"split", " ", "-1"}}, "'split' index '-1' is negative"},
		{"edit pipeline", core.Action{Name: "edit", Params: []string{"trim_right", "!", "lower", "wrap", "`"}}, ""},
		{"edit pipeline short", core.Action{Name: "edit", Params: []string{"lower", "wrap"}}, "'wrap' takes 1 parameter(s)"},
		{"edit pipeline unknown", core.Action{Name: "edit", Params: []string{"lower", "shout"}}, "unknown edit 'shout'"},
	}
	for _, tc := range cases {
		err := checkAction(cfg, Existence{Definition: Definition{
			Name: "RedHat.Rule", Action: tc.action}})
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	strict := &core.Config{Flags: &core.CLIFlags{NoSkip: true}}
	err := checkAction(strict, Existence{Definition: Definition{
		Name: "RedHat.Rule", Action: core.Action{Name: "replace"}}})
	if err == nil || err.Error() != "'replace' needs a parameter" {
		t.Errorf("replace bare with --no-skip: got %v", err)
	}
}

func TestSpellingAcceptsBareSuggest(t *testing.T) {
	rule := Spelling{Definition: Definition{Name: "T.S", Action: core.Action{Name: "suggest"}}}
	if err := checkAction(nil, rule); err != nil {
		t.Errorf("a spelling rule's bare suggest was refused: %v", err)
	}
}

func TestRuleLoadRejectsBadAction(t *testing.T) {
	mgr, sp := managerWithStyles(t, map[string]string{
		"T/Bad.yml": "extends: existence\nmessage: \"'%s' -> '%s'\"\n" +
			"action:\n  name: edit\n  params:\n    - strip\n    - '.?!'\ntokens:\n  - foo\n",
	})

	err := mgr.AddRuleFromFile("T.Bad", filepath.Join(sp, "T", "Bad.yml"))
	if err == nil {
		t.Fatal("expected a load error")
	}
	for _, want := range []string{"E201", "T/Bad.yml", "unknown edit 'strip'"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err.Error(), want)
		}
	}
}

func TestFixAlertGuards(t *testing.T) {
	cases := []struct {
		action core.Action
		want   string
	}{
		{core.Action{Name: "convert"}, "no parameters"},
		{core.Action{Name: "convert", Params: []string{"upper"}}, "unknown conversion 'upper'"},
		{core.Action{Name: "edit", Params: []string{"strip", "!"}}, "unknown edit 'strip'"},
		{core.Action{Name: "edit", Params: []string{"trim"}}, "'trim' takes 1 parameter(s)"},
	}
	for _, tc := range cases {
		_, err := FixAlert(core.Alert{Match: "x", Action: tc.action}, nil)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%v: got %v, want %q", tc.action, err, tc.want)
		}
	}
}

func TestEditRegexUsesRuleEngine(t *testing.T) {
	got, err := FixAlert(core.Alert{Match: "qux", Action: core.Action{
		Name: "edit", Params: []string{"regex", "(?<=q)ux", "UX"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"qUX"}) {
		t.Errorf("got %v", got)
	}
}

func TestEditOperations(t *testing.T) {
	cases := []struct {
		match  string
		params []string
		want   string
	}{
		{"foo!", []string{"trim_right", "!"}, "foo"},
		{"  foo", []string{"trim_left", " "}, "foo"},
		{"*foo*", []string{"trim", "*"}, "foo"},
		{"the the", []string{"truncate", " "}, "the"}, //nolint:dupword
		{"a-b-c", []string{"split", "-", "2"}, "c"},
		{"snake_case", []string{"regex", `(\w+)_(\w+)`, "$1-$2"}, "snake-case"},
		{"endpoint's", []string{"replace", "'", ""}, "endpoints"},
		{"Overview.", []string{"remove", ".?!"}, "Overview"},
		{"a—b", []string{"remove", " "}, "a—b"},
	}
	for _, tc := range cases {
		got, err := FixAlert(core.Alert{Match: tc.match,
			Action: core.Action{Name: "edit", Params: tc.params}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, []string{tc.want}) {
			t.Errorf("%v on %q: got %v, want %q", tc.params, tc.match, got, tc.want)
		}
	}
}

func TestSuggestScriptCompilesOnce(t *testing.T) {
	stylesPath := t.TempDir()
	path := filepath.Join(stylesPath, core.ActionDir, "Once.tengo")
	writeActionScript(t, path, "one")
	cfg := actionTestConfig(t, stylesPath)

	for _, match := range []string{"Alpha", "Beta"} {
		alert := actionTestAlert("Once.tengo")
		alert.Match = match

		got, err := FixAlert(alert, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, []string{"one-" + match}) {
			t.Errorf("got %v", got)
		}
	}

	if _, ok := scripts.Load(core.FindConfigAsset(cfg, "Once.tengo", core.ActionDir)); !ok {
		t.Error("script was not cached")
	}
}

func TestResolveFix(t *testing.T) {
	a := core.Alert{Check: "T.R", Match: "foo!",
		Action: core.Action{Name: "edit", Params: []string{"trim_right", "!"}}}
	if err := resolveFix(&a, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Suggestions, []string{"foo"}) {
		t.Errorf("got %v", a.Suggestions)
	}

	bare := core.Alert{Check: "T.R", Match: "foo"}
	if err := resolveFix(&bare, nil); err != nil || bare.Suggestions != nil {
		t.Errorf("an alert without an action was touched: %v %v", err, bare.Suggestions)
	}
}

func TestCapitalizationCarriesSuggestion(t *testing.T) {
	cfg, err := core.NewConfig(&core.CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}

	rule, err := NewCapitalization(cfg, baseCheck{
		"extends": "capitalization",
		"message": "'%s' should be '%s'.",
		"match":   "$title",
		"action":  map[string]interface{}{"name": "replace"},
	}, "T/Title.yml")
	if err != nil {
		t.Fatal(err)
	}

	alerts, err := rule.Run(nlp.NewBlock("", "a title here", ""), nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 {
		t.Fatalf("got %d alerts, want 1", len(alerts))
	}
	if !reflect.DeepEqual(alerts[0].Suggestions, []string{"A Title Here"}) {
		t.Errorf("got %v", alerts[0].Suggestions)
	}
}

func TestEditSteps(t *testing.T) {
	got, err := editSteps([]string{"trim_right", "!", "lower", "replace", "a", "b", "title"})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"trim_right", "!"}, {"lower"}, {"replace", "a", "b"}, {"title"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	// An argument that happens to name an operation is still an argument.
	got, err = editSteps([]string{"replace", "lower", "upper"})
	if err != nil || len(got) != 1 {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestEditPipeline(t *testing.T) {
	cases := []struct {
		match  string
		params []string
		want   string
	}{
		{"Wow!", []string{"trim_right", "!", "lower"}, "wow"},
		{"foo", []string{"wrap", "`"}, "`foo`"},
		{"`foo`", []string{"unwrap", "`"}, "foo"},
		{"foo", []string{"prefix", "“", "suffix", "”"}, "“foo”"},
		{"the api", []string{"upper"}, "THE API"},
		{"THE API", []string{"lower"}, "the api"},
		{"a title here", []string{"title"}, "A Title Here"},
		{"A Title Here", []string{"sentence"}, "A title here"},
		{"Questions & Answers For $100", []string{"sentence"}, "Questions & answers for $100"},
		{"FooBar", []string{"simple"}, "foo bar"},
		{"FooBar", []string{"kebab"}, "foo-bar"},
		{"FooBar", []string{"snake"}, "foo_bar"},
		{"foo bar", []string{"camel"}, "fooBar"},
		{"foo bar", []string{"pascal"}, "FooBar"},
		{"Section Title.", []string{"trim_right", ".", "sentence", "wrap", "*"}, "*Section title*"},
	}
	for _, tc := range cases {
		got, err := FixAlert(core.Alert{Match: tc.match,
			Action: core.Action{Name: "edit", Params: tc.params}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, []string{tc.want}) {
			t.Errorf("%v on %q: got %v, want %q", tc.params, tc.match, got, tc.want)
		}
	}
}

func TestNestedEditParamsFlatten(t *testing.T) {
	mgr, sp := managerWithStyles(t, map[string]string{
		"T/Steps.yml": "extends: existence\nmessage: \"'%s' -> '%s'\"\n" +
			"action:\n  name: edit\n  params:\n    - [trim_right, '!']\n    - [lower]\n" +
			"    - [wrap, '`']\ntokens:\n  - 'Wow!'\n",
	})

	path := filepath.Join(sp, "T", "Steps.yml")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rule, _, err := mgr.compileCheck(content, "T.Steps", path)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"trim_right", "!", "lower", "wrap", "`"}
	got := rule.Fields().Action.Params
	if !reflect.DeepEqual(got, want) {
		t.Errorf("params = %v, want %v", got, want)
	}
}

// A vocabulary term as close as any dictionary word is suggested first, as
// the vocabulary spells it.
func TestSuggestForPrefersVocabulary(t *testing.T) {
	bare, sp := managerWithStyles(t, map[string]string{
		"T/Spelling.yml": "extends: spelling\nmessage: \"'%s'?\"\nlevel: error\n",
	})
	mgr, err := NewManager(bare.Config)
	if err != nil {
		t.Fatal(err)
	}
	if err = mgr.AddRuleFromFile("T.Spelling", filepath.Join(sp, "T", "Spelling.yml")); err != nil {
		t.Fatal(err)
	}
	rule := mgr.Rules()["T.Spelling"].(Spelling)

	plain := rule.SuggestFor("kubadm", nil)
	if len(plain) > 0 && plain[0] == "kubeadm" {
		t.Fatal("the dictionary knows kubeadm; the test proves nothing")
	}

	mgr.Config.AcceptedTokens = []string{"kubeadm"}
	got := rule.SuggestFor("kubadm", mgr.Config)
	if len(got) == 0 || got[0] != "kubeadm" {
		t.Errorf("SuggestFor = %v, want kubeadm first", got)
	}
	for i, w := range got {
		for _, later := range got[i+1:] {
			if w == later {
				t.Errorf("SuggestFor repeats %q: %v", w, got)
			}
		}
	}
}

// A `nosuggest` term is accepted but never suggested.
func TestSuggestForSkipsNoSuggest(t *testing.T) {
	bare, sp := managerWithStyles(t, map[string]string{
		"T/Spelling.yml": "extends: spelling\nmessage: \"'%s'?\"\nlevel: error\n",
	})
	mgr, err := NewManager(bare.Config)
	if err != nil {
		t.Fatal(err)
	}
	if err = mgr.AddRuleFromFile("T.Spelling", filepath.Join(sp, "T", "Spelling.yml")); err != nil {
		t.Fatal(err)
	}
	rule := mgr.Rules()["T.Spelling"].(Spelling)

	mgr.Config.AcceptedTokens = []string{"kubeadm"}
	mgr.Config.Vocabularies["Proj"] = &core.Vocabulary{
		Accepted: []string{"kubeadm"}, NoSuggest: []string{"kubeadm"}}
	for _, w := range rule.SuggestFor("kubadm", mgr.Config) {
		if w == "kubeadm" {
			t.Errorf("SuggestFor offered a nosuggest term")
		}
	}
}

func TestSuggestScriptRunsOutOfTime(t *testing.T) {
	// A script that never returns is an error naming it, not a fix that
	// never comes.
	actionTimeout = 50 * time.Millisecond
	t.Cleanup(func() { actionTimeout = tengoTimeout })

	stylesPath := t.TempDir()
	scriptName := "Loop.tengo"
	path := filepath.Join(stylesPath, "RedHat", scriptName)
	if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("suggestions := []\nfor { }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := FixAlert(actionTestAlert(scriptName), actionTestConfig(t, stylesPath))
	if err == nil || !strings.Contains(err.Error(), "'Loop.tengo' did not finish within 50ms") {
		t.Fatalf("got %v, want a timeout naming the script", err)
	}
}

func TestSuggestScriptIsNamedInsideItsStyle(t *testing.T) {
	root := t.TempDir()
	stylesPath := filepath.Join(root, "styles")
	writeActionScript(t, filepath.Join(root, "Outside.tengo"), "outside")
	if err := os.MkdirAll(filepath.Join(stylesPath, "RedHat"), os.ModePerm); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"../../Outside.tengo", filepath.Join(root, "Outside.tengo")} {
		got, err := FixAlert(actionTestAlert(name), actionTestConfig(t, stylesPath))
		if err == nil {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestRuleLoadRejectsBrokenActionScript(t *testing.T) {
	mgr, sp := managerWithStyles(t, map[string]string{
		"T/Broken.yml": "extends: existence\nmessage: x\naction:\n  name: suggest\n" +
			"  params:\n    - Broken.tengo\ntokens:\n  - foo\n",
		"T/Broken.tengo": "suggestions := [",
	})

	err := mgr.AddRuleFromFile("T.Broken", filepath.Join(sp, "T", "Broken.yml"))
	if err == nil || !strings.Contains(err.Error(), "E201") ||
		!strings.Contains(err.Error(), "script 'Broken.tengo'") {
		t.Errorf("got %v, want an E201 naming the script", err)
	}
}

// An action that has no answer for one match leaves that alert without a
// suggestion; asked for the fix alone, it says why.
func TestMatchWithNoFixIsStillReported(t *testing.T) {
	stylesPath := t.TempDir()
	path := filepath.Join(stylesPath, "T", "Fails.tengo")
	if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("parts := [match]\nsuggestions := [parts[1].x + 1]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := actionTestConfig(t, stylesPath)

	for _, action := range []core.Action{
		{Name: "edit", Params: []string{"split", ", ", "1"}},
		{Name: "suggest", Params: []string{"Fails.tengo"}},
	} {
		def := Definition{Name: "T.R", Message: "'%s'", Action: action}
		a, err := alertFor(def, []int{0, 3}, "foo", cfg)
		if err != nil || a.Match != "foo" || len(a.Suggestions) != 0 {
			t.Errorf("%v: got %+v, %v", action, a, err)
		}
		if _, err = FixAlert(a, cfg); err == nil {
			t.Errorf("%v: FixAlert gave no reason", action)
		}
	}
}

func TestFixAlertWithoutAction(t *testing.T) {
	got, err := FixAlert(core.Alert{Match: "x"}, nil)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("got %v, %v, want an empty list", got, err)
	}
}

// A replacement a rule fills in is text, dollars and all: the alert, asked
// for its fix again, gives the one it was reported with.
func TestFilledReplacementKeepsDollars(t *testing.T) {
	bare, sp := managerWithStyles(t, map[string]string{
		"T/Swap.yml": "extends: substitution\nmessage: \"'%s' not '%s'\"\naction:\n  name: replace\n" +
			"swap:\n  five bucks: $5\n",
		"T/Title.yml": "extends: capitalization\nmessage: \"'%s' '%s'\"\naction:\n  name: replace\n" +
			"match: $title\n",
		"T/Explicit.yml": "extends: substitution\nmessage: \"'%s' not '%s'\"\n" +
			"action:\n  name: replace\n  params:\n    - <$0>\nswap:\n  five bucks: x\n",
	})
	mgr, err := NewManager(bare.Config)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ rule, text, want string }{
		{"Swap", "five bucks", "$5"},
		{"Title", "Pay $100 Per Month", "Pay $100 per Month"},
		{"Explicit", "five bucks", "<five bucks>"},
	} {
		if err = mgr.AddRuleFromFile("T."+tc.rule, filepath.Join(sp, "T", tc.rule+".yml")); err != nil {
			t.Fatal(err)
		}
		alerts, runErr := mgr.Rules()["T."+tc.rule].Run(nlp.NewBlock("", tc.text, ""), &core.File{}, mgr.Config)
		if runErr != nil || len(alerts) != 1 {
			t.Fatalf("%s: got %v, %v", tc.rule, alerts, runErr)
		}
		again, fixErr := FixAlert(alerts[0], mgr.Config)
		if fixErr != nil {
			t.Fatal(fixErr)
		}
		want := []string{tc.want}
		if !reflect.DeepEqual(alerts[0].Suggestions, want) || !reflect.DeepEqual(again, want) {
			t.Errorf("%s: reported %q, fixed %q, want %q", tc.rule, alerts[0].Suggestions, again, want)
		}
	}
}
