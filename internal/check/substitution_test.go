package check

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

func makeSubstitution(def baseCheck) (*Substitution, error) {
	cfg, err := core.NewConfig(&core.CLIFlags{})
	if err != nil {
		return nil, err
	}

	rule, err := NewSubstitution(cfg, def, "")
	if err != nil {
		return nil, err
	}

	return &rule, nil
}

func TestConvertGroups(t *testing.T) {
	converted, err := convertCaptureGroups("change in(?: )?to the (.*) directory")
	if err != nil {
		t.Fatal(err)
	}

	expected := "change in(?: )?to the (?:.*) directory"
	if converted != expected {
		t.Fatalf("Expected '%s', got '%s'", expected, converted)
	}
}

func TestIsDeterministic(t *testing.T) {
	swap := map[string]interface{}{
		"extends":    "substitution",
		"name":       "Vale.Terms",
		"level":      "error",
		"message":    "Use '%s' instead of '%s'.",
		"scope":      "text",
		"ignorecase": true,
		"swap": map[string]string{
			"emnify iot supernetwork": "emnify IoT SuperNetwork",
			"emnify":                  "emnify",
		},
	}

	text := "EMnify IoT SuperNetwork"
	for i := 0; i < 100; i++ {
		rule, err := makeSubstitution(swap)
		if err != nil {
			t.Fatal(err)
		}

		actual, err := rule.Run(nlp.NewBlock(text, text, "text"), &core.File{}, &core.Config{})
		if err != nil {
			t.Fatal(err)
		}

		if len(actual) != 1 {
			t.Fatalf("expected 1 alert, found %d", len(actual))
		} else if actual[0].Match != "EMnify IoT SuperNetwork" {
			t.Fatalf("Loop %d: expected 'EMnify IoT SuperNetwork', found '%s'", i, actual[0].Match)
		}
	}
}

func TestRegex(t *testing.T) {
	swap := map[string]interface{}{
		"extends":    "substitution",
		"name":       "Vale.Terms",
		"level":      "error",
		"message":    "Use '%s' instead of '%s'.",
		"scope":      "text",
		"ignorecase": true,
		"swap": map[string]string{
			`(?:foo|bar)`: "sub",
		},
	}
	text := "foo"
	rule, err := makeSubstitution(swap)
	if err != nil {
		t.Fatal(err)
	}

	actual, err := rule.Run(nlp.NewBlock(text, text, "text"), &core.File{}, &core.Config{})
	if err != nil {
		t.Fatal(err)
	}

	expected := "Use 'sub' instead of 'foo'."
	message := actual[0].Message
	if message != expected {
		t.Fatalf("Expected message `%s`, got `%s`", expected, message)
	}
}

