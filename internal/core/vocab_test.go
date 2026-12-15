package core

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func readVocab(t *testing.T, src string) (*Vocabulary, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vocab.yml")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	vocab := &Vocabulary{}
	return vocab, readVocabYAML(path, vocab, nil)
}

func TestVocabYAMLEntries(t *testing.T) {
	vocab, err := readVocab(t, `
affix: en_US-web
accept:
  - Node.js
  - C++
  - CI\/CD
  - LaTeX:
  - failover/S
  - Grafana/M: {nosuggest: true}
  - config: {ignorecase: true}
  - '[Pp]ython': {regex: true}
reject:
  - k8s
  - master:
      ignorecase: true
`)
	if err != nil {
		t.Fatal(err)
	}

	accepted := []string{"Node.js", `C\+\+`, "CI/CD", "LaTeX", "failover", "failovers", "Grafana", "Grafana's", "(?i)config", "[Pp]ython"}
	if !reflect.DeepEqual(vocab.Accepted, accepted) {
		t.Errorf("Accepted = %q, want %q", vocab.Accepted, accepted)
	}
	if want := []string{"k8s", "(?i)master"}; !reflect.DeepEqual(vocab.Rejected, want) {
		t.Errorf("Rejected = %q, want %q", vocab.Rejected, want)
	}
	if want := []string{"Grafana", "Grafana's"}; !reflect.DeepEqual(vocab.NoSuggest, want) {
		t.Errorf("NoSuggest = %q, want %q", vocab.NoSuggest, want)
	}
}

// Without `affix`, a slash is text.
func TestVocabYAMLSlashWithoutAffix(t *testing.T) {
	vocab, err := readVocab(t, "accept:\n  - CI/CD\n  - TCP/IP\n  - and/or\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"CI/CD", "TCP/IP", "and/or"}; !reflect.DeepEqual(vocab.Accepted, want) {
		t.Errorf("Accepted = %q, want %q", vocab.Accepted, want)
	}
}

func TestVocabYAMLErrors(t *testing.T) {
	cases := map[string]string{
		"reject:\n  - whitelist: allowlist\n":                   "use a substitution rule",
		"affix: en_US-web\naccept:\n  - and/or\n":               "write a literal slash",
		"reject:\n  - a: {nosuggest: true}\n":                   "'nosuggest' is for accepted terms",
		"accept:\n  - a: {flags: S}\n":                          "isn't a vocabulary option",
		"accept:\n  - '(open': {regex: true}\n":                 "isn't a valid pattern",
		"affix: en_US-web\naccept:\n  - quxelate/S9\n":          "isn't an affix flag",
		"accept:\n  - a: {case: lower}\n":                       "isn't a vocabulary option",
		"accept:\n  - a: {regex: true}\n    b: {regex: true}\n": "a term mapped to its options",
		"accept:\n  - a: [x]\n":                                 "should map to its options",
		"affix: nope\naccept:\n  - a/S\n":                       "'nope.aff' not found",
		"accept: [a\n":                                          "did not find expected",
	}
	for src, want := range cases {
		_, err := readVocab(t, src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("readVocabYAML(%q) = %v, want an error containing %q", src, err, want)
		}
	}
}
