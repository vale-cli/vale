//go:build prose_nomodel

package check

import (
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// Title case tags words, so without the English model a $title rule reports
// what is missing instead of stopping the program.
func TestTitleWithoutModel(t *testing.T) {
	cfg, err := core.NewConfig(&core.CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := NewCapitalization(cfg, baseCheck{
		"extends": "capitalization",
		"message": "'%s' should be '%s'.",
		"match":   "$title",
	}, "T/Title.yml")
	if err != nil {
		t.Fatal(err)
	}

	_, err = rule.Run(nlp.NewBlock("", "a title here", ""), nil, cfg)
	if err == nil || !strings.Contains(err.Error(), "tagger.bin") {
		t.Errorf("Run = %v, want an error naming the model file", err)
	}
	if _, err = editStep("a title here", []string{"title"}); err == nil {
		t.Error("a title fix without the model should be an error")
	}
}
