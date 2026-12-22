package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

func unsynced(t *testing.T, cfgPath string) string {
	t.Helper()

	cfg, err := core.ReadPipeline(&core.CLIFlags{Path: cfgPath, IgnoreGlobal: true, NoSkip: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = checkSynced(cfg); err != nil {
		return err.Error()
	}
	return ""
}

func TestCheckSyncedAfterASync(t *testing.T) {
	stylesPath, cfgPath := firstSync(t)
	if got := unsynced(t, cfgPath); got != "" {
		t.Fatalf("a synced package was reported: %s", got)
	}

	// A sync by an older Vale left its stamp and no list.
	if err := os.Remove(filepath.Join(stylesPath, packagesFile)); err != nil {
		t.Fatal(err)
	}
	if got := unsynced(t, cfgPath); got != "" {
		t.Fatalf("an older sync's package was reported: %s", got)
	}

	// Styles kept in the repository carry no record of the sync.
	if err := os.RemoveAll(filepath.Join(stylesPath, filepath.Dir(packagesFile))); err != nil {
		t.Fatal(err)
	}
	if got := unsynced(t, cfgPath); got != "" {
		t.Fatalf("a committed package was reported: %s", got)
	}
}

func TestCheckSyncedNamesAnAddedPackage(t *testing.T) {
	_, cfgPath := firstSync(t)

	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(b), "Packages = ", "Packages = Later, ", 1)
	if text == string(b) {
		t.Fatalf("no Packages key in %q", b)
	}
	if err = os.WriteFile(cfgPath, []byte(text), 0o600); err != nil { //nolint:gosec // a temporary directory
		t.Fatal(err)
	}
	if got := unsynced(t, cfgPath); !strings.Contains(got, "'Later' isn't installed") {
		t.Fatalf("want the added package named, got %q", got)
	}
}

func TestIsSyncedReadsAPackagesConfiguration(t *testing.T) {
	styles := t.TempDir()
	url := "https://example.com/House.zip"
	if isSynced(styles, url) {
		t.Fatal("an empty StylesPath holds no package")
	}
	pipe := filepath.Join(styles, core.PipeDir)
	if err := os.MkdirAll(pipe, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pipe, "0-House.ini"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !isSynced(styles, url) {
		t.Fatal("a package that is only configuration is installed by its file")
	}
}
