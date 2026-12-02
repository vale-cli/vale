package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func Test_processConfig_commentDelimiters(t *testing.T) {
	cases := []struct {
		description string
		body        string
		expected    map[string][2]string
	}{
		{
			description: "custom comment delimiters for markdown",
			body: `[*.md]
CommentDelimiters = "{/*,*/}"
`,
			expected: map[string][2]string{
				"*.md": {"{/*", "*/}"},
			},
		},
		{
			description: "not set",
			body: `[*.md]
TokenIgnores = (\$+[^\n$]+\$+)
`,
			expected: map[string][2]string{},
		},
	}

	for _, c := range cases {
		t.Run(c.description, func(t *testing.T) {
			uCfg, err := shadowLoad(system.Default, []byte(c.body))
			if err != nil {
				t.Fatal(err)
			}

			conf, err := NewConfig(&CLIFlags{})
			if err != nil {
				t.Fatal(err)
			}

			_, err = processConfig(uCfg, conf, false)
			if err != nil {
				t.Fatal(err)
			}

			actual := conf.CommentDelimiters
			for k, v := range c.expected {
				if actual[k] != v {
					t.Errorf("expected %v, but got %v", v, actual[k])
				}
			}
		})
	}
}

func Test_processConfig_commentDelimiters_error(t *testing.T) {
	cases := []struct {
		description string
		body        string
		expectedErr string
	}{
		{
			description: "global custom comment delimiters",
			body: `[*]
CommentDelimiters = "{/*,*/}"
`,
			expectedErr: "syntax-specific option",
		},
		{
			description: "more than two delimiters",
			body: `[*.md]
CommentDelimiters = "{/*,*/},<<,>>"
`,
			expectedErr: "CommentDelimiters must be a comma-separated list of two delimiters, but got 4 items",
		},
		{
			description: "more than two delimiters (shadow)",
			body: `[*.md]
CommentDelimiters = "{/*,*/}"

[*.md]
CommentDelimiters = "<<,>>"
`,
			expectedErr: "CommentDelimiters must be a comma-separated list of two delimiters, but got 4 items",
		},
		{
			description: "one delimiter is empty",
			body: `[*.md]
CommentDelimiters = "{/*"
`,
			expectedErr: "CommentDelimiters must be a comma-separated list of two delimiters, but got 1 items",
		},
	}

	for _, c := range cases {
		t.Run(c.description, func(t *testing.T) {
			uCfg, err := shadowLoad(system.Default, []byte(c.body))
			if err != nil {
				t.Fatal(err)
			}

			conf, err := NewConfig(&CLIFlags{})
			if err != nil {
				t.Fatal(err)
			}

			_, err = processConfig(uCfg, conf, false)
			if !strings.Contains(err.Error(), c.expectedErr) {
				t.Errorf("expected %v, but got %v", c.expectedErr, err.Error())
			}
		})
	}
}
func Test_processConfig_transform(t *testing.T) {
	body := `[*.xml]
Transform = transform.xsl
`
	uCfg, err := shadowLoad(system.Default, []byte(body))
	if err != nil {
		t.Fatal(err)
	}

	conf, err := NewConfig(&CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}

	// Use a path that works on both Unix and Windows
	projectDir, _ := filepath.Abs(filepath.Join("Source", "project"))
	cfgFile := filepath.Join(projectDir, ".vale.ini")
	conf.AddConfigFile(cfgFile)

	_, err = processConfig(uCfg, conf, false)
	if err != nil {
		t.Fatal(err)
	}

	actual := conf.Stylesheets["*.xml"]

	// Logic: DeterminePath joins relative 'transform.xsl' with the config dir
	expected := filepath.Join(projectDir, "transform.xsl")

	if actual != expected {
		t.Errorf("expected %v, but got %v", expected, actual)
	}
}

func Test_processConfig_transform_abs(t *testing.T) {
	// 1. Get a clean absolute path for the current OS
	absPath, _ := filepath.Abs("transform.xsl")

	// 2. Use a raw string format.
	body := fmt.Sprintf(`[*.xml]
Transform = %s
`, absPath)

	uCfg, err := shadowLoad(system.Default, []byte(body))
	if err != nil {
		t.Fatal(err)
	}

	conf, err := NewConfig(&CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}

	// 3. Ensure the project directory is also absolute/clean
	projectDir, _ := filepath.Abs(filepath.Join("Source", "project"))
	conf.AddConfigFile(filepath.Join(projectDir, ".vale.ini"))

	_, err = processConfig(uCfg, conf, false)
	if err != nil {
		t.Fatal(err)
	}

	actual := conf.Stylesheets["*.xml"]

	// 4. Normalize both paths before comparison to account for
	// any trailing slashes or separator inconsistencies.
	if filepath.Clean(actual) != filepath.Clean(absPath) {
		t.Errorf("expected %v, but got %v", absPath, actual)
	}
}

