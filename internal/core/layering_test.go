package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

const (
	layerPackage = `MinAlertLevel = error
WordTemplate = PKG%s
Lang = de

[formats]
mdx = md

[asciidoctor]
attr = pkg

[sphinx]
ProseRoles = pkg

[*.md]
BasedOnStyles = Vale
Vale.Spelling = error
TokenIgnores = PKG
Lang = fr
`
	layerUser = `MinAlertLevel = warning
WordTemplate = USER%s
Lang = es

[formats]
mdx = txt

[asciidoctor]
attr = user

[sphinx]
ProseRoles = user

[*.md]
Vale.Spelling = suggestion
TokenIgnores = USER
Lang = it
`
	layerProject = `StylesPath = /styles
MinAlertLevel = error
WordTemplate = PROJ%s
Lang = en

[formats]
mdx = html

[asciidoctor]
attr = proj

[sphinx]
ProseRoles = proj

[*.md]
BasedOnStyles = Vale
Vale.Spelling = error
TokenIgnores = PROJ
Lang = pt
`
)

// The last file to set a single value holds it, for every key: a
// package's is under the user's, and the user's under the project's.
func TestTheLastLayerHolds(t *testing.T) {
	fs := system.NewMemFS()
	fs.AddFile("/styles/.vale-config/0-P.ini", []byte(layerPackage))

	cfg, err := LoadConfigFromStringsFS(fs, layerProject, layerUser)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]any{
		"MinAlertLevel": cfg.MinAlertLevel,
		"WordTemplate":  cfg.WordTemplate,
		"Lang":          cfg.FormatToLang["*"],
		"[*.md] Lang":   cfg.FormatToLang["*.md"],
		"formats":       cfg.Formats["mdx"],
		"asciidoctor":   cfg.Asciidoctor["attr"],
		"sphinx":        cfg.Sphinx["ProseRoles"],
		// The package and the project agree, and the user's file between
		// them says otherwise.
		"Vale.Spelling": cfg.SLevels["*.md"]["Vale.Spelling"],
		"TokenIgnores":  cfg.TokenIgnores["*.md"],
		"BasedOnStyles": cfg.SBaseStyles["*.md"],
	}
	want := map[string]any{
		"MinAlertLevel": LevelToInt["error"],
		"WordTemplate":  "PROJ%s",
		"Lang":          "en",
		"[*.md] Lang":   "pt",
		"formats":       "html",
		"asciidoctor":   "proj",
		"sphinx":        "proj",
		"Vale.Spelling": "error",
		"TokenIgnores":  []string{"PKG", "USER", "PROJ"},
		"BasedOnStyles": []string{"Vale"},
	}
	for k, w := range want {
		if !reflect.DeepEqual(got[k], w) {
			t.Errorf("%s: got %v, want %v", k, got[k], w)
		}
	}
}

// A key written twice in one file reads as it does across files: the
// last value of a single one, and every value of a list.
func TestAKeyWrittenTwice(t *testing.T) {
	cfg, err := LoadConfigFromStringFS(system.NewMemFS(),
		"Lang = de\nLang = en\nMinAlertLevel = error\nMinAlertLevel = warning\n\n[*.md]\nTokenIgnores = A\nTokenIgnores = B\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.FormatToLang["*"]; got != "en" {
		t.Errorf("Lang: got %q", got)
	}
	if cfg.MinAlertLevel != LevelToInt["warning"] {
		t.Errorf("MinAlertLevel: got %d", cfg.MinAlertLevel)
	}
	if got := cfg.TokenIgnores["*.md"]; !reflect.DeepEqual(got, []string{"A", "B"}) {
		t.Errorf("TokenIgnores: got %v", got)
	}
}

// project writes a project with one package fragment and returns its
// configuration file.
func layeredProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	pipe := filepath.Join(root, "styles", PipeDir)
	if err := os.MkdirAll(pipe, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(pipe, "0-P.ini"):   "[*.md]\nBasedOnStyles = Vale\nVale.Spelling = warning\n",
		filepath.Join(root, ".vale.ini"): "StylesPath = styles\nIgnoredPaths = a/\nIgnoredPaths = b/\n\n[*.md]\nBasedOnStyles = Vale\nVale.Spelling = error\n",
	}
	for path, body := range files {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, ".vale.ini")
}

