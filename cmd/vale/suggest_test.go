package main

import "testing"

func TestUnknownCommand(t *testing.T) {
	cases := []struct {
		arg, suggestion string
		unknown         bool
	}{
		{"synk", "sync", true},
		{"version", "", true},
		{"lint", "", true},
		{"ls-files", "", true},
		// Text: a space, a capital, or punctuation.
		{"some text", "", false},
		{"Teh", "", false},
		{"teh.", "", false},
		// A file that is there.
		{"suggest.go", "", false},
	}
	for _, c := range cases {
		suggestion, unknown := unknownCommand(c.arg)
		if suggestion != c.suggestion || unknown != c.unknown {
			t.Errorf("%q: got (%q, %v), want (%q, %v)", c.arg, suggestion, unknown, c.suggestion, c.unknown)
		}
	}
}

func TestColorForced(t *testing.T) {
	cases := []struct {
		noColor, force, cli string
		want                bool
	}{
		{"", "", "", false},
		{"", "1", "", true},
		{"", "", "1", true},
		{"", "0", "", false},
		{"1", "1", "1", false},
	}
	for _, c := range cases {
		t.Setenv("NO_COLOR", c.noColor)
		t.Setenv("FORCE_COLOR", c.force)
		t.Setenv("CLICOLOR_FORCE", c.cli)
		if got := colorForced(); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}

// A command that takes arguments says so when it has none.
func TestInstallWithoutArguments(t *testing.T) {
	if err := install(nil, &Flags); err == nil {
		t.Fatal("expected an error")
	}
}