// Test_shadowLoad_sectionsDoNotInherit covers a config split across two
// sources, which is the ordinary case: a global .vale.ini plus the project's.
//
// Sections here are glob patterns, and nearly all of them contain a dot. The
// ini library reads a dot as section nesting, so a key lookup that missed in
// `[*.txt]` used to fall back to `[*]` and return its key. Merging the second
// source then wrote one section's styles into the other, and a style scoped to
// `.txt` applied to every file. See #1129.
func Test_shadowLoad_sectionsDoNotInherit(t *testing.T) {
	global := []byte("MinAlertLevel = suggestion\n")
	local := []byte("[*]\nBasedOnStyles = A\n\n[*.txt]\nBasedOnStyles = B\n")

	uCfg, err := shadowLoad(system.Default, global, local)
	if err != nil {
		t.Fatal(err)
	}

	conf, err := NewConfig(&CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = processConfig(uCfg, conf, false); err != nil {
		t.Fatal(err)
	}

	if got := conf.GBaseStyles; len(got) != 1 || got[0] != "A" {
		t.Errorf("[*] should hold only its own styles; got %v", got)
	}
	if got := conf.SBaseStyles["*.txt"]; len(got) != 1 || got[0] != "B" {
		t.Errorf("[*.txt] should hold only its own styles; got %v", got)
	}
}

// A level set under a section belongs to that section. Collecting them all in
// one map let the last section in the file decide the level everywhere. See
// #965.
func Test_processConfig_sectionLevels(t *testing.T) {
	cases := []struct {
		description string
		body        string
		levels      map[string]map[string]string
		global      map[string]string
	}{
		{
			description: "one section overrides a shared style",
			body: `[*.{html,md}]
BasedOnStyles = Vale

[*.md]
Vale.Spelling = warning
`,
			levels: map[string]map[string]string{
				"*.{html,md}": {},
				"*.md":        {"Vale.Spelling": "warning"},
			},
			global: map[string]string{},
		},
		{
			description: "each section keeps its own level",
			body: `[*.html]
Vale.Spelling = error

[*.md]
Vale.Spelling = warning
`,
			levels: map[string]map[string]string{
				"*.html": {"Vale.Spelling": "error"},
				"*.md":   {"Vale.Spelling": "warning"},
			},
			global: map[string]string{},
		},
		{
			description: "a level under [*] stays global",
			body: `[*]
Vale.Spelling = suggestion

[*.md]
BasedOnStyles = Vale
`,
			levels: map[string]map[string]string{
				"*.md": {},
			},
			global: map[string]string{"Vale.Spelling": "suggestion"},
		},
		{
			description: "YES and NO carry no level",
			body: `[*.md]
Vale.Spelling = YES
Vale.Repetition = NO
`,
			levels: map[string]map[string]string{
				"*.md": {},
			},
			global: map[string]string{},
		},
	}

	for _, c := range cases {
		t.Run(c.description, func(t *testing.T) {
			uCfg, err := shadowLoad(system.Default, []byte(c.body))
			if err != nil {
				t.Fatal(err)
			}

			conf, err := NewConfig(&CLIFlags{})
			if err != nil {
				t.Fatal(err)
			}

			if _, err = processConfig(uCfg, conf, false); err != nil {
				t.Fatal(err)
			}

			for sec, want := range c.levels {
				got := conf.SLevels[sec]
				if len(got) != len(want) {
					t.Fatalf("SLevels[%q] = %v, want %v", sec, got, want)
				}
				for k, v := range want {
					if got[k] != v {
						t.Errorf("SLevels[%q][%q] = %q, want %q", sec, k, got[k], v)
					}
				}
			}

			if len(conf.RuleToLevel) != len(c.global) {
				t.Fatalf("RuleToLevel = %v, want %v", conf.RuleToLevel, c.global)
			}
			for k, v := range c.global {
				if conf.RuleToLevel[k] != v {
					t.Errorf("RuleToLevel[%q] = %q, want %q", k, conf.RuleToLevel[k], v)
				}
			}
		})
	}
}

// A file reports a rule at the level its own sections gave it, falling back to
// the level the rule was compiled with.
func TestFileLevel(t *testing.T) {
	f := File{Levels: map[string]string{
		"Vale.Spelling": "warning",
		"proselint":     "suggestion",
	}}

	tests := []struct {
		name     string
		rule     string
		compiled string
		want     string
	}{
		{"the rule itself", "Vale.Spelling", "error", "warning"},
		{"its style", "proselint.Typography", "error", "suggestion"},
		{"neither", "Microsoft.Wordiness", "error", "error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := f.Level(tt.rule, tt.compiled); got != tt.want {
				t.Errorf("Level(%q, %q) = %q, want %q",
					tt.rule, tt.compiled, got, tt.want)
			}
		})
	}
}

