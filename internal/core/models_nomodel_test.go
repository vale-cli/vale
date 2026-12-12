//go:build prose_nomodel

package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// A build without the English model reads it from config/models/en.
func TestLoadEnglishModel(t *testing.T) {
	cfg, err := NewConfig(&CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if err = LoadLanguageModels(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err = nlp.TaggerFor("", "en"); err == nil || !strings.Contains(err.Error(), "tagger.bin") {
		t.Fatalf("TaggerFor with no model = %v, want it to name the file", err)
	}

	data, err := os.ReadFile(os.Getenv("VALE_ENGLISH_MODEL")) //nolint:gosec // a path the person running the test gives
	if err != nil {
		t.Skip("set VALE_ENGLISH_MODEL to prose's tag/aptagmodel/en.bin")
	}
	styles := t.TempDir()
	dir := filepath.Join(styles, ModelDir, "en")
	if err = os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, taggerFile), data, 0o600); err != nil { //nolint:gosec // a test file
		t.Fatal(err)
	}
	cfg.AddStylesPath(styles)

	if err = LoadLanguageModels(cfg); err != nil {
		t.Fatal(err)
	}
	tagger, err := nlp.TaggerFor("", "en")
	if err != nil {
		t.Fatal(err)
	}
	if got := tagger.Tag([]string{"A", "fast", "linter"}); len(got) != 3 {
		t.Errorf("Tag returned %d tokens, want 3", len(got))
	}
}
