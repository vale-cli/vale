package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

// warnings collects what a sync warns of.
func warnings(t *testing.T) *[]string {
	t.Helper()
	var got []string
	was := syncWarn
	syncWarn = func(format string, a ...any) { got = append(got, fmt.Sprintf(format, a...)) }
	t.Cleanup(func() { syncWarn = was })
	return &got
}

// fakeLibrary serves body as the package library.
func fakeLibrary(t *testing.T, body func(base string) string) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	mux.HandleFunc("/library.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body(srv.URL)))
	})

	old := library
	library = srv.URL + "/library.json"
	t.Cleanup(func() {
		delete(libraries, library)
		library = old
		srv.Close()
	})
	return mux
}

// stylePkg writes a local package named name that installs each of styles
// with a rule that says message.
func stylePkg(t *testing.T, root, name, message string, styles ...string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	for _, style := range styles {
		at := filepath.Join(dir, "styles", style)
		if err := os.MkdirAll(at, os.ModePerm); err != nil {
			t.Fatal(err)
		}
		rule := "extends: existence\nmessage: " + message + "\ntokens: [x]\n"
		if err := os.WriteFile(filepath.Join(at, "Rule.yml"), []byte(rule), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".vale.ini"), []byte("StylesPath = styles\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func syncPackages(t *testing.T, root string, pkgs ...string) error {
	t.Helper()
	cfgPath := filepath.Join(root, ".vale.ini")
	ini := "StylesPath = styles\nPackages = " + strings.Join(pkgs, ", ") + "\n"
	if err := os.WriteFile(cfgPath, []byte(ini), 0o600); err != nil {
		t.Fatal(err)
	}
	return sync(nil, &core.CLIFlags{Path: cfgPath, IgnoreGlobal: true, PlainProgress: true})
}

func TestSyncWarnsWhenPackagesShareAStyleName(t *testing.T) {
	t.Run("different styles", func(t *testing.T) {
		got := warnings(t)
		root := t.TempDir()
		a := stylePkg(t, root, "A", "from A", "Strict")
		b := stylePkg(t, root, "B", "from B", "Strict")

		if err := syncPackages(t, root, a, b); err != nil {
			t.Fatal(err)
		}
		if len(*got) != 1 || !strings.Contains((*got)[0], "'A' and 'B' each install a style named 'Strict'") {
			t.Fatalf("warnings: %q", *got)
		}
		rule, err := os.ReadFile(filepath.Join(root, "styles", "Strict", "Rule.yml"))
		if err != nil || !strings.Contains(string(rule), "from B") {
			t.Fatalf("installed %q (%v), want B's", rule, err)
		}
	})

	t.Run("the same style", func(t *testing.T) {
		got := warnings(t)
		root := t.TempDir()
		a := stylePkg(t, root, "A", "shared", "Std")
		b := stylePkg(t, root, "B", "shared", "Std")

		if err := syncPackages(t, root, a, b); err != nil {
			t.Fatal(err)
		}
		if len(*got) != 0 {
			t.Fatalf("warnings: %q", *got)
		}
	})
}

func TestSyncNamesWhatReplacesADeprecatedPackage(t *testing.T) {
	got := warnings(t)
	mux := fakeLibrary(t, func(base string) string {
		return `[{"name": "Old", "url": "` + base + `/Old.zip", "deprecated": {"by": "New"}}]`
	})
	archive := zipOf(t, map[string]string{"Old/Rule.yml": "extends: existence\nmessage: m\ntokens: [x]\n"})
	mux.HandleFunc("/Old.zip", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive) })

	root := t.TempDir()
	if err := syncPackages(t, root, "Old"); err != nil {
		t.Fatal(err)
	}
	want := "'Old' is deprecated: list 'New' under Packages in its place."
	if len(*got) != 1 || (*got)[0] != want {
		t.Fatalf("warnings: %q", *got)
	}
	if _, err := os.Stat(filepath.Join(root, "styles", "Old", "Rule.yml")); err != nil {
		t.Fatalf("a deprecated package is still installed: %v", err)
	}
}

func TestSyncReportsANameTheLibraryDoesNotList(t *testing.T) {
	fakeLibrary(t, func(string) string {
		return `[{"name": "Google", "url": "x"}, {"name": "Microsoft", "url": "x"}]`
	})

	for name, want := range map[string]string{
		"Microsft":  "'Microsft' is not in the package library, and no file or directory has that name; did you mean 'Microsoft'?",
		"microsoft": "'microsoft' is not in the package library, and no file or directory has that name; did you mean 'Microsoft'?",
		"Unrelated": "'Unrelated' is not in the package library, and no file or directory has that name",
	} {
		err := syncPackages(t, t.TempDir(), name)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), want+";") {
			t.Errorf("%s: got %v, want %q", name, err, want)
		}
	}
}

func TestSyncWarnsOfAPackageOverPlainHTTP(t *testing.T) {
	for raw, want := range map[string]bool{
		"http://example.com/Pkg.zip":   true,
		"HTTP://example.com/Pkg.zip":   true,
		"http://10.0.0.5/Pkg.zip":      true,
		"https://example.com/Pkg.zip":  false,
		"http://localhost:8080/P.zip":  false,
		"http://127.0.0.1:8080/P.zip":  false,
		"http://[::1]:8080/P.zip":      false,
		"Pkg.zip":                      false,
		"../pkgs/Pkg":                  false,
		"C:\\pkgs\\Pkg.zip":            false,
		"file:///tmp/Pkg.zip":          false,
		"http://localhost.example.com": true,
	} {
		if got := unprotected(raw); got != want {
			t.Errorf("unprotected(%q) = %v, want %v", raw, got, want)
		}
	}

	attempts := getAttempts
	getAttempts = 1
	t.Cleanup(func() { getAttempts = attempts })

	// Nothing answers at either; the warning comes before the asking.
	got := warnings(t)
	_, _ = download("Pkg", "http://pkg.invalid/Pkg.zip", t.TempDir(), "")
	if len(*got) != 1 || !strings.Contains((*got)[0], "plain HTTP") {
		t.Errorf("warnings: %q", *got)
	}
	*got = nil
	_, _ = download("Pkg", "http://pkg.invalid/Pkg.zip", t.TempDir(), strings.Repeat("a", 64))
	_, _ = download("Pkg", "https://pkg.invalid/Pkg.zip", t.TempDir(), "")
	if len(*got) != 0 {
		t.Errorf("warnings: %q", *got)
	}
}
