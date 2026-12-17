package lint

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

func projectLinter(t *testing.T, dir string) *Linter {
	t.Helper()
	ini := filepath.Join(dir, ".vale.ini")
	if err := os.WriteFile(ini, []byte("MinAlertLevel = suggestion\n[*.md]\nBasedOnStyles = Vale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := core.NewConfig(&core.CLIFlags{Path: ini})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.FromFile(cfg, false); err != nil {
		t.Fatal(err)
	}
	l, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// What can't be read is reported for its own path, and everything else is
// still linted.
func TestUnreadablePathsAreReported(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file mode that denies the owner")
	}
	dir := t.TempDir()
	for name, text := range map[string]string{
		"a.md": "Some txet.\n", "secret.md": "x\n", "locked/c.md": "x\n",
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l := projectLinter(t, dir)

	locked := []string{filepath.Join(dir, "secret.md"), filepath.Join(dir, "locked")}
	for _, p := range locked {
		if err := os.Chmod(p, 0); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.Chmod(locked[1], 0o700) }) //nolint:errcheck // so the directory can be removed

	linted, err := l.Lint([]string{dir}, "*")

	var docs DocumentErrors
	if !errors.As(err, &docs) || len(docs) != 2 {
		t.Fatalf("want an error for each of the two paths, got %v", err)
	}
	for i, want := range []string{"locked", "secret.md"} {
		var ve *core.Error
		if !errors.As(docs[i], &ve) || filepath.Base(ve.Context) != want ||
			!strings.Contains(ve.Msg, "can't be read") {
			t.Errorf("error %d: %v", i, docs[i])
		}
	}
	found := false
	for _, f := range linted {
		found = found || (filepath.Base(f.Path) == "a.md" && len(f.Alerts) > 0)
	}
	if !found {
		t.Error("the readable file wasn't linted")
	}
}

type crashing struct{}

func (crashing) Run(nlp.Block, *core.File, *core.Config) ([]core.Alert, error) {
	panic("a rule gave up")
}
func (crashing) Fields() check.Definition {
	return check.Definition{Name: "T.Crash", Level: "error", Scope: []string{"text"}}
}
func (crashing) Pattern() string { return "" }

// A rule that crashes is that file's error, naming the rule.
func TestCrashIsTheFilesError(t *testing.T) {
	dir := t.TempDir()
	l := projectLinter(t, dir)
	if err := l.Manager.AddRule("T.Crash", crashing{}); err != nil {
		t.Fatal(err)
	}
	l.Manager.Config.GChecks["T.Crash"] = true

	_, err := l.LintStringAs("Some text.\n", "a.md")
	var ve *core.Error
	if !errors.As(err, &ve) {
		t.Fatalf("want Vale's error, got %v", err)
	}
	for _, want := range []string{"rule 'T.Crash'", "a rule gave up", "failures_test.go"} {
		if !strings.Contains(ve.Msg, want) {
			t.Errorf("message lacks %q: %s", want, ve.Msg)
		}
	}
}
