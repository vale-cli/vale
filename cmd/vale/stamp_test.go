package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vale-cli/vale/v3/internal/core"
)

// syncIfNeeded runs `vale sync --if-needed` against cfgPath and reports
// whether it reinstalled the local package: the rule it installs is marked
// beforehand, so a sync that ran overwrites the mark.
func syncIfNeeded(t *testing.T, cfgPath, stylesPath string) bool {
	t.Helper()

	rule := filepath.Join(stylesPath, "TestStyle", "Rule.yml")
	if err := os.WriteFile(rule, []byte("marked"), 0o600); err != nil {
		t.Fatalf("mark %s: %v", rule, err)
	}
	if err := sync(nil, &core.CLIFlags{Path: cfgPath, IgnoreGlobal: true, IfNeeded: true}); err != nil {
		t.Fatalf("sync --if-needed: %v", err)
	}
	b, err := os.ReadFile(rule)
	if err != nil {
		t.Fatalf("read %s: %v", rule, err)
	}
	return string(b) != "marked"
}

func firstSync(t *testing.T) (string, string) {
	t.Helper()

	stylesPath, cfgPath := setupLocalSyncTestPackage(t, t.TempDir())
	if err := sync(nil, &core.CLIFlags{Path: cfgPath, IgnoreGlobal: true, IfNeeded: true}); err != nil {
		t.Fatalf("first sync --if-needed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stylesPath, "TestStyle", "Rule.yml")); err != nil {
		t.Fatalf("first sync --if-needed installed nothing: %v", err)
	}
	return stylesPath, cfgPath
}

func TestSyncIfNeededSkipsUnchanged(t *testing.T) {
	stylesPath, cfgPath := firstSync(t)
	if syncIfNeeded(t, cfgPath, stylesPath) {
		t.Fatal("expected an unchanged configuration to skip the sync")
	}
}

func TestSyncIfNeededRunsWhenPackagesChange(t *testing.T) {
	stylesPath, cfgPath := firstSync(t)

	f, err := os.OpenFile(cfgPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	// The same package, named again: a change to `Packages` all the same.
	pkg := filepath.Join(filepath.Dir(cfgPath), "local-package")
	if _, err = f.WriteString("Packages = " + pkg + ", " + pkg + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	if !syncIfNeeded(t, cfgPath, stylesPath) {
		t.Fatal("expected a change to Packages to sync")
	}
}

func TestSyncIfNeededRunsForNewVale(t *testing.T) {
	stylesPath, cfgPath := firstSync(t)

	old := version
	version = "99.0.0"
	t.Cleanup(func() { version = old })

	if !syncIfNeeded(t, cfgPath, stylesPath) {
		t.Fatal("expected a different Vale version to sync")
	}
}

func TestSyncIfNeededRunsWithoutStamp(t *testing.T) {
	stylesPath, cfgPath := firstSync(t)

	if err := os.Remove(filepath.Join(stylesPath, stampFile)); err != nil {
		t.Fatal(err)
	}
	if !syncIfNeeded(t, cfgPath, stylesPath) {
		t.Fatal("expected a missing stamp to sync")
	}
}

// A sync that can't fetch a package leaves the last one as it was: its
// styles, its fragments, and its stamp.
func TestSyncFailureKeepsTheLastSync(t *testing.T) {
	stylesPath, cfgPath := firstSync(t)

	if err := os.RemoveAll(filepath.Join(filepath.Dir(cfgPath), "local-package")); err != nil {
		t.Fatal(err)
	}
	if err := sync(nil, &core.CLIFlags{Path: cfgPath, IgnoreGlobal: true}); err == nil {
		t.Fatal("expected sync of a missing package to fail")
	}
	for _, kept := range []string{stampFile, filepath.Join("TestStyle", "Rule.yml")} {
		if _, err := os.Stat(filepath.Join(stylesPath, kept)); err != nil {
			t.Errorf("the failed sync removed %s: %v", kept, err)
		}
	}
	// The package is not what the stamp was written for, so the next
	// `--if-needed` tries again.
	if err := sync(nil, &core.CLIFlags{Path: cfgPath, IgnoreGlobal: true, IfNeeded: true}); err == nil {
		t.Error("expected --if-needed to try the missing package again")
	}
}

func TestSyncIfNeededRunsWhenAStyleIsGone(t *testing.T) {
	stylesPath, cfgPath := firstSync(t)

	if err := os.RemoveAll(filepath.Join(stylesPath, "TestStyle")); err != nil {
		t.Fatal(err)
	}
	if err := sync(nil, &core.CLIFlags{Path: cfgPath, IgnoreGlobal: true, IfNeeded: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stylesPath, "TestStyle", "Rule.yml")); err != nil {
		t.Errorf("a removed style was not installed again: %v", err)
	}
}

func TestSyncIfNeededRunsWhenALocalPackageChanges(t *testing.T) {
	stylesPath, cfgPath := firstSync(t)

	added := filepath.Join(filepath.Dir(cfgPath), "local-package", "styles", "TestStyle", "New.yml")
	if err := os.WriteFile(added, []byte("extends: existence\nmessage: m\ntokens: [y]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !syncIfNeeded(t, cfgPath, stylesPath) {
		t.Fatal("expected an edited local package to sync")
	}
}

func TestSyncRecordsInstalledStyles(t *testing.T) {
	stylesPath, _ := firstSync(t)

	b, err := os.ReadFile(filepath.Join(stylesPath, stampFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || lines[1] != "TestStyle" {
		t.Fatalf("expected the stamp to list TestStyle after its digest, got %q", lines)
	}
}

func TestSyncStampIgnoresItself(t *testing.T) {
	stylesPath, _ := firstSync(t)

	b, err := os.ReadFile(filepath.Join(stylesPath, filepath.Dir(stampFile), ".gitignore"))
	if err != nil || string(b) != "*\n" {
		t.Fatalf("expected a .gitignore of '*' beside the stamp, got %q (%v)", b, err)
	}
}

// The results --cache keeps are named by what the styles hold, not by
// when they were written, and not by how alerts are printed.
func TestCacheIsNamedByWhatStylesHold(t *testing.T) {
	dir := t.TempDir()
	rule := filepath.Join(dir, "R.yml")
	if err := os.WriteFile(rule, []byte("extends: existence\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := tree(dir, held)
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(rule, later, later); err != nil {
		t.Fatal(err)
	}
	if after := tree(dir, held); !slices.Equal(before, after) {
		t.Errorf("a file written again with the same text was named anew: %v, %v", before, after)
	}
	if err := os.WriteFile(rule, []byte("extends: substitution\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if after := tree(dir, held); slices.Equal(before, after) {
		t.Error("a file with other text kept its name")
	}
}

// ls-vars lists where --cache keeps its results, as it lists the rest.
func TestCacheDirIsAListedVariable(t *testing.T) {
	if _, ok := core.ConfigVars["VALE_CACHE_DIR"]; !ok {
		t.Error("ls-vars does not list VALE_CACHE_DIR")
	}
}
