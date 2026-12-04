package lint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/vale-cli/vale/v3/internal/core"
)

// A kept result is what linting the file again would find, and a file that
// changed is linted again.
func TestResultCache(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("docs/a.md", "# A\n\nThis has a mispeling and a TODO.\n")
	write("docs/b.md", "# B\n\n<!-- vale off -->\n\nAnother mispeling.\n\n<!-- vale on -->\n")

	cache := t.TempDir()
	run := func() ([]core.Alert, *ResultCache) {
		t.Helper()
		l, err := initLinter()
		if err != nil {
			t.Fatal(err)
		}
		l.Cache = OpenCache(cache, "digest")
		linted, err := l.Lint([]string{filepath.Join(root, "docs")}, "*")
		if err != nil {
			t.Fatal(err)
		}
		if err = l.Cache.Save(); err != nil {
			t.Fatal(err)
		}
		var out []core.Alert
		for _, f := range linted {
			out = append(out, f.SortedAlerts()...)
		}
		return out, l.Cache
	}

	first, c := run()
	if len(c.had) != 0 || len(c.have) != 2 {
		t.Fatalf("first run: had %d, have %d; want 0 and 2", len(c.had), len(c.have))
	}
	if len(first) == 0 {
		t.Fatal("first run found nothing in a.md")
	}

	second, c := run()
	if len(c.had) != 2 || c.fresh {
		t.Errorf("second run linted again: had %d, fresh %v", len(c.had), c.fresh)
	}
	if !reflect.DeepEqual(second, first) {
		t.Errorf("from the cache: %#v\nlinted: %#v", second, first)
	}
	// As output shows them, too: an empty list is not a missing one.
	if got, want := asJSON(t, second), asJSON(t, first); got != want {
		t.Errorf("from the cache: %s\nlinted: %s", got, want)
	}

	write("docs/a.md", "# A\n\nThis is fine.\n")
	third, c := run()
	if !c.fresh || len(third) != 0 {
		t.Errorf("after a.md changed: fresh %v, found %+v; want it linted again and nothing found", c.fresh, third)
	}
}

func asJSON(t *testing.T, alerts []core.Alert) string {
	t.Helper()
	b, err := json.Marshal(alerts)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A file whose alerts depend on more than its text is linted every time.
func TestCacheable(t *testing.T) {
	l, err := initLinter()
	if err != nil {
		t.Fatal(err)
	}
	for ext, want := range map[string]bool{".md": true, ".dita": false, ".xml": false} {
		if got := l.cacheable(ext); got != want {
			t.Errorf("cacheable(%s) = %v, want %v", ext, got, want)
		}
	}
	l.Manager.Config.Flags.Built = "page.html"
	if l.cacheable(".md") {
		t.Error("a run with --built was cacheable")
	}
}

func TestCachePrunesWhatNobodyReads(t *testing.T) {
	dir := t.TempDir()
	old, recent, mine := filepath.Join(dir, "a.gob.gz"), filepath.Join(dir, "b.gob.gz"), filepath.Join(dir, "c.gob.gz")
	for _, name := range []string{old, recent, mine} {
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-2 * unused)
	for _, name := range []string{old, mine} {
		if err := os.Chtimes(name, long, long); err != nil {
			t.Fatal(err)
		}
	}
	OpenCache(dir, "c")
	if _, err := os.Stat(old); err == nil {
		t.Error("results unread for two months were kept")
	}
	for _, name := range []string{recent, mine} {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("%s was removed", filepath.Base(name))
		}
	}
}
