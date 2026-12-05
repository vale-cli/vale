package check

import (
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// `max` caps how many times a token may repeat in a row. Separate pairs of
// repeats must not add up across the text.
func TestRepetitionMaxCountsConsecutiveOnly(t *testing.T) {
	cfg, err := core.NewConfig(&core.CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := NewRepetition(cfg, baseCheck{
		"extends": "repetition",
		"name":    "Test.Repetition",
		"level":   "warning",
		"message": "'%s' is repeated!",
		"scope":   "sentence",
		"max":     1,
		"alpha":   true,
		"tokens":  []string{`[^\s]+`},
	}, "Test.Repetition")
	if err != nil {
		t.Fatalf("building rule: %v", err)
	}

	file, err := core.NewFile("", cfg)
	if err != nil {
		t.Fatalf("creating file: %v", err)
	}

	run := func(text string) []core.Alert {
		blk := nlp.NewBlock(text, text, "sentence")
		alerts, rerr := rule.Run(blk, file, cfg)
		if rerr != nil {
			t.Fatalf("running rule: %v", rerr)
		}
		return alerts
	}

	if got := run("the the cat sat on a mat."); len(got) != 0 {
		t.Errorf("single repeat within max: got %d alerts, want 0", len(got))
	}
	if got := run("the the cat sat on on a mat."); len(got) != 0 {
		t.Errorf("two separate single repeats: got %d alerts, want 0", len(got))
	}
	if got := run("the the the cat sat."); len(got) != 1 {
		t.Errorf("triple repeat: got %d alerts, want 1", len(got))
	}
}
