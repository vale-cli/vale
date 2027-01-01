package check

import (
	"testing"

	"github.com/jdkato/prose/v3/strcase"
)

type changeCase struct {
	match      bool
	heading    string
	exceptions []string
}

func TestSentence(t *testing.T) {
	headings := []changeCase{
		{heading: "Top-level entities", match: true},
		{heading: "Non-member Predicates", match: false},
		{heading: "Non-member predicates", match: true},
		{heading: "Client's key share and finish", match: true},
		{heading: "Client’s key share and finish", match: true},
		{
			heading: "Find the thief: Introduction",
			match:   true,
		},
		{
			heading:    "Creating a connection to Event Store",
			match:      true,
			exceptions: []string{"Event Store"},
		},
		{
			heading:    "Using errata-ai/vale",
			match:      true,
			exceptions: []string{"errata-ai/vale"},
		},
		{
			heading: "Use the Package Builder to install",
			match:   false,
		},
		{
			heading:    "Use the Package Builder to install",
			match:      true,
			exceptions: []string{"Package Builder"},
		},
		{
			heading: "Use the High-Def Render Pipeline to install",
			match:   false,
		},
		{
			heading: "1. An important heading",
			match:   true,
		},
		{
			heading: "An important heading",
			match:   true,
		},
		{
			heading: "An important Heading",
			match:   false,
		},
		{
			heading: "this isn't in sentence case",
			match:   false,
		},
		{
			heading: "Community Leader responsibilities",
			match:   false,
		},
		{
			heading:    "Community Leader responsibilities",
			exceptions: []string{"Community Leader"},
			match:      true,
		},
		{
			heading: "TAP endpoint",
			match:   true,
		},
		{
			heading: "Configure the CLI",
			match:   true,
		},
		{
			heading: "Querying the TAP Service",
			match:   false,
		},
	}

	for _, h := range headings {
		sc := strcase.NewSentenceConverter(strcase.UsingVocab(h.exceptions))
		_, s := sentence(h.heading, nil, sc, 1)
		if s != h.match {
			t.Errorf("expected = %v, got = %v (%s)", h.match, s, h.heading)
		}
	}
}

// A heading's list number (`1.`, `1.2.`) is followed by a capital. A number
// without the closing dot is a version (#1237) or a section, so the word
// after it is right either way. So is the word after masked text.
func TestSentenceListNumbers(t *testing.T) {
	headings := []changeCase{
		{heading: "1. An important heading", match: true},
		{heading: "1.2. An important heading", match: true},
		{heading: "1. an important heading", match: false},
		{heading: "2.0 release notes", match: true},
		{heading: "2.0 Release notes", match: true},
		{heading: "5.1 Seed commands", match: true},
		{heading: "5.1 seed commands", match: true},
		{heading: "5.1 Seed Commands", match: false},
		{heading: "1.0.4 (March 16, 2020)", match: true},
		{heading: "6.2 Back-office", match: true},
		{heading: "2024 Roadmap for the year", match: false},
		{heading: "*****  Feature flags", match: true},
		{heading: "***** feature flags", match: true},
		{heading: "***** Feature Flags", match: false},
		{heading: "Version 2.0 release notes", match: true},
		{heading: "V2.0 release notes", match: true},
	}
	for _, h := range headings {
		sc := strcase.NewSentenceConverter(
			strcase.UsingVocab(h.exceptions),
			strcase.UsingIndicator(wasIndicator(nil)),
		)
		_, s := sentence(h.heading, nil, sc, 1)
		if s != h.match {
			t.Errorf("expected = %v, got = %v (%s)", h.match, s, h.heading)
		}
	}
}

// The suggestion for a heading that opens with a number keeps the word
// after it as written.
func TestSentenceOpenerSuggestion(t *testing.T) {
	sc := strcase.NewSentenceConverter(strcase.UsingIndicator(wasIndicator(nil)))
	got, ok := sentence("5.1 Seed Commands", nil, sc, 1)
	if ok || got != "5.1 Seed commands" {
		t.Errorf("got %q, %v", got, ok)
	}
}