// `Style.Rule[param]` is the php.ini-style parameter key; anything else is
// left for the level/toggle path, and structural fields are refused with a
// pointer at inheritance.
func TestAsRuleParam(t *testing.T) {
	cfg, err := NewConfig(&CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		key, val string
		isParam  bool
	}{
		{"Std.SentenceLength[max]", "30", true},
		{"Std.dates.TimeFormat[ignorecase]", "true", true},
		{"Std.SentenceLength", "error", false},
		{"BasedOnStyles", "Std", false},
		{"NoDot[max]", "1", false},
	} {
		got, pErr := asRuleParam(tt.key, tt.val, cfg)
		if pErr != nil {
			t.Fatalf("%s: %v", tt.key, pErr)
		}
		if got != tt.isParam {
			t.Errorf("asRuleParam(%q) = %v; want %v", tt.key, got, tt.isParam)
		}
	}

	if cfg.RuleToParams["Std.SentenceLength"]["max"] != "30" {
		t.Errorf("param not stored: %v", cfg.RuleToParams)
	}

	if _, pErr := asRuleParam("Std.Passive[tokens]", "x", cfg); pErr == nil ||
		!strings.Contains(pErr.Error(), "extend") {
		t.Errorf("structural param: got %v; want the extend guidance", pErr)
	}

	// One spelling per setting: the classic key owns levels.
	if _, pErr := asRuleParam("S.R[level]", "error", cfg); pErr == nil ||
		!strings.Contains(pErr.Error(), "S.R = error") {
		t.Errorf("bracketed level: got %v; want a pointer at the classic key", pErr)
	}
}

// A later *configuration* wins -- package fragments and the local ini load
// sequentially, each calling this once per key. Within one file the ini
// library collapses duplicate keys to the first before this layer runs.
func TestRuleParamLastWins(t *testing.T) {
	cfg, _ := NewConfig(&CLIFlags{})
	_, _ = asRuleParam("S.R[max]", "10", cfg)
	_, _ = asRuleParam("S.R[max]", "20", cfg)
	if cfg.RuleToParams["S.R"]["max"] != "20" {
		t.Errorf("got %v; want the later value", cfg.RuleToParams["S.R"])
	}
}

