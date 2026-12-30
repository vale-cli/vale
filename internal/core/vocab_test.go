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
		"accept:\n  - a: [x]\n":                                 "'x' isn't a vocabulary option",
		"accept:\n  - a: [[regex]]\n":                           "isn't a vocabulary option",
		"reject:\n  - a: nosuggest\n":                           "'nosuggest' is for accepted terms",
		"affix: nope\naccept:\n  - a/S\n":                       "'nope.aff' not found",
		"accept: [a\n":                                          "did not find expected",
		"accept: Foo\n":                                         "'accept' is a list",
		"- Foo\n":                                               "under 'accept' and 'reject'",
		"accept: [a]\naccept: [b]\n":                            "'accept' is already set above",
		"affix: [a]\n":                                          "'affix' is the name of an affix file",
		"accept:\n  - a: {regex: maybe}\n":                      "'regex' is true or false, not 'maybe'",
		"affix: en_US-web\naccept:\n  - w/ sauce\n":             "no affix flags after it",
	}
	for src, want := range cases {
		_, err := readVocab(t, src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("readVocabYAML(%q) = %v, want an error containing %q", src, err, want)
		} else if strings.Contains(err.Error(), "unmarshal") {
			t.Errorf("readVocabYAML(%q) = %v, which names Go's types", src, err)
		}
	}
}

// An option can be named on its own, or in a list, as well as set to true.
func TestVocabYAMLShortOptions(t *testing.T) {
	short, err := readVocab(t, "accept:\n  - a: ignorecase\n  - b: [ignorecase, nosuggest]\n  - '[Cc]': regex\n  - d: []\n")
	if err != nil {
		t.Fatal(err)
	}
	long, err := readVocab(t, "accept:\n  - a: {ignorecase: true}\n  - b: {ignorecase: true, nosuggest: true}\n  - '[Cc]': {regex: true}\n  - d: {regex: false}\n")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(short, long) {
		t.Errorf("short options read as %+v, long as %+v", short, long)
	}
}

// Flags go on any word of a phrase, and the words around it stay.
func TestVocabYAMLFlagsInAPhrase(t *testing.T) {
	vocab, err := readVocab(t, `
affix: en_US-web
accept:
  - failover/S group
  - data plane/S
  - read\/write lock/S
  - node/S and\/or edge
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"failover group", "failovers group",
		"data plane", "data planes",
		"read/write lock", "read/write locks",
		"node and/or edge", "nodes and/or edge",
	}
	if !reflect.DeepEqual(vocab.Accepted, want) {
		t.Errorf("Accepted = %q, want %q", vocab.Accepted, want)
	}
}

// YAML's own words are terms like any other, and an empty item is none.
func TestVocabYAMLReadsTermsAsWritten(t *testing.T) {
	vocab, err := readVocab(t, "reject: [no, yes, null, 3.50]\naccept:\n  -\n  - &a on\n  - *a\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"no", "yes", "null", "3.50"}; !reflect.DeepEqual(vocab.Rejected, want) {
		t.Errorf("Rejected = %q, want %q", vocab.Rejected, want)
	}
	if want := []string{"on", "on"}; !reflect.DeepEqual(vocab.Accepted, want) {
		t.Errorf("Accepted = %q, want %q", vocab.Accepted, want)
	}
	for _, src := range []string{"", "# Nothing yet.\n", "accept:\nreject:\n"} {
		if v, verr := readVocab(t, src); verr != nil || len(v.Accepted)+len(v.Rejected) > 0 {
			t.Errorf("readVocabYAML(%q) = %+v, %v", src, v, verr)
		}
	}
}
