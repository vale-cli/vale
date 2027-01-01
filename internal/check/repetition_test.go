package check

import (
	"slices"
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

// Two words joined by a mark are one name, `time.time`: a repeat has space
// between its words.
func TestRepetitionNeedsSpaceBetween(t *testing.T) {
	cfg, err := core.NewConfig(&core.CLIFlags{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := core.NewFile("", cfg)
	if err != nil {
		t.Fatal(err)
	}

	//nolint:dupword // the repeats are the test
	for _, c := range []struct {
		tokens string
		text   string
		want   []string
	}{
		{`[^\s.!?]+`, "Call time.time here.", nil},
		{`[^\s.!?]+`, "Clone git.git and vmware.vmware too.", nil},
		{`[^\s.!?]+`, "Versions 4.x.x and later.", nil},
		{`[^\s.!?]+`, "It is the the same.", []string{"the the"}},
		{`[^\s.!?]+`, "It is the\nthe same.", []string{"the\nthe"}},
		{`[\w]+`, "Call time.time here.", nil},
		{`[\w]+`, "It was very, very good.", []string{"very, very"}},
	} {
		rule, rerr := NewRepetition(cfg, baseCheck{
			"extends":    "repetition",
			"name":       "Test.Repeat",
			"level":      "warning",
			"message":    "'%s' is repeated.",
			"scope":      "sentence",
			"ignorecase": true,
			"alpha":      true,
			"tokens":     []string{c.tokens},
		}, "Test.Repeat")
		if rerr != nil {
			t.Fatalf("building rule: %v", rerr)
		}
		alerts, rerr := rule.Run(nlp.NewBlock(c.text, c.text, "sentence"), f, cfg)
		if rerr != nil {
			t.Fatalf("%q: %v", c.text, rerr)
		}
		var got []string
		for _, a := range alerts {
			got = append(got, a.Match)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s on %q: got %q, want %q", c.tokens, c.text, got, c.want)
		}
	}
}
