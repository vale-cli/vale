package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCopyAsset(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "Style", "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"Style/Rule.yml":      "extends: existence\n",
		"Style/lib/ste.tengo": "export {}\n",
		".vale.ini":           "MinAlertLevel = error\n",
	} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	dst := t.TempDir()
	if err := copyAsset(filepath.Join(src, "Style"), filepath.Join(dst, "Style")); err != nil {
		t.Fatal(err)
	}
	if err := copyAsset(filepath.Join(src, ".vale.ini"), filepath.Join(dst, "0-pkg.ini")); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"Style/Rule.yml":      "extends: existence\n",
		"Style/lib/ste.tengo": "export {}\n",
		"0-pkg.ini":           "MinAlertLevel = error\n",
	} {
		got, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(got) != want {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
}
