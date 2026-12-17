package system

import (
	"archive/zip"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// zipWith builds an archive holding the given name/content pairs.
func zipWith(t *testing.T, entries map[string]string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("creating archive: %v", err)
	}
	defer f.Close()

	w := zip.NewWriter(f)
	for name, body := range entries {
		e, werr := w.Create(name)
		if werr != nil {
			t.Fatalf("adding %q: %v", name, werr)
		}
		if _, werr = e.Write([]byte(body)); werr != nil {
			t.Fatalf("writing %q: %v", name, werr)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatalf("closing archive: %v", err)
	}

	return path
}

func TestUnarchive(t *testing.T) {
	src := zipWith(t, map[string]string{
		"a.txt":     "alpha",
		"sub/b.txt": "beta",
	})
	dest := t.TempDir()

	if err := Unarchive(src, dest); err != nil {
		t.Fatalf("Unarchive: %v", err)
	}

	for name, want := range map[string]string{
		"a.txt": "alpha", filepath.Join("sub", "b.txt"): "beta",
	} {
		got, err := os.ReadFile(filepath.Join(dest, name))
		if err != nil {
			t.Errorf("reading %q: %v", name, err)
			continue
		}
		if string(got) != want {
			t.Errorf("%q = %q, want %q", name, got, want)
		}
	}
}

// An entry naming a path outside the destination must be refused rather than
// written, however it spells the escape.
func TestUnarchiveRefusesEscapingPaths(t *testing.T) {
	for _, name := range []string{
		"../escaped.txt",
		"sub/../../escaped.txt",
	} {
		t.Run(name, func(t *testing.T) {
			src := zipWith(t, map[string]string{name: "nope"})
			dest := t.TempDir()

			if err := Unarchive(src, dest); err == nil {
				t.Errorf("expected an error for %q", name)
			}
			outside := filepath.Join(filepath.Dir(dest), "escaped.txt")
			if _, err := os.Stat(outside); err == nil {
				t.Errorf("%q was written outside the destination", outside)
			}
		})
	}
}

func TestUnarchiveWritesPlainFiles(t *testing.T) {
	// The archive names a mode; the file gets a plain one.
	path := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	h := &zip.FileHeader{Name: "run.sh"}
	h.SetMode(0o4777)
	e, err := w.CreateHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	dest := filepath.Join(t.TempDir(), "out")
	if err = Unarchive(path, dest); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dest, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no group or other bits to hold back.
	if mode := info.Mode(); runtime.GOOS != "windows" && mode&^0o644 != 0 {
		t.Fatalf("got mode %v, want no more than 0644", mode)
	}
}

func TestUnarchiveStopsAtItsLimit(t *testing.T) {
	// The limit is on the archive, not on each file, and passing it is an
	// error and not a file cut short.
	old := maxUnarchived
	maxUnarchived = 10
	t.Cleanup(func() { maxUnarchived = old })

	src := zipWith(t, map[string]string{"a.txt": "123456", "b.txt": "123456"})
	if err := Unarchive(src, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("an archive past its limit was unpacked")
	}
}