// An escaped comma stays inside its pattern; a bare one still separates
// patterns. See #1164.
func Test_processConfig_ignoresKeepEscapedCommas(t *testing.T) {
	body := `[*]
TokenIgnores = \b[a-z]{2\,}\b, (\$+[^\n$]+\$+)
BlockIgnores = BEGIN.{2\,}END
TokenIgnores = \\, \d{1\,3}

[*.md]
TokenIgnores = \b[a-z]{2\,}\b
BlockIgnores = BEGIN.{2\,}END, (?s)<!--.*?-->
`
	uCfg, err := shadowLoad(system.Default, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	conf, err := NewConfig(&CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = processConfig(uCfg, conf, false); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		got  []string
		want []string
	}{
		{"global TokenIgnores", conf.TokenIgnores["*"], []string{
			`\b[a-z]{2,}\b`, `(\$+[^\n$]+\$+)`, `\\`, `\d{1,3}`,
		}},
		{"global BlockIgnores", conf.BlockIgnores["*"], []string{`BEGIN.{2,}END`}},
		{"section TokenIgnores", conf.TokenIgnores["*.md"], []string{`\b[a-z]{2,}\b`}},
		{"section BlockIgnores", conf.BlockIgnores["*.md"], []string{
			`BEGIN.{2,}END`, `(?s)<!--.*?-->`,
		}},
	}
	for _, c := range cases {
		if fmt.Sprint(c.got) != fmt.Sprint(c.want) {
			t.Errorf("%s: got %q, want %q", c.name, c.got, c.want)
		}
	}
}

// A package's configuration is read before the project's, and a key both set
// takes the project's value: the later source wins, for a level, a parameter,
// and a switch alike.
func Test_processConfig_laterSourceWins(t *testing.T) {
	pkg := []byte("[*]\nS.G = error\n\n[*.md]\nS.R = error\nS.R[max] = 10\n")
	local := []byte("[*]\nS.G = NO\n\n[*.md]\nS.R = suggestion\nS.R[max] = 20\n")

	uCfg, err := shadowLoad(system.Default, pkg, local)
	if err != nil {
		t.Fatal(err)
	}

	conf, err := NewConfig(&CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = processConfig(uCfg, conf, false); err != nil {
		t.Fatal(err)
	}

	if got := conf.SLevels["*.md"]["S.R"]; got != "suggestion" {
		t.Errorf("level = %q, want the project's", got)
	}
	if got := conf.RuleToParams["S.R"]["max"]; got != "20" {
		t.Errorf("param = %q, want the project's", got)
	}
	if conf.GChecks["S.G"] {
		t.Error("S.G is on; the project switched it off")
	}
}

// A vocabulary is found under the StylesPath wherever the two keys sit: in
// one file with `Vocab` first, or with `Vocab` in an earlier source.
func Test_processConfig_vocabBeforeStylesPath(t *testing.T) {
	styles := t.TempDir()
	dir := filepath.Join(styles, VocabDir, "Proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "accept.txt"), []byte("Quuxly\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := "StylesPath = " + filepath.ToSlash(styles) + "\n"

	for name, sources := range map[string][]interface{}{
		"one file":    {[]byte("Vocab = Proj\n" + path)},
		"two sources": {[]byte("Vocab = Proj\n"), []byte(path)},
	} {
		uCfg, err := shadowLoad(system.Default, sources[0], sources[1:]...)
		if err != nil {
			t.Fatal(err)
		}
		conf, err := NewConfig(&CLIFlags{IgnoreGlobal: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = processConfig(uCfg, conf, false); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !StringInSlice("Quuxly", conf.AcceptedTokens) {
			t.Errorf("%s: accepted = %v, want the vocabulary's term", name, conf.AcceptedTokens)
		}
	}
}

// A `[sphinx]` section is kept for the reStructuredText and MyST readers, and
// a key it doesn't define is dropped with a warning rather than passed along.
func Test_processConfig_sphinx(t *testing.T) {
	body := `[sphinx]
CodeDirectives = mermaid, plantuml
ProseRoles = kbd
Unknown = x

[*.rst]
BasedOnStyles = Vale
`
	uCfg, err := shadowLoad(system.Default, []byte(body))
	if err != nil {
		t.Fatal(err)
	}

	conf, err := NewConfig(&CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = processConfig(uCfg, conf, false); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"CodeDirectives": "mermaid, plantuml", "ProseRoles": "kbd"}
	if fmt.Sprint(conf.Sphinx) != fmt.Sprint(want) {
		t.Errorf("Sphinx = %v, want %v", conf.Sphinx, want)
	}
	if _, found := conf.SecToPat["sphinx"]; found {
		t.Error("the sphinx section was compiled as a file glob")
	}
}

// TestBasedOnStylesNone reads `NONE` as an empty BasedOnStyles. Its values
// arrive merged across layers, so NONE clears the layers before it.
func TestBasedOnStylesNone(t *testing.T) {
	cases := []struct {
		desc          string
		layers        [][]byte
		global, local []string
	}{
		{
			desc:   "NONE alone",
			layers: [][]byte{[]byte("[*]\nBasedOnStyles = NONE\n\n[*.md]\nBasedOnStyles = NONE\n")},
			global: []string{}, local: []string{},
		},
		{
			desc: "a later layer's NONE clears an earlier one's styles",
			layers: [][]byte{
				[]byte("[*.md]\nBasedOnStyles = Vale\n"),
				[]byte("[*.md]\nBasedOnStyles = NONE\n"),
			},
			global: []string{}, local: []string{},
		},
		{
			desc: "a later layer's styles follow an earlier NONE",
			layers: [][]byte{
				[]byte("[*.md]\nBasedOnStyles = NONE\n"),
				[]byte("[*.md]\nBasedOnStyles = House\n"),
			},
			global: []string{}, local: []string{"House"},
		},
	}
	for _, c := range cases {
		others := make([]interface{}, 0, len(c.layers)-1)
		for _, l := range c.layers[1:] {
			others = append(others, l)
		}
		uCfg, err := shadowLoad(system.Default, c.layers[0], others...)
		if err != nil {
			t.Fatal(err)
		}
		conf, err := NewConfig(&CLIFlags{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = processConfig(uCfg, conf, false); err != nil {
			t.Fatal(err)
		}
		if got := conf.GBaseStyles; len(got) != len(c.global) {
			t.Errorf("%s: [*] = %v, want %v", c.desc, got, c.global)
		}
		got, declared := conf.SBaseStyles["*.md"]
		if !declared || strings.Join(got, ",") != strings.Join(c.local, ",") {
			t.Errorf("%s: [*.md] = %v (declared %v), want %v", c.desc, got, declared, c.local)
		}
	}
}

// `Lang` is read at the top level, in `[*]`, and per section, each setting
// the language of the files it covers.
func Test_processConfig_lang(t *testing.T) {
	body := `Lang = de

[*]
Lang = nl

[docs/fr/*.md]
Lang = fr
`
	uCfg, err := shadowLoad(system.Default, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	conf, err := NewConfig(&CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = processConfig(uCfg, conf, false); err != nil {
		t.Fatal(err)
	}

	// The `[*]` section is read after the top level, so it wins there.
	want := map[string]string{"*": "nl", "docs/fr/*.md": "fr"}
	for k, v := range want {
		if got := conf.FormatToLang[k]; got != v {
			t.Errorf("FormatToLang[%q] = %q, want %q", k, got, v)
		}
	}
}

func TestSplitPatterns(t *testing.T) {
	cases := map[string][]string{
		"vendor/**, build":           {"vendor/**", "build"},
		"{vendor,.terraform}/**, a/": {"{vendor,.terraform}/**", "a/"},
		" , x ,":                     {"x"},
		"":                           nil,
	}
	for in, want := range cases {
		if got := splitPatterns(in); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("splitPatterns(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveIgnored(t *testing.T) {
	dir := t.TempDir()
	p := filepath.ToSlash(dir)
	cases := []struct{ pat, dir, want string }{
		{"vendor/**", dir, p + "/vendor/**"},
		{"build", dir, p + "/**/build"},
		{"build/", dir, p + "/**/build"},
		{"docs/build/", dir, p + "/docs/build"},
		{p + "/abs/**", dir, p + "/abs/**"},
		{"vendor/**", "", "vendor/**"},
		{"build", "", "**/build"},
	}
	for _, tc := range cases {
		if got := resolveIgnored(tc.pat, tc.dir); got != tc.want {
			t.Errorf("resolveIgnored(%q, %q) = %q, want %q", tc.pat, tc.dir, got, tc.want)
		}
	}
}

func TestIsIgnoredPath(t *testing.T) {
	p := filepath.ToSlash(t.TempDir())
	cfg := &Config{IgnoredPaths: []string{p + "/vendor/**", p + "/**/build", "drafts/**"}}
	cases := map[string]bool{
		p + "/vendor":            true,
		p + "/vendor/lib/a.md":   true,
		p + "/docs/vendor/a.md":  false,
		p + "/docs/build":        true,
		p + "/docs/build/x/a.md": true,
		p + "/builds/a.md":       false,
		"drafts/a.md":            true,
		"docs/drafts/a.md":       false,
		p + "/docs/page.md":      false,
	}
	for path, want := range cases {
		if got := cfg.IsIgnoredPath(filepath.FromSlash(path)); got != want {
			t.Errorf("IsIgnoredPath(%q) = %v, want %v", path, got, want)
		}
	}
}

// A rule's setting may have an underscore in its name, as a script's
// parameters do: `S.R[match_case] = true`.
func TestRuleParamNames(t *testing.T) {
	for key, want := range map[string]string{
		"S.R[max]":        "max",
		"S.R[match_case]": "match_case",
		"S.R[br_spaces]":  "br_spaces",
		"S.R[_x]":         "",
		"S.R[a-b]":        "",
	} {
		got := ""
		if m := ruleParam.FindStringSubmatch(key); m != nil {
			got = m[2]
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", key, got, want)
		}
	}
}