// A project with packages is read into its configuration once, and the
// flags it was read with are left as they were given.
func TestPipelineIsReadOnce(t *testing.T) {
	path := layeredProject(t)
	flags := &CLIFlags{Path: path, IgnoreGlobal: true}

	cfg, err := ReadPipeline(flags, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Checks; !reflect.DeepEqual(got, []string{"Vale.Spelling"}) {
		t.Errorf("Checks: got %v", got)
	}
	if got := cfg.SLevels["*.md"]["Vale.Spelling"]; got != "error" {
		t.Errorf("Vale.Spelling: got %q", got)
	}
	if flags.Sources != "" {
		t.Errorf("the flags were changed: Sources = %q", flags.Sources)
	}

	// A fragment that arrives later, as from a sync, is read by the next
	// reading with the same flags.
	added := filepath.Join(filepath.Dir(path), "styles", PipeDir, "1-Q.ini")
	if err = os.WriteFile(added, []byte("Lang = de\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err = ReadPipeline(flags, false); err != nil {
		t.Fatal(err)
	}
	if got := cfg.FormatToLang["*"]; got != "de" {
		t.Errorf("the new fragment was not read: Lang = %q", got)
	}
}

// Each IgnoredPaths line is read against its file, when there is more
// than one.
func TestIgnoredPathsWrittenTwice(t *testing.T) {
	path := layeredProject(t)

	cfg, err := ReadPipeline(&CLIFlags{Path: path, IgnoreGlobal: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.IgnoredPaths) != 2 {
		t.Fatalf("got %v, want two patterns", cfg.IgnoredPaths)
	}
	for _, pat := range cfg.IgnoredPaths {
		if !filepath.IsAbs(pat) {
			t.Errorf("%q was not resolved against the configuration", pat)
		}
	}
}

// A Transform is read against the file that names it: the user's own
// directory, or for a package the StylesPath it was installed to.
func TestTransformIsReadAgainstItsFile(t *testing.T) {
	root := t.TempDir()
	user := filepath.Join(root, "user")
	proj := filepath.Join(root, "proj")
	pipe := filepath.Join(proj, "styles", PipeDir)
	for _, dir := range []string{user, pipe} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(pipe, "0-P.ini"):   "[*.dita]\nTransform = config/dita.xsl\n",
		filepath.Join(user, ".vale.ini"): "[*.xml]\nTransform = xsl/docbook.xsl\n",
		filepath.Join(proj, ".vale.ini"): "StylesPath = styles\n\n[*.xsd]\nTransform = xsl/xsd.xsl\n",
	}
	for path, body := range files {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cfg, err := NewConfig(&CLIFlags{IgnoreGlobal: true})
	if err != nil {
		t.Fatal(err)
	}
	uCfg, err := processSources(cfg, []string{
		filepath.Join(pipe, "0-P.ini"), filepath.Join(user, ".vale.ini"), filepath.Join(proj, ".vale.ini"),
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.AddConfigFile(filepath.Join(proj, ".vale.ini"))
	if _, err = processConfig(uCfg, cfg, false); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"*.dita": filepath.Join(proj, "styles", "config", "dita.xsl"),
		"*.xml":  filepath.Join(user, "xsl", "docbook.xsl"),
		"*.xsd":  filepath.Join(proj, "xsl", "xsd.xsl"),
	}
	for sec, path := range want {
		if got := cfg.Stylesheets[sec]; got != path {
			t.Errorf("[%s]: got %s, want %s", sec, got, path)
		}
	}
}

// The packages of every StylesPath apply: the user's, synced to the
// user's own path, under a project's. A sync reads its own path's only.
func TestFragmentsOfEveryStylesPath(t *testing.T) {
	root := t.TempDir()
	userStyles := filepath.Join(root, "user-styles")
	proj := filepath.Join(root, "proj")
	files := map[string]string{
		filepath.Join(userStyles, PipeDir, "0-U.ini"):     "Lang = de\nWordTemplate = USER%s\n",
		filepath.Join(proj, "styles", PipeDir, "0-P.ini"): "WordTemplate = PROJ%s\n",
		filepath.Join(proj, ".vale.ini"):                  "StylesPath = styles\n",
		// Not configuration, and not read as it.
		filepath.Join(proj, "styles", PipeDir, ".DS_Store"): "\x00\x01Bud1",
		filepath.Join(proj, "styles", PipeDir, "README.md"): "notes\n",
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("VALE_STYLES_PATH", userStyles)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "none"))
	flags := func() *CLIFlags { return &CLIFlags{Path: filepath.Join(proj, ".vale.ini")} }

	cfg, err := ReadPipeline(flags(), false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FormatToLang["*"] != "de" || cfg.WordTemplate != "PROJ%s" {
		t.Errorf("got Lang %q and WordTemplate %q", cfg.FormatToLang["*"], cfg.WordTemplate)
	}

	if cfg, err = ReadPipeline(flags(), true); err != nil {
		t.Fatal(err)
	}
	if cfg.FormatToLang["*"] != "" {
		t.Errorf("a sync read the user's packages: Lang %q", cfg.FormatToLang["*"])
	}

	none := flags()
	none.IgnoreGlobal = true
	if cfg, err = ReadPipeline(none, false); err != nil {
		t.Fatal(err)
	}
	if cfg.FormatToLang["*"] != "" {
		t.Errorf("--no-global read the user's packages: Lang %q", cfg.FormatToLang["*"])
	}
}
