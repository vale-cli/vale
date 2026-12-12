//go:build prose_nomodel

package nlp

import (
	"os"
	"strings"
	"testing"
)

// A build without the English model says what is missing, and tags English
// once the model is registered.
func TestEnglishWithoutBuiltIn(t *testing.T) {
	if err := EnglishReady(); err == nil || !strings.Contains(err.Error(), "config/models/en/tagger.bin") {
		t.Fatalf("EnglishReady with no model = %v, want it to name the file", err)
	}

	data, err := os.ReadFile(os.Getenv("VALE_ENGLISH_MODEL")) //nolint:gosec // a path the person running the test gives
	if err != nil {
		t.Skip("set VALE_ENGLISH_MODEL to prose's tag/aptagmodel/en.bin")
	}
	RegisterLanguage("en", LanguageModel{Tagger: data})
	tagger, err := TaggerFor("", "en-US")
	if err != nil {
		t.Fatal(err)
	}
	if got := tagger.Tag([]string{"A", "fast", "linter"}); len(got) != 3 || got[2].Tag != "NN" {
		t.Errorf("Tag = %v, want three tokens ending in a noun", got)
	}
}