func TestSharedLookaround(t *testing.T) {
	tests := []struct {
		name  string
		terms []string
		want  string
	}{
		{"hoisted", []string{`(?<=\b(?:have|has)\s)went\b`, `(?<=\b(?:have|has)\s)ate\b`},
			`(?<=\b(?:have|has)\s)`},
		{"differing assertions", []string{`(?<=have\s)went\b`, `(?<=has\s)ate\b`}, ""},
		{"one term", []string{`(?<=have\s)went\b`}, ""},
		{"no assertion", []string{`went\b`, `ate\b`}, ""},
		{"not leading", []string{`a(?=b)`, `a(?=c)`}, ""},
		{"capturing", []string{`(?<=(have)\s)went`, `(?<=(have)\s)ate`}, ""},
		{"escaped paren inside", []string{`(?<=\)\s)went`, `(?<=\)\s)ate`}, `(?<=\)\s)`},
	}

	for _, tt := range tests {
		if got := sharedLookaround(tt.terms); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

// Hoisting must not change which term matched, since the replacement is keyed
// on the group number.
func TestHoistKeepsReplacements(t *testing.T) {
	swap := map[string]interface{}{
		"extends":    "substitution",
		"name":       "Vale.Tense",
		"level":      "error",
		"message":    "Use '%s' instead of '%s'.",
		"scope":      "text",
		"ignorecase": true,
		"nonword":    true,
		"swap": map[string]string{
			`(?<=\b(?:have|has)\s)went\b`: "gone",
			`(?<=\b(?:have|has)\s)ate\b`:  "eaten",
		},
	}

	rule, err := makeSubstitution(swap)
	if err != nil {
		t.Fatal(err)
	}

	for text, want := range map[string]string{
		"they have went home": "Use 'gone' instead of 'went'.",
		"they have ate lunch": "Use 'eaten' instead of 'ate'.",
	} {
		alerts, rerr := rule.Run(nlp.NewBlock(text, text, "text"), &core.File{}, &core.Config{})
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(alerts) != 1 {
			t.Fatalf("%q: got %d alerts, want 1", text, len(alerts))
		}
		if alerts[0].Message != want {
			t.Errorf("%q: got %q, want %q", text, alerts[0].Message, want)
		}
	}

	// The assertion still has to hold once hoisted.
	alerts, err := rule.Run(nlp.NewBlock("they went home", "they went home", "text"),
		&core.File{}, &core.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 0 {
		t.Fatalf("matched without the auxiliary: %+v", alerts)
	}
}

// A term that opens with a flag is run apart like any other, and the flag
// reaches no other term.
func TestLeadingFlagSplits(t *testing.T) {
	swap := map[string]string{
		`(?i)[a-z]{2,}'?s`: "plural",
		"alpha":            "one",
		"beta":             "two",
		"gamma":            "three",
		"delta":            "four",
	}
	rule, err := makeSubstitution(baseCheck{"swap": swap, "ignorecase": false})
	if err != nil {
		t.Fatal(err)
	}
	if rule.split == nil {
		t.Fatal("the terms were not split")
	}

	joined := *rule
	joined.split = nil
	for _, text := range []string{
		"The alpha and the Beta of GAMMAS, then deltas.",
		"URLs and APIS: gamma, Gamma, delta.",
		"alpha beta",
		"none here",
	} {
		blk := nlp.NewBlock("", text, "text")
		got, by := rule.matches(blk)
		want, wantBy := joined.matches(blk)
		if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(by, wantBy) {
			t.Errorf("%q: got %v %v, want %v %v", text, got, by, want, wantBy)
		}
	}
}

func TestScopeFlags(t *testing.T) {
	for in, want := range map[string]string{
		`(?i)abc`:   `(?i:abc)`,
		`(?i-s)a|b`: `(?i-s:a|b)`,
		`(?i:abc)`:  `(?i:abc)`,
		`a(?i)bc`:   `a(?i)bc`,
		`(?=a)b`:    `(?=a)b`,
		`abc`:       `abc`,
	} {
		if got := scopeFlags(in); got != want {
			t.Errorf("scopeFlags(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStripEdgeLookarounds(t *testing.T) {
	tests := []struct{ in, want string }{
		{`(?<=[a-z] )pod(s?)`, `pod(s?)`},
		{`pod(s?)(?=\s)`, `pod(s?)`},
		{`(?<!x)(?<=a )pod(?!s)`, `pod`},
		{`pod(s?)`, `pod(s?)`},
		{`a(?=b)c`, `a(?=b)c`},
		{`pod\(s\)`, `pod\(s\)`},
		{`(?<=a )`, `(?<=a )`},
		{`(?<![\w.)\]])\.(\d+)`, `\.(\d+)`},
		{`(?<=[)])a`, `a`},
		{`(?<=[]a])b`, `b`},
		{`a(?=[(])`, `a`},
		{`a[)]`, `a[)]`},
	}
	for _, tt := range tests {
		if got := stripEdgeLookarounds(tt.in); got != tt.want {
			t.Errorf("%q: got %q, want %q", tt.in, got, tt.want)
		}
	}
}

// A key with a lookbehind and a capture group fills in its `$1` from the match
// alone, so the lookbehind must not be asked of the match.
func TestLookbehindWithCapture(t *testing.T) {
	rule, err := makeSubstitution(map[string]interface{}{
		"extends":    "substitution",
		"name":       "K.Kinds",
		"level":      "warning",
		"message":    "Use '%s' instead of '%s'.",
		"scope":      "text",
		"ignorecase": false,
		"swap": map[string]string{
			`(?<=[a-z,] )Horizontal pod autoscaler(s?)`: "HorizontalPodAutoscaler$1",
			`Config Map(s?)`: "ConfigMap$1",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	for text, want := range map[string]string{
		"Create the Horizontal pod autoscalers now.": "Use 'HorizontalPodAutoscalers' instead of 'Horizontal pod autoscalers'.",
		"Add a Horizontal pod autoscaler now.":       "Use 'HorizontalPodAutoscaler' instead of 'Horizontal pod autoscaler'.",
		"Add a Config Map now.":                      "Use 'ConfigMap' instead of 'Config Map'.",
	} {
		alerts, rerr := rule.Run(nlp.NewBlock(text, text, "text"), &core.File{}, &core.Config{})
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(alerts) != 1 || alerts[0].Message != want {
			t.Errorf("%q: got %+v, want %q", text, alerts, want)
		}
	}

	// A `)` inside a class in the lookbehind is not the group's end.
	rule, err = makeSubstitution(map[string]interface{}{
		"extends": "substitution",
		"name":    "N.Decimals",
		"level":   "warning",
		"message": "Use '%s' instead of '%s'.",
		"scope":   "text",
		"nonword": true,
		"swap":    map[string]string{`(?<![\w.)\]])\.(\d+)`: "0.$1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		"Take .5 of a tablet.": "Use '0.5' instead of '.5'.",
	} {
		alerts, rerr := rule.Run(nlp.NewBlock(text, text, "text"), &core.File{}, &core.Config{})
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(alerts) != 1 || alerts[0].Message != want {
			t.Errorf("%q: got %+v, want %q", text, alerts, want)
		}
	}
}

func TestRegexEscapedParens(t *testing.T) {
	swap := map[string]interface{}{
		"extends":    "substitution",
		"name":       "Vale.Terms",
		"level":      "error",
		"message":    "Use '%s' instead of '%s'.",
		"scope":      "text",
		"ignorecase": true,
		"swap": map[string]string{
			`(?!\()(?:foo|bar)(?!\))?`: "sub",
		},
	}
	text := "(foo)"
	rule, err := makeSubstitution(swap)
	if err != nil {
		t.Fatal(err)
	}

	actual, err := rule.Run(nlp.NewBlock(text, text, "text"), &core.File{}, &core.Config{})
	if err != nil {
		t.Fatal(err)
	}

	expected := "Use 'sub' instead of 'foo'."
	message := actual[0].Message
	if message != expected {
		t.Fatalf("Expected message `%s`, got `%s`", expected, message)
	}
}

func TestRecaseRegexTerm(t *testing.T) {
	// A vocab term that's a regex should be shown re-cased to its canonical
	// form rather than as the raw pattern. See #997.
	swap := map[string]interface{}{
		"extends":    "substitution",
		"name":       "Vale.Terms",
		"level":      "error",
		"message":    "Use '%s' instead of '%s'.",
		"scope":      "text",
		"ignorecase": true,
		"swap": map[string]string{
			"oauth2?": "OAuth2?", // mirrors loadVocabRules: lower(term) -> term
		},
	}
	rule, err := makeSubstitution(swap)
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct{ text, want string }{
		{"oauth2", "Use 'OAuth2' instead of 'oauth2'."},
		{"OAUTH2", "Use 'OAuth2' instead of 'OAUTH2'."},
	} {
		actual, rerr := rule.Run(nlp.NewBlock(tt.text, tt.text, "text"), &core.File{}, &core.Config{})
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(actual) != 1 || actual[0].Message != tt.want {
			t.Fatalf("%q: expected %q, got %v", tt.text, tt.want, actual)
		}
	}
}

func TestRecaseToTerm(t *testing.T) {
	cases := []struct {
		term, observed, want string
	}{
		{"OAuth2?", "oauth2", "OAuth2"},                  // optional char present
		{"OAuth2?", "Oauth", "OAuth"},                    // optional char absent -- see #997
		{"OpenAPI", "openapi", "OpenAPI"},                // plain literal
		{`Wi\-?Fi`, "wi-fi", "Wi-Fi"},                    // escaped literal hyphen
		{"Wi-?Fi", "wifi", "WiFi"},                       // optional char absent
		{"Docker(file|ize)", "dockerfile", "Dockerfile"}, // alternation -- see #997
		{"Docker(file|ize)", "DOCKERIZE", "Dockerize"},
		{"(?:foo|bar)", "foo", "foo"}, // non-capturing group

		// No spelling in the set matches, so the term stands.
		{"Docker(file|ize)", "docker", "Docker(file|ize)"},

		// Not a finite set of spellings: nothing to name.
		{"[Pp]ython", "python", "[Pp]ython"},
		{`Py.*\b`, "pythonic", `Py.*\b`},
		{"Go+gle", "google", "Go+gle"},
	}
	for _, c := range cases {
		if got := recaseToTerm(c.term, c.observed); got != c.want {
			t.Errorf("recaseToTerm(%q, %q) = %q, want %q", c.term, c.observed, got, c.want)
		}
	}
}

func TestExpandPattern(t *testing.T) {
	cases := []struct {
		pattern string
		want    []string
	}{
		{"OAuth", []string{"OAuth"}},
		{"OAuth2?", []string{"OAuth2", "OAuth"}},
		{"Docker(file|ize)", []string{"Dockerfile", "Dockerize"}},
		{"Docker(?:file|ize)", []string{"Dockerfile", "Dockerize"}},
		{"foo|bar", []string{"foo", "bar"}},
		{`Wi\-Fi`, []string{"Wi-Fi"}},
		{"a(b|c)d?", []string{"abd", "ab", "acd", "ac"}},

		// Optional group: the whole group drops out.
		{"Java(Script)?", []string{"JavaScript", "Java"}},

		// Unbounded or class-based -- no finite set of spellings.
		{"[Pp]ython", nil},
		{"Go+gle", nil},
		{"Py.*", nil},
		{`\d+`, nil},
		{"a{2,3}", nil},
		{"(unclosed", nil},
		{"unopened)", nil},
		{"(?=lookahead)", nil},
	}

	for _, c := range cases {
		got := expandPattern(c.pattern)
		if c.want == nil {
			if got != nil {
				t.Errorf("expandPattern(%q) = %v, want nil", c.pattern, got)
			}
			continue
		}
		if !slices.Equal(sorted(got), sorted(c.want)) {
			t.Errorf("expandPattern(%q) = %v, want %v", c.pattern, got, c.want)
		}
	}
}

// A blown budget has to return nil rather than a truncated set: a partial list
// would let recaseToTerm miss the spelling the writer actually used and report
// the raw pattern, which is the bug this exists to avoid.
func TestExpandPatternBudget(t *testing.T) {
	// 2^7 = 128 spellings, past maxExpansions.
	if got := expandPattern(strings.Repeat("(a|b)", 7)); got != nil {
		t.Errorf("expected nil past the budget, got %d spellings", len(got))
	}
	// 2^5 = 32, inside it.
	if got := expandPattern(strings.Repeat("(a|b)", 5)); len(got) != 32 {
		t.Errorf("expected 32 spellings, got %d", len(got))
	}
}

func sorted(s []string) []string {
	out := append([]string{}, s...)
	sort.Strings(out)
	return out
}

func TestOptions(t *testing.T) {
	cases := map[string][]string{
		"foo|bar":     {"foo", "bar"},
		"foo|bar|baz": {"foo", "bar", "baz"},
		"|foo|":       {"foo"},
		`\|foo\|`:     {"|foo|"},
		`\|foo\||bar`: {"|foo|", "bar"},
		"foo|bar|":    {"foo", "bar"},
		"foo|":        {"foo"},
		"|":           {},
		`\|`:          {"|"},

		// A suggestion is literal replacement text, so an option containing
		// the letters `PIPE` has to survive the split intact: an old sentinel
		// implementation turned `PIPELINE` into `|LINE`.
		"PIPELINE":         {"PIPELINE"},
		"PIPELINE|conduit": {"PIPELINE", "conduit"},
		`PIPE\|LINE`:       {"PIPE|LINE"},
	}

	for pattern, expected := range cases {
		actual := getOptions(pattern)
		if len(actual) != len(expected) {
			t.Fatalf("Expected %d options, got %v", len(expected), actual)
		}

		for i, opt := range expected {
			if actual[i] != opt {
				t.Fatalf("Expected '%s', got '%s'", opt, actual[i])
			}
		}
	}
}

// A vocabulary term is plain text unless it uses a regex construct; a
// period alone, as in Node.js, is text. As a pattern, its periods are
// escaped and its spaces match a line wrap.
func TestTermPattern(t *testing.T) {
	cases := []struct {
		term    string
		literal bool
		pattern string
	}{
		{"Kubernetes", true, "Kubernetes"},
		{"Node.js runtime", true, `Node\.js\s+runtime`},
		{"mea culpa", true, `mea\s+culpa`},
		{"OAuth2?", false, "OAuth2?"},
		{"[Pp]ython", false, "[Pp]ython"},
		{`Docker(file|ize) image`, false, `Docker(file|ize)\s+image`},
	}
	for _, c := range cases {
		if got := literalTerm(c.term); got != c.literal {
			t.Errorf("literalTerm(%q) = %v, want %v", c.term, got, c.literal)
		}
		if got := termPattern(c.term); got != c.pattern {
			t.Errorf("termPattern(%q) = %q, want %q", c.term, got, c.pattern)
		}
	}
}

// A fix to a wrapped phrase keeps the wrap.
func TestKeepWrap(t *testing.T) {
	if got := keepWrap("mea culpa", "Mea\nCulpa"); got != "mea\nculpa" {
		t.Errorf("keepWrap = %q", got)
	}
	if got := keepWrap("mea culpa", "Mea Culpa"); got != "mea culpa" {
		t.Errorf("keepWrap = %q", got)
	}
	if got := keepWrap("OAuth2", "oauth 2"); got != "OAuth2" {
		t.Errorf("keepWrap with mismatched words = %q", got)
	}
}

// Vale.Terms from a large vocabulary: enough terms are possible in a block
// that the rule runs its joined pattern, which must match rather than fail.
func TestLargeVocabularyTerms(t *testing.T) {
	swap := map[string]string{`(?<!\w)ceph(?!\w)`: "Ceph"}
	var text strings.Builder
	for i := range 20000 {
		swap[fmt.Sprintf(`(?<!\w)term%d(?!\w)`, i)] = fmt.Sprintf("term%d", i)
		if i < 100 {
			fmt.Fprintf(&text, "term%d ", i)
		}
	}
	text.WriteString("and ceph")

	rule, err := makeSubstitution(baseCheck{
		"extends":    "substitution",
		"name":       "Vale.Terms",
		"level":      "error",
		"message":    "Use '%s' instead of '%s'.",
		"ignorecase": true,
		"nonword":    true,
		"swap":       swap,
	})
	if err != nil {
		t.Fatal(err)
	}

	txt := text.String()
	alerts, err := rule.Run(nlp.NewBlock(txt, txt, "text"), &core.File{}, &core.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || alerts[0].Match != "ceph" {
		t.Fatalf("alerts = %+v; want one, on 'ceph'", alerts)
	}
}

func TestOpensCapital(t *testing.T) {
	for text, want := range map[string]bool{
		"Utilize": true, "utilize": false, "Élan": true,
		"DMZ": false, "24/7": false, "1/2": false, "'till": false, "": false,
	} {
		if got := opensCapital(text); got != want {
			t.Errorf("opensCapital(%q) = %v, want %v", text, got, want)
		}
	}
}
