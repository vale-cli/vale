package check

import (
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// `max` is how many repeats one run may have: a second run starts its own
// count.
func TestRepetitionMaxIsPerRun(t *testing.T) {
	cfg, err := core.NewConfig(&core.CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := NewRepetition(cfg, baseCheck{
		"extends": "repetition",
		"name":    "Test.Repeat",
		"level":   "warning",
		"message": "'%s' is repeated.",
		"scope":   "sentence",
		"max":     1,
		"alpha":   true,
		"tokens":  []string{`[^\s]+`},
	}, "Test.Repeat")
	if err != nil {
		t.Fatalf("building rule: %v", err)
	}
	f, err := core.NewFile("", cfg)
	if err != nil {
		t.Fatal(err)
	}

	//nolint:dupword // the repeats are the test
	for _, c := range []struct {
		text string
		want []string
	}{
		{"We saw saw it.", nil},
		{"We saw saw it and and left.", nil},
		{"We saw saw saw it.", []string{"saw saw"}},
		{"We saw saw it and and and left.", []string{"and and"}},
	} {
		alerts, rerr := rule.Run(nlp.NewBlock(c.text, c.text, "sentence"), f, cfg)
		if rerr != nil {
			t.Fatalf("%q: %v", c.text, rerr)
		}
		var got []string
		for _, a := range alerts {
			got = append(got, a.Match)
		}
		if len(got) != len(c.want) {
			t.Errorf("%q: got %q, want %q", c.text, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%q: got %q, want %q", c.text, got, c.want)
			}
		}
	}
}
