package lint

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestNeedsOf(t *testing.T) {
	for _, tt := range []struct {
		pattern, text string
		want          bool
	}{
		{`(\*\*[^*]+\*\*)`, "plain", false},
		{`(\*\*[^*]+\*\*)`, "a **b**", true},
		{`(?:foo|ba[rz])x?`, "ba", true},
		{`(?:foo|ba[rz])x?`, "fo", false},
		{`(?:foo|[a-z])`, "none", true},
		{`(?i)foo`, "FOO", true},
		{`(?:foo)*bar{0,2}`, "ba", true},
	} {
		if got := needsOf(tt.pattern).in(tt.text); got != tt.want {
			t.Errorf("%q in %q: got %v, want %v", tt.pattern, tt.text, got, tt.want)
		}
	}
}

// A form is only ever passed over for a text its pattern can't match.
func TestNeedsNeverHideAMatch(t *testing.T) {
	var texts []string
	seen := map[string]bool{}
	err := filepath.WalkDir("../../testdata/fixtures", func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if text, rErr := os.ReadFile(path); rErr == nil && len(text) < 1<<13 { //nolint:gosec // the repository's own fixtures
			for _, block := range strings.Split(string(text), "\n\n") {
				if !seen[block] {
					seen[block] = true
					texts = append(texts, block)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	patterns := map[string]*regexp.Regexp{}
	for _, table := range []map[string][]spanForm{spanForms, dialectForms} {
		for _, forms := range table {
			for _, f := range forms {
				patterns[f.re.String()] = f.re.Regexp
			}
		}
	}
	for _, forms := range directiveForms {
		for _, f := range forms {
			patterns[f.re.String()] = f.re.Regexp
		}
	}
	matched := 0
	for expr, re := range patterns {
		n := needsOf(expr)
		for _, text := range texts {
			if re.MatchString(text) {
				matched++
				if !n.in(text) {
					t.Errorf("%q matches %q, which was ruled out", expr, text)
				}
			}
		}
	}
	if matched == 0 {
		t.Fatal("no form matched any fixture")
	}
}
