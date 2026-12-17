package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

// project writes a .vale.ini with the given `Packages` under root and
// returns it with its StylesPath.
func project(t *testing.T, root, pkgs string) (string, string) {
	t.Helper()
	cfgPath := filepath.Join(root, ".vale.ini")
	write(t, cfgPath, "StylesPath = styles\nPackages = "+pkgs+"\n")
	return cfgPath, filepath.Join(root, "styles")
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func runSync(t *testing.T, cfgPath string) {
	t.Helper()
	if err := sync(nil, &core.CLIFlags{Path: cfgPath, IgnoreGlobal: true, PlainProgress: true}); err != nil {
		t.Fatal(err)
	}
}

// A relative path is read against the configuration that names it, in
// the project's and in a package's own.
func TestSyncReadsARelativePackageAgainstItsConfig(t *testing.T) {
	root := t.TempDir()
	localPkg(t, filepath.Join(root, "pkgs"), "A", "../B")
	localPkg(t, filepath.Join(root, "pkgs"), "B")
	cfgPath, styles := project(t, filepath.Join(root, "proj"), "../pkgs/A")

	runSync(t, cfgPath)
	for _, style := range []string{"AStyle", "BStyle"} {
		if _, err := os.Stat(filepath.Join(styles, style, "Rule.yml")); err != nil {
			t.Errorf("%s was not installed: %v", style, err)
		}
	}
}

func TestSyncNamesADirectoryPackageByItsDirectory(t *testing.T) {
	for _, path := range []string{"my.styles", "Bar" + string(filepath.Separator)} {
		root := t.TempDir()
		name := filepath.Clean(path)
		localPkg(t, filepath.Join(root, "pkgs"), name)
		cfgPath, styles := project(t, filepath.Join(root, "proj"), "../pkgs/"+path)

		runSync(t, cfgPath)
		if _, err := os.Stat(filepath.Join(styles, name+"Style", "Rule.yml")); err != nil {
			t.Errorf("%s: the style was not installed: %v", path, err)
		}
		if _, err := os.Stat(filepath.Join(styles, "styles")); err == nil {
			t.Errorf("%s: the package's styles directory was installed as a style", path)
		}
	}
}

// A package brings styles and files under `config`. What else the
// project keeps in its StylesPath is the project's.
func TestSyncKeepsTheProjectsOwnFiles(t *testing.T) {
	root := t.TempDir()
	pkgs := filepath.Join(root, "pkgs")
	localPkg(t, pkgs, "A")
	write(t, filepath.Join(pkgs, "A", "styles", ".gitignore"), "theirs\n")
	write(t, filepath.Join(pkgs, "A", "styles", "README.md"), "theirs\n")
	write(t, filepath.Join(pkgs, "A", "styles", "config", "vocabularies", "Base", "accept.txt"), "theirs\n")

	cfgPath, styles := project(t, filepath.Join(root, "proj"), "../pkgs/A")
	write(t, filepath.Join(styles, ".gitignore"), "mine\n")
	write(t, filepath.Join(styles, "config", "vocabularies", "Base", "reject.txt"), "mine\n")
	write(t, filepath.Join(styles, "Mine", "Rule.yml"), "extends: existence\nmessage: m\ntokens: [x]\n")

	runSync(t, cfgPath)
	if got := read(t, filepath.Join(styles, ".gitignore")); got != "mine\n" {
		t.Errorf(".gitignore is %q", got)
	}
	if _, err := os.Stat(filepath.Join(styles, "README.md")); err == nil {
		t.Error("the package's README was installed")
	}
	base := filepath.Join(styles, "config", "vocabularies", "Base")
	if got := read(t, filepath.Join(base, "reject.txt")); got != "mine\n" {
		t.Errorf("reject.txt is %q", got)
	}
	if got := read(t, filepath.Join(base, "accept.txt")); got != "theirs\n" {
		t.Errorf("accept.txt is %q", got)
	}
	if _, err := os.Stat(filepath.Join(styles, "Mine", "Rule.yml")); err != nil {
		t.Errorf("the project's own style: %v", err)
	}
}

// Two packages may add files to one vocabulary.
func TestSyncMergesPackagesConfig(t *testing.T) {
	root := t.TempDir()
	pkgs := filepath.Join(root, "pkgs")
	localPkg(t, pkgs, "A")
	localPkg(t, pkgs, "B")
	write(t, filepath.Join(pkgs, "A", "styles", "config", "vocabularies", "Base", "accept.txt"), "a\n")
	write(t, filepath.Join(pkgs, "B", "styles", "config", "vocabularies", "Base", "reject.txt"), "b\n")
	cfgPath, styles := project(t, filepath.Join(root, "proj"), "../pkgs/A, ../pkgs/B")

	runSync(t, cfgPath)
	for _, name := range []string{"accept.txt", "reject.txt"} {
		if _, err := os.Stat(filepath.Join(styles, "config", "vocabularies", "Base", name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What a sync installed and the next does not is removed; what the
// project added beside it is not.
func TestSyncRemovesWhatItNoLongerInstalls(t *testing.T) {
	root := t.TempDir()
	pkgs := filepath.Join(root, "pkgs")
	localPkg(t, pkgs, "A")
	localPkg(t, pkgs, "B")
	write(t, filepath.Join(pkgs, "B", "styles", "config", "vocabularies", "B", "accept.txt"), "b\n")
	write(t, filepath.Join(pkgs, "B", "styles", "config", "vocabularies", "Shared", "accept.txt"), "b\n")
	cfgPath, styles := project(t, filepath.Join(root, "proj"), "../pkgs/A, ../pkgs/B")

	runSync(t, cfgPath)
	write(t, filepath.Join(styles, "config", "vocabularies", "Shared", "reject.txt"), "mine\n")
	write(t, filepath.Join(styles, "Mine", "Rule.yml"), "extends: existence\nmessage: m\ntokens: [x]\n")

	project(t, filepath.Join(root, "proj"), "../pkgs/A")
	runSync(t, cfgPath)

	gone := []string{"BStyle", filepath.Join("config", "vocabularies", "B"), filepath.Join("config", "vocabularies", "Shared", "accept.txt")}
	for _, name := range gone {
		if _, err := os.Stat(filepath.Join(styles, name)); err == nil {
			t.Errorf("%s is still installed", name)
		}
	}
	kept := []string{filepath.Join("AStyle", "Rule.yml"), filepath.Join("Mine", "Rule.yml"), filepath.Join("config", "vocabularies", "Shared", "reject.txt")}
	for _, name := range kept {
		if _, err := os.Stat(filepath.Join(styles, name)); err != nil {
			t.Errorf("%s was removed: %v", name, err)
		}
	}
}

// A package's settings follow those of the packages it lists and of
// every package named before it.
func TestSyncNumbersFragmentsInOrder(t *testing.T) {
	root := t.TempDir()
	pkgs := filepath.Join(root, "pkgs")
	localPkg(t, pkgs, "P0")
	localPkg(t, pkgs, "P1", "../Dep")
	localPkg(t, pkgs, "Dep")
	cfgPath, styles := project(t, filepath.Join(root, "proj"), "../pkgs/P0, ../pkgs/P1")

	runSync(t, cfgPath)
	entries, err := os.ReadDir(filepath.Join(styles, core.PipeDir))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		if !e.IsDir() {
			got = append(got, e.Name())
		}
	}
	if want := "0-P0.ini 1-Dep.ini 2-P1.ini"; strings.Join(got, " ") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

func TestSyncNamesTheArchiveThatCannotBeRead(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "Broken.zip"), "not an archive")
	cfgPath, _ := project(t, root, "Broken.zip")

	err := sync(nil, &core.CLIFlags{Path: cfgPath, IgnoreGlobal: true, PlainProgress: true})
	if err == nil || !strings.Contains(err.Error(), "Broken.zip") {
		t.Fatalf("got %v, want an error that names the archive", err)
	}
}
